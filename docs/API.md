# Project Sift — HTTP API Guide (`siftd`)

> **Machine-readable contract**: [api/openapi.yaml](../api/openapi.yaml) (also served live at `GET /openapi.yaml`).  
> **Architecture & design decisions**: [ARCHITECTURE.md](ARCHITECTURE.md) and [DECISIONS.md](DECISIONS.md).

This guide explains how to run `siftd`, upload binary partner feeds, monitor live batch progress, and consume extracted keys and diagnostics.

---

## 1. Running `siftd`

```bash
go run ./cmd/siftd
```

### Configuration Flags & Environment Variables

Flags take precedence over environment variables.

| Flag | Environment Variable | Default | Description |
| :--- | :--- | :--- | :--- |
| `-addr` | `SIFT_ADDR` (or `PORT`) | `:8080` | HTTP listen address (`PORT` sets `:<PORT>` on hosts like Render when `SIFT_ADDR` is unset) |
| `-db` | `SIFT_DB` | `data/sift.db` | SQLite WAL database path |
| `-spool` | `SIFT_SPOOL` | `data/spool` | Temp directory for streaming raw uploads before extraction |
| `-static-dir` | `SIFT_STATIC_DIR` | `""` (disabled) | Optional directory of built Vite dashboard assets (`web/dist`) served at `/` with SPA fallback |
| `-workers` | `SIFT_WORKERS` | `NumCPU` | Number of concurrent extraction workers |
| `-queue-size` | `SIFT_QUEUE_SIZE` | `64` | Bounded batch queue capacity (`503` when full) |
| `-max-payload-bytes` | `SIFT_MAX_PAYLOAD_BYTES` | `268435456` (`256 MiB`) | Max bytes per individual payload |
| `-max-batch-payloads` | `SIFT_MAX_BATCH_PAYLOADS` | `500` | Max payloads per batch |
| `-rate-limit-rpm` | `SIFT_RATE_LIMIT_RPM` | `0` (disabled) | Optional per-IP requests/minute limit on `POST /v1/batches` (`429` + `Retry-After` when exceeded) |
| `-cors-origin` | `SIFT_CORS_ORIGIN` | `http://localhost:5173` | Allowed CORS origin(s), comma-separated or `*` |
| `-api-key` | `SIFT_API_KEY` | `""` (open) | Optional static API key (`X-API-Key` or `Authorization: Bearer ...`) |

---

## 2. Authentication & CORS

* **Local-first default**: When `-api-key` is unset, all endpoints are open locally and CORS allows `http://localhost:5173` (Vite dev server).
* **Optional API Key**: When `-api-key` is configured, every route except `GET /healthz`, `GET /docs`, `GET /swagger`, `GET /openapi.yaml`, and `OPTIONS` preflight requires either `X-API-Key: <key>` or `Authorization: Bearer <key>`. Missing or invalid keys return `401 Unauthorized`. Leaving the docs routes open lets Swagger UI load in the browser and authorize `/v1/*` and `/metrics` requests via its **Authorize** button.

---

## 3. Endpoints Overview

| Method & Path | Purpose |
| :--- | :--- |
| `POST /v1/batches` | Upload 1 or many binary payloads (`202 Accepted`) |
| `GET /v1/batches` | Paginated batch history (`?limit=50&offset=0&status=`) |
| `GET /v1/batches/{batchId}` | Batch progress, per-payload extracted flat keys, diagnostics |
| `GET /v1/batches/{batchId}/events` | Live Server-Sent Events stream |
| `GET /docs` | Interactive Swagger UI (`/swagger` redirects here; open in browser at `http://localhost:8080/docs`) |
| `GET /openapi.yaml` | OpenAPI 3.1 YAML specification |
| `GET /healthz` | Liveness + SQLite readiness check (`200` / `503`) |
| `GET /metrics` | Structured JSON observability metrics |

---

## 4. Uploading Batches (`POST /v1/batches`)

`POST /v1/batches` supports three `Content-Type` formats so both the React dashboard and streaming partner feeds can integrate cleanly:

### A. Single Raw Binary Payload (`application/octet-stream`, v0-compatible)

```bash
curl -X POST http://localhost:8080/v1/batches \
  -H "Content-Type: application/octet-stream" \
  --data-binary @payload-a.bin
```

### B. Multi-File Upload (`multipart/form-data`)

```bash
curl -X POST http://localhost:8080/v1/batches \
  -F "files=@payload-a.bin" \
  -F "files=@payload-b.bin"
```

### C. Length-Prefixed Binary Stream (`application/vnd.ripsim.framed`)

Because arbitrary binary payloads can contain any byte value (`0x00`–`0xFF`, including `\n` or `\x00`), delimiter-based splitting is ambiguous. Instead, `application/vnd.ripsim.framed` prefixes each payload with an unsigned **4-byte big-endian (`uint32`, network byte order)** byte length, repeated back-to-back:

```text
[4-byte uint32 len_0][payload_0 bytes][4-byte uint32 len_1][payload_1 bytes]...
```

**Concrete byte layout ([samples/payload-abc-framed.bin](../samples/payload-abc-framed.bin), `169 B`)**:

```text
Frame #0 (Payload A, 39 B = 0x27):  00 00 00 27  DE AD BE EF ... C8 33   (43 B)
Frame #1 (Payload B, 65 B = 0x41):  00 00 00 41  CA FE BA BE ... 7A 7A   (69 B)
Frame #2 (Payload C, 53 B = 0x35):  00 00 00 35  17 03 03 00 ... D2 00   (57 B)
```

```bash
curl -X POST http://localhost:8080/v1/batches \
  -H "Content-Type: application/vnd.ripsim.framed" \
  --data-binary @samples/payload-abc-framed.bin
```

**Streaming validation rules** ([ingest.go](../internal/ingest/ingest.go#L144-L185)):
* A clean `EOF` on a 4-byte frame boundary ends the batch (at least 1 payload is required; `0` payloads returns `400 invalid_batch`).
* Truncated 1–3 byte headers or shortened frame bodies return `400 invalid_batch` and delete any temporary spool files.
* A frame length exceeding `-max-payload-bytes` fails immediately with `413 payload_too_large` before writing to disk; exceeding `-max-batch-payloads` also returns `413 payload_too_large`.
* Go helpers for encoding framed streams are provided in `ingest.WriteFramedPayloads`.

### `202 Accepted` Response

```json
{
  "batchId": "b_7f3a92c10e44",
  "status": "busy",
  "payloadCount": 2,
  "totalBytes": 103,
  "createdAt": "2026-12-10T22:40:00Z"
}
```

---

## 5. Polling Results (`GET /v1/batches/{batchId}`)

Returns batch status, aggregate progress counters, and per-payload flat extracted keys (`keys[]`), diagnostics, and stats:

```bash
curl "http://localhost:8080/v1/batches/b_7f3a92c10e44"
```

```json
{
  "batchId": "b_7f3a92c10e44",
  "status": "completed",
  "progress": {
    "totalPayloads": 1,
    "processedPayloads": 1,
    "totalBytes": 58,
    "bytesProcessed": 58
  },
  "diagnosticsCount": 1,
  "payloadsWithDiagnostics": 1,
  "createdAt": "2026-12-10T22:40:00Z",
  "updatedAt": "2026-12-10T22:40:00.012Z",
  "completedAt": "2026-12-10T22:40:00.012Z",
  "extracts": [
    {
      "payloadIndex": 0,
      "filename": "payload-0.bin",
      "status": "completed",
      "sizeBytes": 58,
      "bytesProcessed": 58,
      "keys": [],
      "diagnostics": [
        {
          "code": "malformed_json",
          "offset": 48,
          "candidateStart": 18,
          "message": "expected ',' or '}' in JSON object, got 0xEF",
          "context": {
            "startOffset": 16,
            "focusOffset": 48,
            "hex": "EF BD 07 7B 22 74 ...",
            "ascii": "...{\"test\": ..."
          }
        }
      ],
      "stats": {
        "bytesProcessed": 58,
        "falseStartsSkipped": 0,
        "diagnosticsCount": 1,
        "suppressedDiagnostics": 0
      },
      "completedAt": "2026-12-10T22:40:00.012Z"
    }
  ]
}
```

> **Note on `status`**: Top-level `status` is strictly `"busy" | "completed" | "failed"`. A payload with malformed/truncated JSON completes normally and reports `diagnosticsCount > 0`; `"failed"` is reserved for unrecoverable system/I/O failures.

---

## 6. Live Progress via SSE (`GET /v1/batches/{batchId}/events`)

```bash
curl -N "http://localhost:8080/v1/batches/b_7f3a92c10e44/events"
```

Events emitted (`text/event-stream`):
1. `snapshot` — sent immediately upon connecting with the full `Batch` snapshot.
2. `progress` — throttled byte-progress updates while a large payload is streaming.
3. `payload_completed` — emitted as each payload finishes extraction.
4. `batch_completed` or `batch_failed` — terminal event including the final `Batch` object, after which the server closes the stream cleanly.

If a client connects after the batch has already finished, the server sends `snapshot` + `batch_completed`/`batch_failed` and closes immediately.

---

## 7. Observability (`GET /metrics` & `GET /healthz`)

`GET /metrics` returns structured JSON:

```json
{
  "uptimeSeconds": 42.15,
  "activeWorkers": 0,
  "queueDepth": 0,
  "queueCapacity": 64,
  "batchesSubmitted": 3,
  "batchesRejectedQueueFull": 0,
  "batchesCompleted": 3,
  "batchesFailed": 0,
  "payloadsProcessed": 5,
  "payloadsFailed": 0,
  "bytesProcessed": 1048576,
  "diagnosticsTotal": 1,
  "diagnosticsByCode": {
    "malformed_json": 1
  },
  "extractionLatencyMs": {
    "count": 5,
    "minMs": 0.12,
    "maxMs": 3.45,
    "avgMs": 0.94
  }
}
```

---

## 8. Error Responses

All error responses return a uniform JSON envelope (`{"error":{"code":"...","message":"..."}}`):

| HTTP Status | `error.code` | Cause |
| :--- | :--- | :--- |
| `400` | `invalid_batch` / `invalid_query` | Empty upload, truncated length-prefixed frame, bad query param |
| `401` | `unauthorized` | Missing or invalid API key (when `-api-key` is configured) |
| `404` | `batch_not_found` | Unknown `batchId` |
| `413` | `payload_too_large` | Payload exceeds `-max-payload-bytes` or batch exceeds `-max-batch-payloads` |
| `415` | `unsupported_media_type` | `Content-Type` other than `octet-stream`, `vnd.ripsim.framed`, or `multipart/form-data` |
| `429` | `rate_limited` | Per-IP `POST /v1/batches` rate limit exceeded (`Retry-After` seconds included) |
| `503` | `queue_full` / `unhealthy` | Worker queue saturated (`Retry-After: 2`) or SQLite probe failed |
