# Project Sift — Architecture & Design Decisions

> **Audience**: This document is written for both **first-time readers** (no prior context required) and **AI agents / engineers** maintaining or extending the repository. For focused architectural trade-offs and v0 alignment notes, see [DECISIONS.md](DECISIONS.md). For coding conventions and mandatory test commands, see [AGENT.md](AGENT.md). For quickstart usage, see [README.md](../README.md).

---

## 1. Overview & Problem Statement

Partner feeds in Project Sift arrive as **opaque binary payloads** (for example, proprietary network headers and trailers wrapping raw bytes). Somewhere inside those binary bytes are **embedded JSON objects** — sometimes one, sometimes several, and sometimes broken or truncated fragments.

Downstream teams do not want the raw binary framing or even the JSON values right now; they want **"the keys"** (the schema field names) so they can build schema catalogs, detect drift, and route records.

Why not use regex or `encoding/json.Unmarshal`?
* **Binary framing looks like JSON**: Random binary headers frequently contain `{` (`0x7B`) bytes before the real JSON begins (e.g., Sample Payload C's `{BB`).
* **JSON strings contain `{` and `}`**: A naive brace counter breaks on `{"note":"use { with care"}`.
* **Large streams**: Payloads can be tens or hundreds of megabytes, so loading an entire payload into RAM with `io.ReadAll` or building a full in-memory DOM does not scale.
* **Malformed fragments**: Truncated or corrupted JSON must fail gracefully without crashing the pipeline or polluting downstream schema catalogs with partial keys.

**Project Sift (`pkg/sift`)** solves this with a **single-pass, bounded-memory, zero-dependency Go streaming JSON carver and flat key extractor**.

---

## 2. Package Map (`pkg/sift`)

| File | Responsibility | Key Symbols |
| :--- | :--- | :--- |
| [types.go](../pkg/sift/types.go) | Public API contract, configuration guardrails, diagnostic codes, and extension hooks | `Options`, `DefaultOptions`, `Result`, `Diagnostic`, `DiagnosticCode`, `Stats`, `ValueObserver`, `ProgressFunc` |
| [reader.go](../pkg/sift/reader.go) | Bounded-memory single-pass buffered byte window with 1-byte `PeekByte` and exact byte `Offset` | `byteWindow`, `newByteWindow`, `Offset`, `TotalRead`, `PeekByte`, `ReadByte`, `refill` |
| [scanner.go](../pkg/sift/scanner.go) | Streaming binary scanner, iterative RFC 8259 lexer/parser, and candidate commit/rollback | `Extractor`, `NewExtractor`, `Extract`, `ExtractBytes`, `parseCandidate`, `readJSONString`, `skipJSONNumber`, `skipLiteral` |
| [keyset.go](../pkg/sift/keyset.go) | Encounter-ordered deduplicated key set | `keySet`, `newKeySet`, `Add`, `Len`, `Reset`, `Items` |
| [sift_test.go](../pkg/sift/sift_test.go) | Unit tests for Proposal Sample Payloads A/B/C, chunk boundaries (`iotest.OneByteReader`), malformed recovery, and hooks | `TestSamplePayloadsFromProposal`, `TestWellFormedStructures`, `TestMalformedAndRecovery` |
| [adversarial_test.go](../pkg/sift/adversarial_test.go) | Stress tests (brace/bracket storms, deep nesting, key explosion, diagnostic floods, 100 MiB streams), benchmarks, and fuzz oracle | `TestAdversarialBraceStorm`, `TestLargeStreamingPayload100MiB`, `BenchmarkExtract10MiBStream`, `FuzzExtract` |

---

## 3. End-to-End Data Flow (Entry → Transformation → Exit)

```mermaid
flowchart TD
    subgraph Entry["1. Entry Point"]
        In["Caller input (io.Reader or byte slice)"] --> API["Extract / ExtractBytes / Extractor.Extract"]
        API --> Setup["normalizeOptions and allocate per-call parserScratch"]
        Setup --> Win["byteWindow (single-pass 64 KiB read buffer)"]
    end

    subgraph Transform["2. Streaming Carving and Transformation"]
        Win -->|"PeekByte / ReadByte"| Scan["Outer binary scanner loop"]
        Scan -->|"Not '{' (0x7B)"| Skip["Skip raw binary byte and check ctx / OnProgress"]
        Skip --> Scan

        Scan -->|"Sees '{' (0x7B)"| FastObj["Fast-path check: next non-whitespace must be quote or '}'"]
        FastObj -->|"Invalid start (e.g. '{BB' or '{{{{')"| FalseStart["FalseStartsSkipped++ (0 allocs, byte left unconsumed)"]
        FalseStart --> Scan

        FastObj -->|"Valid start"| Stack["Iterative container stack (parseCandidate, max depth 64)"]

        Stack -->|"Object keys"| KeyRead["readJSONString(capture=true): decode escapes and UTF-16, validate UTF-8"]
        KeyRead --> StageKey["Stage flat key in candidate docKeys"]
        StageKey --> Stack

        Stack -->|"Values"| ValSkip["Stream-validate and discard value (0 heap allocs) + OnValue hook"]
        ValSkip --> Stack

        Stack -->|"Root '{' closes cleanly"| Commit["Commit staged flat keys to globalKeys"]
        Commit --> Scan

        Stack -->|"Failure (Peek-Before-Fail)"| DiagCheck{"Plausible JSON or guardrail hit?"}
        DiagCheck -->|"Yes"| RecordDiag["Append Diagnostic (capped at MaxDiagnostics) and discard staged keys"]
        DiagCheck -->|"No"| FalseStart
        RecordDiag --> Scan
    end

    subgraph Exit["3. Exit Point"]
        Scan -->|"io.EOF"| EmptyCheck{"0 bytes read, or 0 valid objects and 0 diagnostics?"}
        EmptyCheck -->|"Yes"| EndDiag["Emit empty_payload or no_json_found diagnostic"]
        EmptyCheck -->|"No"| Finalize
        EndDiag --> Finalize["Assemble Result (non-nil slices + Stats) and final OnProgress"]
        Finalize --> Out["Return (*Result, error)"]
    end
```

### Plain-English Walkthrough

1. **Entry**: A caller passes an `io.Reader` (streaming file, network feed) or `[]byte` into `sift.Extract`, `sift.ExtractBytes`, or `Extractor.Extract`. `Extractor` itself holds only immutable `Options`, so one `Extractor` instance can be shared safely across goroutines. Each call creates its own `byteWindow` and reusable `parserScratch`.
2. **Transformation**:
   * The outer loop skips non-`{` bytes until it sees `{` (`0x7B`).
   * A fast-path check verifies that the next non-whitespace byte is `"` or `}`. If not (like `{BB` or `{{{{`), it bails out with **zero heap allocations**.
   * Otherwise, `parseCandidate` runs an explicit iterative stack (no recursion) following RFC 8259 JSON grammar across nested objects and arrays. Key strings are decoded (including `\uXXXX` UTF-16 surrogate pairs) and staged in candidate-local `docKeys`; values are validated byte-by-byte and discarded without allocating memory.
   * Only if the root `{...}` object closes cleanly are its staged flat keys committed to `Result.Keys`.
3. **Exit**: On `io.EOF`, `Extract` emits `empty_payload` or `no_json_found` if applicable, finalizes `Stats`, fires a final `OnProgress` update, and returns `*Result` with guaranteed non-nil slices (`[]string{}`) so downstream JSON APIs never serialize `null`.

---

## 4. Core Mechanisms & Features Explained

### 4.1 Single-Pass Sliding Read Window (`byteWindow`)
Instead of buffering the whole payload in memory, `byteWindow` ([reader.go](../pkg/sift/reader.go)) maintains a small sliding read buffer (`ReadBufferSize`, defaulting to `64 KiB`).
* It tracks `baseOffset` and `pos` so `win.Offset()` always returns the exact 0-based byte offset from the start of the stream, even as older bytes are shifted out during `refill()`.
* `PeekByte()` checks `w.pos < len(w.buf)` before reading more bytes, giving 1-byte lookahead with zero rewinding state.

### 4.2 Peek-Before-Fail Lexical Invariant
When binary noise immediately precedes real JSON (for example, `{{{{"ok":true}` or `{"a":"\xC2{"b":2}`), a naive parser that consumes an invalid byte before noticing the error would accidentally swallow the `{` of the valid object next to it.

In `pkg/sift`, **every error path inspects the offending byte via `PeekByte()` and leaves `win.Offset()` pointing at that byte without consuming it** (including invalid UTF-8 continuation bytes, invalid escape sequences, and invalid number characters). On the next iteration of the outer loop, the scanner reads that unconsumed `{` cleanly.

### 4.3 Candidate Staging (Zero Schema Pollution)
Keys extracted while scanning a candidate are added only to a candidate-local `docKeys` set. If the object turns out to be truncated or malformed anywhere before its closing `}`, those staged keys are thrown away and never enter `Result.Keys`.

### 4.4 Zero-Allocation Fast Rejection & Value Skipping
* **Brace storms / `{BB` headers**: Before resetting maps or pushing stack frames for `{`, `parseCandidate` skips whitespace and peeks the first token byte. If it is not `"` or `}`, it returns an empty `candidateOutcome{}` with **zero heap allocations**.
* **Value skipping**: JSON string, number, boolean, and null values are validated byte-by-byte without building strings or `any` values on the heap. If `Options.OnValue` is set, it notifies the caller of `(key, ValueKind)` as an extension point for future value extraction.

### 4.5 Adversarial Guardrails (`DefaultOptions`)

| Option | Default | Protects Against | Diagnostic on Breach |
| :--- | :--- | :--- | :--- |
| `MaxDepth` | `64` | Deeply nested `{"a":{"a":...` stack/memory exhaustion | `depth_limit_exceeded` |
| `MaxKeyBytes` | `64 KiB` | Unbounded key string allocation | `key_too_large` |
| `MaxStringBytes` | `64 MiB` | Multi-gigabyte string value DoS | `string_too_large` |
| `MaxNumberBytes` | `1024` | Unbounded numeric token scanning | `malformed_json` |
| `MaxKeysPerDoc` | `100,000` | Unique-key map explosion in one object | `key_limit_exceeded` |
| `MaxTotalKeys` | `100,000` | Unbounded `globalKeys` growth across many distinct small objects | `key_limit_exceeded` |
| `MaxDiagnostics` | `100` | Diagnostic slice OOM on repeated malformed inputs (`SuppressedDiagnostics` tracks overflow) | *(caps `Diagnostics`)* |

### 4.6 Diagnostic Codes & Recording Mechanism

To satisfy *"we should know when extraction fails and why"* without flooding operators on binary framing bytes, diagnostics follow a 4-step lifecycle:

1. **Stage & Rollback**: Whenever `{` is scanned, keys go into a temporary candidate-local `docKeys` set. If parsing fails anywhere before the closing `}`, `docKeys` is discarded so partial keys never leak into `Result.Keys`.
2. **Noise Filtering (`plausibleJSON`)**: Failures before a candidate parses `"key":` are treated as binary false starts (`FalseStartsSkipped++`). A `Diagnostic` entry is recorded only when a candidate already passed `"key":` (`plausibleJSON = true`), hit EOF mid-key (`{"ord`), or breached a safety guardrail.
3. **Peek-Before-Fail & Bounding**: The scanner leaves the cursor unconsumed at the offending byte (`Offset`) alongside the candidate's opening `{` (`CandidateStart`), caps stored entries at `MaxDiagnostics` (`100`), and counts any overflow in `Stats.SuppressedDiagnostics`.
4. **Hex Context Capture (`siftd`)**: Right after `pkg/sift` finishes a spooled file — and immediately before deleting the raw file — the pipeline seeks to each diagnostic's `Offset` and captures `±32` bytes (`HexContext`) into SQLite so the dashboard can highlight both `CandidateStart` and the exact failure byte.

#### Diagnostic Code Reference ([types.go](../pkg/sift/types.go#L8-L18))

| Category | Code | Trigger Condition | Triggering Guardrail / Input Example |
| :--- | :--- | :--- | :--- |
| **Whole-File Outcomes** | `empty_payload` | Uploaded/read payload contains `0` bytes | `""` (`CandidateStart: -1`) |
| **Whole-File Outcomes** | `no_json_found` | Stream reached EOF with zero valid `{...}` objects committed and no other diagnostic emitted | Pure binary bytes, `{BB`, or `[]` (`CandidateStart: -1`) |
| **JSON Syntax Failures** | `truncated_json` | Stream hit EOF before an open JSON object closed cleanly | `{"ord` or `{"outer":{"inner":1}` (EOF) |
| **JSON Syntax Failures** | `malformed_json` | Plausible JSON (`"key":` seen) broke RFC 8259 grammar or exceeded `MaxNumberBytes` | `{"a":1,}`, `{"a":01}`, `{"a":"\q"}`, raw `< 0x20` byte in string |
| **JSON Syntax Failures** | `invalid_utf8` | Invalid UTF-8 leading byte or continuation byte inside a JSON string | `{"a":"\xFF"}` or `{"a":"\xC2{"b":2}` |
| **Safety Guardrails** | `depth_limit_exceeded` | Object/array nesting exceeded `MaxDepth` (`64`) | 80 nested `{"d":...}` objects |
| **Safety Guardrails** | `key_too_large` | Single JSON key exceeded `MaxKeyBytes` (`64 KiB`) | Key literal longer than `65,536` bytes |
| **Safety Guardrails** | `string_too_large` | Single JSON string value exceeded `MaxStringBytes` (`64 MiB`) | String value longer than `67,108,864` bytes |
| **Safety Guardrails** | `key_limit_exceeded` | Distinct keys exceeded `MaxKeysPerDoc` (`100,000`) in one object or `MaxTotalKeys` (`100,000`) across the payload | Object or stream with `100,001+` unique keys |

---

## 5. Design Decisions & Edge-Case Behavior Matrix

This section documents how `pkg/sift` behaves on ambiguous or adversarial inputs and **why** each trade-off was chosen (see [DECISIONS.md](DECISIONS.md) for the broader rationale and [samples/README.md](../samples/README.md) for matching `.bin` fixtures).

| # | Scenario & Example Input | Pulled `Keys` | Diagnostic | Why & Trade-Off |
| :--- | :--- | :--- | :--- | :--- |
| **1** | **Partial / unclosed outer `{` wrapping a complete inner `{...}`**<br>e.g. `{"test": {"orderId":"A1B2-9F"}\xEF...` or `{"outer":{"inner":1}` (EOF) | `[]` (none) | `malformed_json` (on `0xEF`) or `truncated_json` (on EOF) | **No inner extraction from broken outer `{`**: Even though the inner `{"orderId":"A1B2-9F"}` closed cleanly, the outer `{"test": ...` never closed. Rewinding to the inner `{` would falsely extract `"orderId"` while hiding the fact that its parent object broke. We discard staged keys and report the failure offset instead. |
| **2** | **Mixed valid + malformed + valid objects in one payload**<br>e.g. `{"first":1}\x00{"broken":"val\x00{"second":2,"nested":{"ok":true}}` | `["first", "second", "nested", "ok"]` | `malformed_json` (1 diagnostic for the middle fragment) | **Best-effort isolation**: One corrupt fragment never aborts scanning for subsequent valid JSON objects in the same payload. |
| **3** | **False-start `{` in binary header + `{`/`}` inside a string**<br>Sample Payload C: `...{BB\x00\xE1{"note":"use { with care","status":"ok"}...` | `["note", "status"]` | None (`FalseStartsSkipped >= 1`) | `{BB` fails the fast-path quote/`}` check silently; inside `"use { with care"`, the lexer tracks string literal state so `{` is treated as character data, not a nested object. |
| **4** | **Nested objects, arrays of objects, key collisions & special keys**<br>Sample Payload B + `{"warehouse":{"zone":"W1"},"shipping":{"zone":"S2"},"a.b":1}` | `["warehouse", "zone", "shipping", "a.b"]` | None | **Flat keys in encounter order**: Matches the Proposal v0 sketch and deduplicates repeated field names (`"zone"` appears once). Trade-off: colliding field names from different branches collapse (documented in [DECISIONS.md](DECISIONS.md#d1-flat-keys-vs-canonical-paths-key-collision-trade-off)). |
| **5** | **Top-level arrays (`[]`, `[1,2,3]`, `[{"a":1}]`) & stray `[` noise**<br>e.g. `[]\x01[1,2,3]\x02[{"strayId":"OK"}\x03{}\x04[{"arrId":42},{"kind":"array-of-objects"}]` | `["strayId", "arrId", "kind"]` | None (`no_json_found` if no `{...}` exists) | Scanning only at `{` skips primitive/empty arrays (`[]`, `[1,2,3]`) and stray `[` bytes in one pass without rewind logic, while cleanly extracting keys from objects inside top-level arrays. Document counts are omitted rather than miscounting `[{}, {}]` as 2 documents. |
| **6** | **Invalid raw UTF-8 inside JSON strings**<br>e.g. `{"a":"\xFF"}{"b":2}` or `{"a":"\xC2{"b":2}` | `["b"]` | `invalid_utf8` | `pkg/sift` validates multi-byte UTF-8 sequences strictly (stricter than Go's `encoding/json.Valid`, which tolerates/replaces invalid UTF-8). This lets the carver reject random binary bytes masquerading as strings immediately without swallowing adjacent `{`. |
| **7** | **Diagnostic noise suppression**<br>e.g. `{BB`, `{unquoted:1}`, binary ending in `{` | `[]` | `no_json_found` (or none if valid objects exist) | To avoid flooding operators with thousands of warnings from normal binary headers, failures are recorded as `Diagnostic` entries only after parsing `"key":` (`plausibleJSON`), hitting EOF mid-key (`{"ord`), or breaching a guardrail. Earlier failures increment `Stats.FalseStartsSkipped`. Trade-off: `{unquoted:1}` is treated as a false start rather than a diagnostic. |
| **8** | **Deep nesting attack (`> MaxDepth`)**<br>e.g. 80 nested `{"d":...1...}` | `["d"]` | `depth_limit_exceeded` (capped at `MaxDiagnostics`) | Iterative stack prevents Go stack overflow. When `MaxDepth` triggers, the unconsumed `{` at level 65 allows the innermost `<= 64`-level subtree to be carved as valid RFC 8259 JSON while still surfacing `depth_limit_exceeded`. |
| **9** | **Streaming `OnValue` hook behavior** | N/A | N/A | `OnValue(key, kind)` fires *during* scanning before the closing `}` confirms the whole object is valid. Any future value-extraction consumer must stage values per candidate and discard them if the candidate fails, matching how `docKeys` works. |

---

## 6. Phase 2 Service Architecture (`cmd/siftd` & `internal/*`)

While `pkg/sift` is a pure, stdlib-only streaming library, Phase 2 wraps it in the `siftd` HTTP service so downstream teams and the React dashboard can upload batches asynchronously, stream progress, and inspect stored flat keys and diagnostics without embedding Go code.

### 6.1 Service Package Map

| Package / File | Responsibility | Key Symbols |
| :--- | :--- | :--- |
| [cmd/siftd/main.go](../cmd/siftd/main.go) | CLI flags, environment config, SQLite/pipeline startup, graceful `SIGINT`/`SIGTERM` shutdown | `main` |
| [api/openapi.yaml](../api/openapi.yaml) & [api/embed.go](../api/embed.go) | OpenAPI 3.1 contract embedded in binary and served at `GET /openapi.yaml` | `OpenAPISpec` |
| [internal/ingest/ingest.go](../internal/ingest/ingest.go) | Streaming upload spooler (`octet-stream`, `multipart/form-data`, `vnd.ripsim.framed`) | `SpoolBatch`, `WriteFramedPayloads`, `Limits`, `DefaultLimits` |
| [internal/store/store.go](../internal/store/store.go) & [internal/store/sqlite.go](../internal/store/sqlite.go) | `Store` interface + pure-Go SQLite WAL persistence | `Store`, `SQLiteStore`, `OpenSQLite`, `Batch`, `PayloadExtract`, `HexContext` |
| [internal/pipeline/service.go](../internal/pipeline/service.go) | Bounded worker pool, restart recovery, progress updates, spool cleanup | `Service`, `NewService`, `UploadBatch`, `SubscribeBatch`, `CaptureHexContext` |
| [internal/pipeline/events.go](../internal/pipeline/events.go) & [internal/pipeline/metrics.go](../internal/pipeline/metrics.go) | Non-blocking per-batch SSE fan-out and JSON observability metrics | `EventBroker`, `BatchEvent`, `Metrics`, `MetricsSnapshot` |
| [internal/api/server.go](../internal/api/server.go) & [internal/api/handlers.go](../internal/api/handlers.go) | Stdlib `http.ServeMux` routes, CORS, request IDs, `slog` access logs, optional auth, rate limiter, SPA static serving, SSE | `Server`, `NewServer`, `ServerConfig` |

### 6.2 Service Data & Lifecycle Flow

```mermaid
flowchart LR
    Client["Client / React UI"] -->|"POST /v1/batches"| HTTP["internal/api (CORS, Auth, RequestID)"]
    HTTP -->|"Stream bytes (no io.ReadAll)"| Ingest["internal/ingest (SpoolBatch)"]
    Ingest -->|"Write raw bytes"| Spool["Disk Spool: data/spool/{batchId}/{idx}.bin"]
    Ingest -->|"Insert busy batch"| DB["SQLite WAL Store (internal/store)"]
    HTTP -->|"Enqueue batchId (503 if full)"| Queue["Bounded Job Queue (default 64)"]
    HTTP -->|"202 Accepted"| Client

    Queue -->|"Workers (NumCPU)"| Worker["internal/pipeline Worker"]
    Spool -->|"os.Open -> io.Reader"| Worker
    Worker -->|"Extract(ctx, file)"| Core["pkg/sift Streaming Carver"]
    Core -->|"OnProgress"| DB
    Core -->|"OnProgress"| Broker["SSE EventBroker"]
    Worker -->|"Capture +-32B hex context on diagnostics"| Spool
    Worker -->|"os.Remove spool file + CompletePayload"| DB
    Worker -->|"Record counts and latency"| Metrics["Metrics (GET /metrics)"]

    Client -->|"GET /v1/batches/{id}/events"| Broker
    Client -->|"GET /v1/batches/{id}"| DB
```

### 6.3 Phase 2 Architectural Decisions

1. **Immediate disk spooling + immediate deletion after extraction**: `internal/ingest` streams uploads straight to `data/spool/{batchId}/{idx}.bin` with zero full-payload memory buffering. As soon as `pkg/sift` finishes a payload, the worker captures a compact `±32`-byte `HexContext` around each diagnostic offset (`internal/pipeline/hexcontext.go`), persists it to SQLite, and deletes the spool file immediately so disk usage stays bounded.
2. **Bounded queue with `503` backpressure**: `UploadBatch` checks queue capacity up front and uses a non-blocking send. If the worker queue is full, it cleans up any spooled files, rolls back the DB record, and returns `503 Service Unavailable` with `Retry-After: 2`.
3. **3-state batch status (`busy` / `completed` / `failed`)**: A batch whose payloads contain malformed/truncated JSON still finishes as `"completed"` (surfacing `diagnosticsCount`, `payloadsWithDiagnostics`, and per-payload `diagnostics[]`), while `"failed"` is reserved for unrecoverable system/I/O failures.
4. **Race-free SSE subscription**: `SubscribeBatch` registers the channel in `EventBroker` *before* querying SQLite for the initial `snapshot`, ensuring no `payload_completed` or `batch_completed` event can slip between snapshot read and stream start.
5. **Single-connection SQLite WAL**: `OpenSQLite` enables `WAL` + `busy_timeout=5000` and sets `SetMaxOpenConns(1)` so concurrent worker progress updates never trigger `SQLITE_BUSY` errors.
6. **Restart recovery**: On startup, `Service.Start` scans `ListBusyBatches`: if all remaining payload spool files exist on disk, the batch is re-queued cleanly; otherwise leftover spool files are deleted and the batch is finalized as `"failed"` with `"interrupted by server restart"`.

---

## 7. Operator Dashboard & Single-Container Deployment (Phase 3)

Phase 3 adds a React `19.3` + TypeScript `6.0` + Vite `8.4` + Tailwind CSS `4` operator workbench in [web/](../web/), packaged alongside `siftd` into a single container via [Dockerfile](../Dockerfile).

### 7.1 Frontend Architecture (`web/src/`)

```text
HeaderBar (healthz + cold-start banner + metrics + Swagger link + Light/Dark toggle)
├── Left Column
│   ├── UploadPanel (Files tab: staged editable batch; Raw Hex tab: hex parser -> stage or immediate upload)
│   └── BatchList (All / Busy / Completed / Failed filters, pagination, conditional 10s live progress refresh)
└── Right Column (BatchDetail via useBatchStream)
    ├── Progress Header + Payload Selector Strip (All or #0..#N)
    ├── KeyBrowser (Flat key pills, filter, Copy / Export JSON / Export CSV)
    └── DiagnosticViewer (Plain-English guidance + metadata chips + 16-byte Hex/ASCII context highlighting start & focus bytes)
```

### 7.2 Phase 3 Design Decisions

1. **Live SSE with automatic HTTP polling fallback (`useBatchStream`)**: Subscribes to `GET /v1/batches/{batchId}/events` while a batch is `busy`. If `EventSource` errors or disconnects (e.g., proxy timeout or mobile suspend), `useBatchStream` closes the stream and automatically polls `GET /v1/batches/{batchId}` every `1.5s` until the batch reaches `completed` or `failed`. Already-terminal (`completed`/`failed`) batches load via a single REST `GET` without opening SSE.
2. **Staged multi-payload uploads + Raw Hex workbench (`UploadPanel`)**: Operators can drag-and-drop multiple `.bin` files into an editable staging list OR paste hex dumps into the **Raw Hex** tab (`0x`-prefixed, space-separated, or contiguous hex), validate decoded byte counts inline, and either **Stage into Batch** (combining multiple files/hex buffers into one `multipart/form-data` batch) or **Extract Now**.
3. **Render free-tier cold-start resilience**: Polling `/healthz` surfaces a non-blocking `Waking up / reconnecting…` banner if the hosted container is waking from sleep, and a lightweight per-IP token-bucket rate limiter (`internal/api/ratelimit.go`, configurable via `-rate-limit-rpm` / `SIFT_RATE_LIMIT_RPM`) guards `POST /v1/batches` with `429 Too Many Requests` + `Retry-After`.
4. **Same-origin static SPA serving (`-static-dir`)**: `siftd` serves built `web/dist` assets directly at `/` (with `immutable` caching on `/assets/*` and SPA fallback to `index.html` for unknown non-API GET routes), while keeping `/v1/*` JSON 404/API semantics, `/docs`, `/openapi.yaml`, `/healthz`, and `/metrics` isolated.

---

## 8. Quick Orientation for Contributors & AI Agents

1. **Before editing Go or Frontend code**: Read [AGENT.md](AGENT.md) — in particular, `pkg/sift` must stay **stdlib-only**, never break the **Peek-Before-Fail** invariant, and keep `encoding/json.Valid` true on every carved `{...}` object in fuzz testing; `web/` enforces TypeScript 6 strict compiler flags, React 19 Compiler-safe hooks, and ESLint `--max-warnings=0`.
2. **API Contract**: See [API.md](API.md) and [api/openapi.yaml](../api/openapi.yaml) for endpoint payloads, SSE event schemas, and error codes.
3. **Verify every change**:
   * Go: `gofmt -l cmd internal pkg`, `go vet ./cmd/... ./internal/... ./pkg/...`, `go fix -diff ./cmd/... ./internal/... ./pkg/...`, `go test -race ./cmd/... ./internal/... ./pkg/...`, plus `go test -run=^$ -bench=. -benchmem ./pkg/sift` and `go test -fuzz=FuzzExtract -fuzztime=5s ./pkg/sift` after modifying `pkg/sift`.
   * Frontend (`web/` under Node 26 LTS): `npm run format:check`, `npm run lint`, `npm run typecheck`, `npm test`, and `npm run build`.
