# Project Sift — Engineering Decisions & Trade-Offs (`DECISIONS.md`)

> **Purpose**: Concise summary of the core architectural choices and trade-offs made in Project Sift, aligned with [docs/RiPSIM-Project-Sift-Epic-Proposal.pdf](docs/RiPSIM-Project-Sift-Epic-Proposal.pdf). For a module-by-module walkthrough, see [ARCHITECTURE.md](ARCHITECTURE.md).

---

## D1. Flat Keys vs. Canonical Paths (Key-Collision Trade-Off)

* **Decision**: Extract **deduplicated flat key names** in encounter order (e.g., `{"sku":"X-100","qty":5,"warehouse":{"zone":"C4"}}` produces `["sku", "qty", "warehouse", "zone"]`).
* **Why**: Matches the Proposal v0 API sketch (`["sku", "qty", "warehouse", "zone"]`) and keeps downstream consumers, SQLite storage, and the React UI straightforward without complex dot-bracket escaping (`["a.b"]`) or query-parameter format switching (`?keyFormat=...`).
* **Trade-Off — Key Collisions**:
  * Flat keys do not distinguish *where* in the JSON hierarchy a key came from. If an object contains both `{"warehouse":{"zone":"W1"},"shipping":{"zone":"S2"}}`, or both `{"a.b":1}` and `{"a":{"b":2}}`, `"zone"` appears once cleanly, losing the parent distinction.
  * **Mitigation / Upgrade Path**: Inside `pkg/sift`, `parseCandidate` already maintains an explicit `containerFrame` stack representing the full enclosing object/array path at every key read. Adding nested dot-bracket path projection back as an additive field later requires only storing path strings on stack frames — no change to the streaming scanner or lexical grammar.

---

## D2. Top-Level `{` Scanning Only & Omitting JSON Document Counts

* **Decision**: The outer binary scanner starts candidate JSON parsing **only** at `{` (`0x7B`) bytes and reports deduplicated `keys` without exposing a "carved JSON document count" or byte-range document list.
* **Why**:
  1. **Eliminates rewind complexity**: Previously, starting on `[` (`0x5B`) to wrap `[{"id":1}]` as `[].id` required a rewind buffer, `Mark`/`ClearMark`/`RewindTo`, rewind budgets, and `rewind_budget_exhausted` handling whenever a stray `[` framing byte preceded a valid object (`\x00[{"orderId":"1"}\x00`). Scanning only at `{` makes `byteWindow` strictly single-pass (`O(1)` memory) while still validating nested arrays inside objects and recovering keys from top-level arrays of objects (`[{"id":1},{"name":"a"}]` → `["id", "name"]`) and stray `[` noise on the first pass.
  2. **Avoids inaccurate document counts**: Under `{`-only scanning, a single top-level JSON array like `[{}, {}]` would be carved as two separate `{}` objects rather than 1 array document. Rather than surface a misleading or inaccurate `documentsFound` metric to operators, Project Sift omits document-count tracking altogether and focuses cleanly on the Proposal's core contract: **keys** + **diagnostics**.
* **Trade-Off**: Empty/primitive-only root arrays (`[]`, `[1,2,3]`) are silently skipped as binary noise (never falsely emitting a valid document), while `[{"a":1},{"b":2}]` extracts `["a", "b"]`.

---

## D3. Best-Effort Valid-Object Carving (Zero Schema Pollution)

* **Decision**: Keys read while scanning a candidate `{...}` are staged in candidate-local `docKeys` and committed to `Result.Keys` **only** when the root object closes cleanly as valid RFC 8259 JSON.
* **Why**: If an outer object is truncated or corrupt (`{"test":{"orderId":"A1B2-9F"}\xEF...`), extracting `"orderId"` from the inner object would pollute downstream schema catalogs with partial keys detached from their true parent context (`test`).
* **Trade-Off**: Broken fragments are isolated and discarded, recorded in `Diagnostics` with byte offsets, and scanning continues immediately after the failure so subsequent valid objects in the same payload are still recovered.

---

## D4. Peek-Before-Fail Lexical Invariant & Strict UTF-8

* **Decision**: Every error path inside `parseCandidate` inspects the offending byte via `PeekByte()` and leaves the cursor pointing at that byte without consuming it, paired with strict RFC 3629 multi-byte UTF-8 validation inside JSON strings.
* **Why**: Random binary noise frequently precedes valid JSON (`{{{{"ok":true}` or `{"a":"\xC2{"b":2}`). Leaving the offending byte unconsumed allows the outer scanner to detect an adjacent `{` on the very next byte instead of swallowing the start of a valid object. Strict UTF-8 (stricter than Go's `encoding/json.Valid`, which tolerates raw invalid UTF-8 bytes) immediately rejects binary garbage inside unclosed quotes.

---

## D5. Bounded Memory, Disk Spooling & Immediate Cleanup

* **Decision**:
  * **In-process (`pkg/sift`)**: Pure Go standard library only, `64 KiB` sliding `byteWindow`, iterative parser stack (`MaxDepth: 64`), zero-allocation value skipping, and zero-allocation fast rejection on binary `{` storms.
  * **Service (`cmd/siftd`)**: Incoming `POST /v1/batches` uploads (`octet-stream`, `multipart/form-data`, or `application/vnd.ripsim.framed`) stream directly to `data/spool/{batchId}/{idx}.bin` rather than buffering in RAM (`io.ReadAll` is forbidden). After extraction finishes, workers capture a compact `±32`-byte `HexContext` window around each diagnostic offset, persist results in SQLite WAL (`modernc.org/sqlite`), and **immediately delete** the raw spool file.
* **Why**: Keeps memory and disk usage bounded even on 100+ MiB streams and `$0` free-tier container limits (`512 MB` RAM).

---

## D6. 3-State Batch Lifecycle, Backpressure & Free-Tier Deployment

* **Decision**:
  * **3 Batch States (`busy | completed | failed`)**: Partner payloads containing malformed/truncated JSON complete normally as `completed` with `diagnosticsCount > 0`; `failed` is reserved for unrecoverable system/I/O failures.
  * **Backpressure**: Bounded worker queue (`64`) returns `503 Service Unavailable` (`Retry-After: 2`) when full; optional per-IP token-bucket limiter returns `429 Too Many Requests` (`Retry-After`).
  * **Single-Container Packaging**: `siftd` embeds OpenAPI 3.1 + Swagger UI (`/docs`), serves the built React `19.3` dashboard (`/`) via `-static-dir`, streams live batch updates via SSE with automatic HTTP polling fallback, and runs as non-root `gcr.io/distroless/static-debian13:nonroot`.

---

## D7. Normalized SQLite Schema (`batches` vs. `payloads`)

* **Decision**: Store only batch-level state on `batches` (`batch_id`, `status`, `error_message`, `created_at`, `updated_at`, `completed_at`) and derive batch progress/diagnostic rollups (`total_payloads`, `processed_payloads`, `total_bytes`, `bytes_processed`, `diagnostics_count`, `payloads_with_diagnostics`) from `payloads` on read (`populateBatchAggregates` in `GetBatch`/`ListBusyBatches`, and a paginated CTE + `LEFT JOIN payloads` in `ListBatches`). Keep `payloads.diagnostics_count` on the same row as `diagnostics_json` so `ListBatches` aggregates diagnostic counts without parsing JSON blobs.
* **Why**:
  * **Single source of truth (zero sync drift)**: If payload retries, re-extraction, partial deletes, or edits are ever introduced later, deriving aggregates from `payloads` guarantees batch summaries and per-payload rows can never drift out of sync.
  * **Simpler writes**: `UpdatePayloadProgress` and `CompletePayload` update only the target `payloads` row and touch `batches.updated_at`, eliminating correlated `SUM`/`COUNT` subqueries on every progress tick.
* **Trade-Off / When to Revisit**: `ListBatches` performs a `LEFT JOIN` against `payloads` for the current page of `batch_id`s (default `50`, max `200`). At our batch fan-out (≤500 payloads/batch), SQLite resolves this in sub-millisecond time over the primary key index `(batch_id, payload_index)`. We would denormalize back onto `batches` (with triggers or transactional rollups) only if we later need indexed SQL filtering/sorting on aggregate fields (e.g., `WHERE diagnostics_count > 0 ORDER BY total_bytes DESC`) across millions of historical batches or very large per-batch fan-outs.

