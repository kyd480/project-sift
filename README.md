# Project Sift

**Binary Payload Key Extraction Pipeline** — a single-pass streaming JSON carver, async HTTP ingestion service, and React operator dashboard.

Project Sift ingests opaque binary partner payloads, carves embedded RFC 8259 JSON objects in a single bounded-memory streaming pass, and exposes extracted flat schema keys and structured diagnostics to downstream consumers and operators.

See [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) for a high-level walkthrough, data flow diagrams, diagnostic catalog, and edge-case behavior, [docs/DECISIONS.md](docs/DECISIONS.md) for engineering trade-offs, [docs/API.md](docs/API.md) (and [api/openapi.yaml](api/openapi.yaml)) for the HTTP API contract, [docs/PERFORMANCE.md](docs/PERFORMANCE.md) for throughput, memory, and fuzzing results, and [docs/AGENT.md](docs/AGENT.md) for engineering and linting standards.

## Architecture & Phase Status

| Phase | Component | Status |
| :--- | :--- | :--- |
| **Phase 1** | `pkg/sift` — Zero-dependency streaming binary JSON carver & key extractor | Complete |
| **Phase 2** | `cmd/siftd` — Go `1.27.4` HTTP API, `modernc.org/sqlite` (`v1.64.x`) WAL store, worker pool, SSE, OpenAPI 3.1 | Complete |
| **Phase 3** | `web/` — React `19.3` + TypeScript `6.0` + Vite `8.4` + Tailwind CSS `4` operator dashboard + single-container `Dockerfile` | Complete |
| **Phase 4** | End-to-end integration tests ([e2e_test.go](internal/api/e2e_test.go)), performance & memory report ([PERFORMANCE.md](docs/PERFORMANCE.md)), final docs | Complete |

## Repository Layout

```text
├── pkg/sift/            # Stdlib-only streaming JSON carver, key extractor, fuzz & bench tests
├── cmd/siftd/           # HTTP server entrypoint + CLI flags / env configuration
├── internal/
│   ├── ingest/          # Streaming spoolers (octet-stream, multipart, length-prefixed framed)
│   ├── pipeline/        # Bounded worker pool, SSE EventBroker, Metrics, HexContext capture
│   ├── store/           # Store interface + pure-Go SQLite WAL persistence
│   └── api/             # Stdlib ServeMux handlers, auth, CORS, rate limiter, SPA static serving, E2E tests
├── api/                 # Embedded OpenAPI 3.1 spec + Swagger UI (/docs)
├── web/                 # React 19.3 + TypeScript 6.0 + Vite 8.4 + Tailwind CSS 4 operator workbench
├── samples/             # Sample payloads (payload-a/b/c.bin) + design-decision edge cases
└── docs/
    ├── ARCHITECTURE.md  # Diagrams, package maps, and 9-code diagnostic reference
    ├── DECISIONS.md     # Trade-off log (flat keys, single-pass scanning, normalized SQLite schema)
    ├── API.md           # HTTP API walkthrough & curl examples
    ├── PERFORMANCE.md   # Benchmark, memory footprint, and 1.3M-run fuzz report
    └── AGENT.md         # Go & Frontend coding, linting, and testing standards
```

## Requirements

* **Go**: `1.27.4+` (`pkg/sift` uses the Go standard library only — zero external dependencies; `cmd/siftd` uses pure-Go `modernc.org/sqlite` `v1.64.x`)
* **Node.js**: `26 LTS+` (for the Phase 3 React `19.3` / TypeScript `6.0` / Vite `8.4` / Tailwind CSS `4` dashboard, tested with Vitest `5.1` + React Testing Library `16.3` and linted with ESLint `9.39` + Prettier `3.10`)

## Key Extraction Semantics

Project Sift performs **best-effort valid-object flat key extraction**:

* **Complete valid objects only**: Keys are staged per candidate JSON object and committed only when the root `{...}` closes cleanly. Truncated or malformed fragments are recorded in `Diagnostics` with byte offsets and never pollute `Keys`.
* **Deduplicated flat keys**: Extracts unique field names in encounter order across nested objects and arrays of objects (aligned with the Proposal v0 sketch). See [docs/DECISIONS.md](docs/DECISIONS.md) for the key-collision trade-off and upgrade path.

### Proposal Sample Payloads

| Sample | Embedded JSON | Extracted `Keys` | Edge Case Handled |
| :--- | :--- | :--- | :--- |
| **Payload A** | `{"orderId":"A1B2-9F"}` | `orderId` | Binary header & trailing bytes |
| **Payload B** | `{"sku":"X-100","qty":5,"warehouse":{"zone":"C4"}}` | `sku`, `qty`, `warehouse`, `zone` | Nested objects |
| **Payload C** | `{"note":"use { with care","status":"ok"}` | `note`, `status` | False-start `0x7B` (`{BB`) in binary header + `{` inside string value |

## Library Quickstart (`pkg/sift`)

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/kyd480/project-sift/pkg/sift"
)

func main() {
	f, err := os.Open("partner-feed.bin")
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()

	// Use defaults via sift.Extract(ctx, f) or customize guardrails via NewExtractor.
	opts := sift.DefaultOptions()
	opts.MaxDepth = 64

	ext := sift.NewExtractor(opts)
	res, err := ext.Extract(context.Background(), f)
	if err != nil {
		log.Fatal(err)
	}

	fmt.Println("Extracted keys:", res.Keys)
	fmt.Printf("Bytes: %d, Diagnostics: %d\n", res.Stats.BytesProcessed, len(res.Diagnostics))
}
```

For in-memory slices, call `sift.ExtractBytes(ctx, data)`.

## Running the HTTP API Service (`cmd/siftd`)

```bash
go run ./cmd/siftd
```

The server listens on `:8080` by default (storing SQLite state in `data/sift.db` and temporary upload spools in `data/spool`), serves interactive **Swagger UI** at `http://localhost:8080/docs` (`/swagger` redirects to `/docs`), serves the OpenAPI 3.1 spec at `GET /openapi.yaml`, health probes at `GET /healthz`, and JSON metrics at `GET /metrics`. See [docs/API.md](docs/API.md) for full `curl` examples, SSE streaming, flags, and environment variables.

## Running & Verifying the Frontend Dashboard (`web/`)

With the Go API running on `:8080` in one terminal, start the Vite dev server (proxies `/v1`, `/healthz`, `/metrics`, `/docs`, and `/openapi.yaml` to `:8080`):

```bash
cd web
npm install                 # Install dependencies under Node 26 LTS
npm run dev                 # Start local React workbench at http://localhost:5173
```

Frontend verification checks (run inside `web/` under Node `26 LTS`):

```bash
npm run format:check        # Verify Prettier 3.10 code style across web/
npm run lint                # Run ESLint flat config with --max-warnings=0 (React Compiler + jsx-a11y)
npm run typecheck           # Run TypeScript 6.0 strict compiler checks (tsc --noEmit)
npm test                    # Run Vitest 5.1 + React Testing Library unit/component suites
npm run build               # Build production static bundle into web/dist/
```

## Single-Container Docker / Render Free-Tier Deployment

The root [Dockerfile](Dockerfile) builds `web/dist` with `node:26.15.0-alpine3.25`, compiles a static `siftd` binary with `golang:1.27.5-alpine3.25`, and runs on `gcr.io/distroless/static-debian13:nonroot` (UID `65532`, zero shell/package-manager OS attack surface) serving both the React UI (`/`) and HTTP API (`/v1/*`) on a single port (automatically honoring Render's `PORT` env var):

```bash
docker build -t project-sift .
docker run --rm -p 8080:8080 \
  -e SIFT_MAX_PAYLOAD_BYTES=10485760 \
  -e SIFT_MAX_BATCH_PAYLOADS=25 \
  -e SIFT_WORKERS=2 \
  -e SIFT_QUEUE_SIZE=16 \
  -e SIFT_RATE_LIMIT_RPM=30 \
  project-sift
```

For **$0 free-tier hosting on Render** (512 MB RAM, ephemeral filesystem, sleeps after 15m idle):
* Use the Docker runtime pointing at `/Dockerfile` (health check path: `/healthz`).
* Set recommended resource bounds: `SIFT_MAX_PAYLOAD_BYTES=10485760`, `SIFT_MAX_BATCH_PAYLOADS=25`, `SIFT_WORKERS=2`, `SIFT_QUEUE_SIZE=16`, `SIFT_RATE_LIMIT_RPM=30`.

## Development & Verification (Go Backend)

Run all standard checks under Go `1.27.4`:

```bash
gofmt -l cmd internal pkg                               # List any Go files not formatted per standard gofmt style (empty output = pass)
go vet ./cmd/... ./internal/... ./pkg/...             # Run static analysis across all Go packages to catch suspicious constructs and bugs
go fix -diff ./cmd/... ./internal/... ./pkg/...       # Preview any Go 1.27 API/syntax modernization diffs without modifying files (empty output = up to date)
go test -v -race ./cmd/... ./internal/... ./pkg/...   # Run all unit and adversarial tests verbosely with the Go race detector enabled
go test -run=^$ -bench=. -benchmem ./pkg/sift         # Run benchmarks only (skipping unit tests) and report throughput + heap allocations per op
go test -fuzz=FuzzExtract -fuzztime=10s ./pkg/sift    # Fuzz-test Extract for 10s against randomized inputs and the encoding/json.Valid oracle
```
