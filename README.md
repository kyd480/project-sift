# Project Sift

**Binary Payload Key Extraction Pipeline** built from the [Project Sift Epic Proposal](docs/RiPSIM-Project-Sift-Epic-Proposal.pdf).

Project Sift ingests opaque binary partner payloads, carves embedded RFC 8259 JSON documents in a single bounded-memory streaming pass, and exposes extracted schema keys and structured diagnostics to downstream consumers and operators.

See [ARCHITECTURE.md](ARCHITECTURE.md) for a high-level walkthrough, data flow diagrams, bounded rewind details, and edge-case design decisions, [API.md](API.md) (and [api/openapi.yaml](api/openapi.yaml)) for the HTTP API contract, and [AGENT.md](AGENT.md) for engineering and linting standards.

## Architecture & Phase Status

| Phase | Component | Status |
| :--- | :--- | :--- |
| **Phase 1** | `pkg/sift` — Zero-dependency streaming binary JSON carver & key extractor | Complete |
| **Phase 2** | `cmd/siftd` — Go `1.27.4` HTTP API, `modernc.org/sqlite` (`v1.64.x`) WAL store, worker pool, SSE, OpenAPI 3.1 | Complete |
| **Phase 3** | `web/` — React `19.3` + TypeScript `6.0` + Vite `8.4` + Tailwind CSS `4` operator dashboard | Planned |
| **Phase 4** | End-to-end integration tests, performance report, final docs | Planned |

## Requirements

* **Go**: `1.27.4+` (`pkg/sift` uses the Go standard library only — zero external dependencies; `cmd/siftd` uses pure-Go `modernc.org/sqlite` `v1.64.x`)
* **Node.js**: `26 LTS+` (for the Phase 3 React `19.3` / TypeScript `6.0` / Vite `8.4` / Tailwind CSS `4` dashboard, tested with Vitest `5.1` + React Testing Library `16.3` and linted with ESLint `10` + Prettier `3.10`)

## Key Extraction Semantics

Project Sift performs **best-effort valid-document extraction**:

* **Complete valid documents only**: Keys are staged per candidate JSON document and committed only when the root `{...}` or `[...]` closes cleanly. Truncated or malformed fragments are recorded in `Diagnostics` with byte offsets and never pollute `Keys`.
* **Canonical dot-bracket paths (`KeyFormatPaths`, default)**: Preserves nesting hierarchy and prevents collisions (`{"a.b":1}` becomes `["a.b"]`, distinct from `{"a":{"b":1}}` -> `a.b`).
* **Flat leaf keys (`KeyFormatFlat`, optional)**: Deduplicated key names without nesting prefixes for v0 compatibility.

### Proposal Sample Payloads

| Sample | Embedded JSON | `KeyFormatPaths` (default) | `KeyFormatFlat` | Edge Case Handled |
| :--- | :--- | :--- | :--- | :--- |
| **Payload A** | `{"orderId":"A1B2-9F"}` | `orderId` | `orderId` | Binary header & trailing bytes |
| **Payload B** | `{"sku":"X-100","qty":5,"warehouse":{"zone":"C4"}}` | `sku`, `qty`, `warehouse`, `warehouse.zone` | `sku`, `qty`, `warehouse`, `zone` | Nested objects |
| **Payload C** | `{"note":"use { with care","status":"ok"}` | `note`, `status` | `note`, `status` | False-start `0x7B` (`{BB`) in binary header + `{` inside string value |

## Library Quickstart (`pkg/sift`)

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/ripsim/project-sift/pkg/sift"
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

	fmt.Println("Canonical paths:", res.KeysWithFormat(sift.KeyFormatPaths))
	fmt.Println("Flat keys:", res.KeysWithFormat(sift.KeyFormatFlat))
	fmt.Printf("Docs: %d, Diagnostics: %d\n", res.Stats.DocumentsFound, len(res.Diagnostics))
}
```

For in-memory slices, call `sift.ExtractBytes(ctx, data)`.

## Running the HTTP API Service (`cmd/siftd`)

```bash
go run ./cmd/siftd
```

The server listens on `:8080` by default (storing SQLite state in `data/sift.db` and temporary upload spools in `data/spool`), serves interactive **Swagger UI** at `http://localhost:8080/docs` (`/swagger` redirects to `/docs`), serves the OpenAPI 3.1 spec at `GET /openapi.yaml`, health probes at `GET /healthz`, and JSON metrics at `GET /metrics`. See [API.md](API.md) for full `curl` examples, SSE streaming, flags, and environment variables.

## Development & Verification

Run all standard checks under Go `1.27.4`:

```bash
gofmt -l .                                            # List any Go files not formatted per standard gofmt style (empty output = pass)
go vet ./...                                          # Run static analysis across all packages to catch suspicious constructs and bugs
go fix -diff ./...                                    # Preview any Go 1.27 API/syntax modernization diffs without modifying files (empty output = up to date)
go test -v -race ./...                                # Run all unit and adversarial tests verbosely with the Go race detector enabled
go test -run=^$ -bench=. -benchmem ./pkg/sift         # Run benchmarks only (skipping unit tests) and report throughput + heap allocations per op
go test -fuzz=FuzzExtract -fuzztime=10s ./pkg/sift    # Fuzz-test Extract for 10s against randomized inputs and the encoding/json.Valid oracle
```
