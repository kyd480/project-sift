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

## D2. Single-Pass Top-Level `{` Scanning (No Speculative Rewind)

* **Decision**: The outer binary scanner starts candidate JSON parsing **only** at `{` (`0x7B`) bytes and reads the stream strictly forward in a single pass (`byteWindow` keeps only a 1-byte `PeekByte` lookahead — no rewind buffer or backtracking).
* **Why**:
  * **Strict $O(1)$ memory and $O(n)$ worst-case runtime**: Every byte in the stream is visited once. Nested arrays inside objects (`{"items":[{"sku":"A"}]}`), top-level arrays of objects (`[{"id":1},{"name":"a"}]` → `["id", "name"]`), and stray `[` bytes before an object (`\x00[{"orderId":"1"}\x00`) all parse cleanly on the first pass without pinning a rewind window.
  * **Avoids rewind complexity**: Introducing speculative backtracking requires retaining a sliding history window (`MaxRewindBytes`), explicit `Mark`/`ClearMark`/`RewindTo` cursors, linear rewind budgets to prevent $O(n^2)$ backtracking attacks (e.g., `{"{"{"...`), and a `rewind_budget_exhausted` failure mode — significant parser complexity for a rare framing edge case.
* **Trade-Off — Rare `{"noise{"ok":1}` Framing Collision**:
  * Because `{` is a legal character *inside* a JSON string key (for example `{"a{b":1}`), a single-pass scanner cannot know in advance whether random binary framing containing `0x7B 0x22` (`{"`) followed by printable ASCII bytes — e.g. `{"AB{"ok":1}` — is a real key containing `{` or binary noise immediately preceding a valid object.
  * As `readJSONString` reads `"AB{`, it consumes past `{` until it hits the opening `"` of `"ok"`, treats that quote as closing the fake key `"AB{"`, and then fails expecting `:`. Without rewinding back to the inner `{`, `{"ok":1}` is swallowed (yielding 0 keys and 0 diagnostics because `:` was never reached). *(Note: if any control byte `< 0x20` or invalid UTF-8 byte separates `{"` from `{"ok":1}`, the scanner fails immediately via Peek-Before-Fail and still recovers `{"ok":1}`.)*
  * **Side effects on arrays and empty objects**: Empty/primitive-only root arrays (`[]`, `[1,2,3]`) are silently skipped as non-`{` bytes, while explicit empty objects (`{}`) remain valid RFC 8259 JSON (`Keys: []`, 0 diagnostics).

---

## D3. Best-Effort Valid-Object Carving (Zero Schema Pollution)

* **Decision**: Keys read while scanning a candidate `{...}` are staged in candidate-local `docKeys` and committed to `Result.Keys` **only** when the root object closes cleanly as valid RFC 8259 JSON. Diagnostic recording requires reaching `"key":` (`plausibleJSON = true`), hitting EOF mid-key (`{"ord`), or breaching a guardrail.
* **Why**: If an outer object is truncated or corrupt (`{"test":{"orderId":"A1B2-9F"}\xEF...`), extracting `"orderId"` from the inner object would pollute downstream schema catalogs with partial keys detached from their true parent context (`test`). Meanwhile, the `"key":` threshold prevents random `0x7B` bytes in binary headers (which occur ~1/256 bytes, e.g., `{BB`) from flooding diagnostics.
* **Trade-Off**: Broken fragments are isolated and discarded, recorded in `Diagnostics` with byte offsets (and `±32`-byte `HexContext` when run through `siftd`), and scanning continues immediately after the failure so subsequent valid objects in the same payload are still recovered. Failing before `:` (e.g., `{"ord" "val"}` missing a colon) increments `Stats.FalseStartsSkipped` rather than emitting a diagnostic. See [ARCHITECTURE.md Section 4.6](ARCHITECTURE.md#46-diagnostic-codes--recording-mechanism) for the full mechanism and all 9 tracked diagnostic codes (`empty_payload`, `no_json_found`, `truncated_json`, `malformed_json`, `invalid_utf8`, `depth_limit_exceeded`, `key_too_large`, `string_too_large`, `key_limit_exceeded`).

---

## D4. Peek-Before-Fail Lexical Invariant & Strict UTF-8

* **Decision**: Every error path inside `parseCandidate` inspects the offending byte via `PeekByte()` and leaves the cursor pointing at that byte without consuming it, paired with strict RFC 3629 multi-byte UTF-8 validation inside JSON strings.
* **Why**: Random binary noise frequently precedes valid JSON (`{{{{"ok":true}` or `{"a":"\xC2{"b":2}`). Leaving the offending byte unconsumed allows the outer scanner to detect an adjacent `{` on the very next byte instead of swallowing the start of a valid object. Strict UTF-8 (stricter than Go's `encoding/json.Valid`, which tolerates raw invalid UTF-8 bytes) immediately rejects binary garbage inside unclosed quotes.

---

## D5. Bounded Memory, Disk Spooling & Immediate Cleanup

* **Decision**:
  * **In-process (`pkg/sift`)**: Pure Go standard library only, `64 KiB` sliding `byteWindow`, iterative parser stack (`MaxDepth: 64`), per-object (`MaxKeysPerDoc: 100,000`) and payload-wide (`MaxTotalKeys: 100,000`) unique-key bounds so even 500,000 tiny 1-key objects cannot cause unbounded map growth, zero-allocation value skipping, and zero-allocation fast rejection on binary `{` storms.
  * **Service (`cmd/siftd`)**: Incoming `POST /v1/batches` uploads (`octet-stream`, `multipart/form-data`, or `application/vnd.ripsim.framed`) stream directly to `data/spool/{batchId}/{idx}.bin` rather than buffering in RAM (`io.ReadAll` is forbidden). After extraction finishes, workers capture a compact `±32`-byte `HexContext` window around each diagnostic offset, persist results in SQLite WAL (`modernc.org/sqlite`), and **immediately delete** the raw spool file.
* **Why**: Keeps memory and disk usage bounded even on 100+ MiB streams and `$0` free-tier container limits (`512 MB` RAM).

---

## D6. 3-State Batch Lifecycle, Backpressure & Free-Tier Deployment

* **Decision**:
  * **3 Batch States (`busy | completed | failed`)**: Partner payloads containing malformed/truncated JSON complete normally as `completed` with `diagnosticsCount > 0` (cataloged in [ARCHITECTURE.md Section 4.6](ARCHITECTURE.md#46-diagnostic-codes--recording-mechanism)); `failed` is reserved for unrecoverable system/I/O failures.
  * **Backpressure**: Bounded worker queue (`64`) returns `503 Service Unavailable` (`Retry-After: 2`) when full; optional per-IP token-bucket limiter returns `429 Too Many Requests` (`Retry-After`).
  * **Single-Container Packaging**: `siftd` embeds OpenAPI 3.1 + Swagger UI (`/docs`), serves the built React `19.3` dashboard (`/`) via `-static-dir`, streams live batch updates via SSE with automatic HTTP polling fallback, and runs as non-root `gcr.io/distroless/static-debian13:nonroot`.

---

## D7. Normalized SQLite Schema (`batches` vs. `payloads`)

* **Decision**: Store only batch-level state on `batches` (`batch_id`, `status`, `error_message`, `created_at`, `updated_at`, `completed_at`) and derive batch progress/diagnostic rollups (`total_payloads`, `processed_payloads`, `total_bytes`, `bytes_processed`, `diagnostics_count`, `payloads_with_diagnostics`) from `payloads` on read (`populateBatchAggregates` in `GetBatch`/`ListBusyBatches`, and a paginated CTE + `LEFT JOIN payloads` in `ListBatches`). Keep `payloads.diagnostics_count` on the same row as `diagnostics_json` so `ListBatches` aggregates diagnostic counts without parsing JSON blobs.
* **Why**:
  * **Single source of truth (zero sync drift)**: If payload retries, re-extraction, partial deletes, or edits are ever introduced later, deriving aggregates from `payloads` guarantees batch summaries and per-payload rows can never drift out of sync.
  * **Simpler writes**: `UpdatePayloadProgress` and `CompletePayload` update only the target `payloads` row and touch `batches.updated_at`, eliminating correlated `SUM`/`COUNT` subqueries on every progress tick.
* **Trade-Off / When to Revisit**: `ListBatches` performs a `LEFT JOIN` against `payloads` for the current page of `batch_id`s (default `50`, max `200`). At our batch fan-out (≤500 payloads/batch), SQLite resolves this in sub-millisecond time over the primary key index `(batch_id, payload_index)`. We would denormalize back onto `batches` (with triggers or transactional rollups) only if we later need indexed SQL filtering/sorting on aggregate fields (e.g., `WHERE diagnostics_count > 0 ORDER BY total_bytes DESC`) across millions of historical batches or very large per-batch fan-outs.

