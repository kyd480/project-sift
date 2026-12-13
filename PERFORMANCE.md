# Project Sift — Performance, Memory & Fuzzing Report

Measured benchmark, streaming memory, end-to-end HTTP pipeline, and fuzzing results for Project Sift.

---

## 1. Test Environment

* **Machine**: Apple M1 Pro (`darwin/arm64`, `Darwin 27.0.0`)
* **Go Toolchain**: `go1.27.4` (`GOMAXPROCS=8`)
* **Node.js (Frontend Bundle)**: `v26.15.0`
* **Options**: `sift.DefaultOptions()` (`ReadBufferSize: 64 KiB`, `MaxDepth: 64`, `MaxKeysPerDoc: 100,000`, `MaxTotalKeys: 100,000`, `MaxDiagnostics: 100`)

---

## 2. Core Carver Microbenchmarks (`pkg/sift`)

Command run (`-count=3 -benchmem`):

```bash
go test -run=^$ -bench=. -benchmem -count=3 ./pkg/sift
```

| Benchmark | Workload | Throughput (MB/s) | Latency (`ns/op`) | Bytes Alloc (`B/op`) | Allocs (`allocs/op`) | Notes |
| :--- | :--- | ---: | ---: | ---: | ---: | :--- |
| **`BenchmarkExtractSamplePayloads-8`** | Combined Proposal Payloads A + B + C (`157 B`) | `19.76 – 21.39` | `7,339 – 7,946` | `67,256` | `25` | Fixed `64 KiB` `byteWindow` setup dominates small-input byte count |
| **`BenchmarkExtract10MiBStream-8`** | `10 MiB` binary framing + nested JSON objects & arrays | **`199.29 – 204.48`** | `51.28 ms – 52.62 ms` | `454,920` | `48,473` | Single-pass streaming across `~10 MiB` of interleaved noise and objects |
| **`BenchmarkExtractBraceStorm-8`** | `1 MiB` of consecutive `0x7B` (`{`) noise bytes followed by `{"ok":true}` | **`50.59 – 51.58`** | `20.33 ms – 20.73 ms` | `66,776` | **`13`** | Zero per-false-start heap allocations across 1,048,576 `{` bytes |

---

## 3. Large-Stream Memory & End-to-End Pipeline Measurements

Measured outside microbenchmark loops using live streaming readers, `runtime.MemStats` GC snapshots, and a compiled `siftd` server backed by SQLite WAL:

| Scenario | Payload Size | Elapsed Time | Effective Throughput | Keys / Diagnostics | Memory & Disk Footprint |
| :--- | ---: | ---: | ---: | :--- | :--- |
| **Core `sift.Extract` (`100 MiB` synthetic binary + JSON stream)** | `104,857,600 B` (`100 MiB`) | `670 ms` | **`149.31 MB/s`** | `6` keys (`batch`, `metrics`, `ok`, `items`, `sku`, `qty`) / `0` diags | **Live heap delta: `+240 B`**; cumulative allocs: **`0.07 MiB`** |
| **`siftd` End-to-End HTTP Pipeline (`POST /v1/batches` → disk spool → async worker → SQLite WAL → cleanup)** | `67,108,864 B` (`64 MiB`) | `700 ms` | **`91.37 MB/s`** | `6` keys / `0` diags | **`0` remaining spool files/dirs** (`data/spool` emptied immediately upon payload completion) |
| **Local Large Validation Stream (`samples/long-stream.bin`)** | `178,503,058 B` (`~170.2 MiB`) | `1.791 s` | **`95.06 MB/s`** | `11` keys / `1` diag (`invalid_utf8` @ `89251539`), `1,446,540` false starts skipped | Bounded single-pass `64 KiB` window |

### Why Memory Stays $O(1)$ Under Large & Adversarial Inputs

1. **Streaming I/O everywhere**: `internal/ingest` streams uploads straight to `data/spool/{batchId}/{idx}.bin` without calling `io.ReadAll`, and `pkg/sift` reads via a fixed `64 KiB` `byteWindow`.
2. **Zero-DOM value skipping**: Values are validated byte-by-byte and discarded without allocating strings or AST nodes on the heap.
3. **Hard guardrails**: `MaxDepth` (`64`), `MaxKeyBytes` (`64 KiB`), `MaxStringBytes` (`64 MiB`), `MaxKeysPerDoc` (`100,000`), `MaxTotalKeys` (`100,000`), and `MaxDiagnostics` (`100`) prevent memory exhaustion even under pathological inputs.
4. **Immediate spool reclamation**: Raw spooled payloads are deleted immediately after `±32`-byte `HexContext` capture, keeping disk footprint small on ephemeral free-tier hosts (`512 MB` RAM).

---

## 4. Fuzz & Oracle Verification

Command run (`10s` fuzzing against 8 workers):

```bash
go test -fuzz=FuzzExtract -fuzztime=10s ./pkg/sift
```

* **Total executions**: `1,301,449` runs across `375` seed/corpus inputs (expanded to `403` interesting corpus entries)
* **Peak rate**: `~149,863 execs/sec`
* **Panics / Crashes / Oracle Violations**: **`0`**
* **Oracle checks enforced on every fuzz input**:
  * Exact `BytesProcessed == len(data)` accounting.
  * `len(Diagnostics) <= Options.MaxDiagnostics`.
  * Every committed `{...}` object slice satisfies `encoding/json.Valid(data[startOffset:endOffset])`.

---

## 5. Reproducing Tests & Benchmarks

```bash
# Race-detector suite (library, ingest, SQLite store, pipeline, HTTP + E2E tests)
go test -count=1 -race ./cmd/... ./internal/... ./pkg/...

# Microbenchmarks with allocation reporting
go test -run=^$ -bench=. -benchmem -count=3 ./pkg/sift

# Fuzz testing against encoding/json.Valid
go test -fuzz=FuzzExtract -fuzztime=10s ./pkg/sift
```
