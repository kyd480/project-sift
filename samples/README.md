# Sample Binary Payloads (`samples/`)

Pre-built binary payloads for exercising the Project Sift carver (`pkg/sift`), HTTP API (`cmd/siftd`), and React dashboard (`web/`).

All outputs below were verified against `sift.Extract` using `DefaultOptions()`.

## 1. Proposal Sample Payloads

| File | Size | Embedded JSON / Binary Framing | Expected `keys` | Expected Diagnostics / Stats |
| :--- | ---: | :--- | :--- | :--- |
| [payload-a.bin](payload-a.bin) | 39 B | Binary framing wrapping `{"orderId":"A1B2-9F"}` | `orderId` | 0 diags |
| [payload-b.bin](payload-b.bin) | 65 B | Binary framing wrapping nested object `{"sku":"X-100","qty":5,"warehouse":{"zone":"C4"}}` | `sku`, `qty`, `warehouse`, `zone` | 0 diags |
| [payload-c.bin](payload-c.bin) | 53 B | `{BB` binary false-start + `{"note":"use { with care","status":"ok"}` | `note`, `status` | 0 diags, `FalseStartsSkipped: 1` |
| [payload-abc-framed.bin](payload-abc-framed.bin) | 169 B | `application/vnd.ripsim.framed` stream (`[4B uint32 len][bytes]`) packing Payload A, B, and C | `#0`: `orderId`<br>`#1`: `sku`, `qty`, `warehouse`, `zone`<br>`#2`: `note`, `status` | 3 payloads (`0` diags) |

Test `payload-abc-framed.bin` against `siftd`:

```bash
curl -X POST http://localhost:8080/v1/batches \
  -H "Content-Type: application/vnd.ripsim.framed" \
  --data-binary @samples/payload-abc-framed.bin
```

## 2. Design Decision Edge-Case Payloads ([ARCHITECTURE.md Section 5](../docs/ARCHITECTURE.md#5-design-decisions--edge-case-behavior-matrix))

| File | Decision # | Size | Edge Case Exercised | Expected `keys` | Expected Diagnostics / Stats |
| :--- | :---: | ---: | :--- | :--- | :--- |
| [edge-01-partial-outer.bin](edge-01-partial-outer.bin) | #1 | 58 B | Unclosed outer `{"test": {"orderId":"A1B2-9F"}\xEF...` | *(none)* | `malformed_json` @ `48` (outer failure discards inner `orderId`) |
| [edge-01b-truncated-eof.bin](edge-01b-truncated-eof.bin) | #1 | 23 B | Truncated object hitting EOF: `{"outer":{"inner":1}` | *(none)* | `truncated_json` @ `23` (`EOF` highlight in Hex viewer) |
| [edge-02-mixed-valid-malformed-valid.bin](edge-02-mixed-valid-malformed-valid.bin) | #2 | 73 B | Valid object + corrupt middle object + valid nested object | `first`, `second`, `nested`, `ok` | `malformed_json` @ `37` |
| [edge-03-false-starts-and-string-braces.bin](edge-03-false-starts-and-string-braces.bin) | #3 | 60 B | Multiple `{` false starts (`{{{{BB`, `{XX`) + `{`/`}` inside string value | `note`, `status` | 0 diags, `FalseStartsSkipped: 5` |
| [edge-04-nested-flat-dedup-and-special-keys.bin](edge-04-nested-flat-dedup-and-special-keys.bin) | #4 | 134 B | Colliding `"zone"` across `warehouse`/`shipping` + nested array of objects + special keys (`"a.b"`, `""`, `"quote\"key"`) | `warehouse`, `zone`, `shipping`, `a.b`, `items`, `id`, `meta.v1`, `tag`, `""`, `quote"key` | 0 diags (`zone` deduplicated in encounter order) |
| [edge-05-root-arrays-and-stray-bracket.bin](edge-05-root-arrays-and-stray-bracket.bin) | #5 | 76 B | Primitive arrays (`[]`, `[1,2,3]`) skipped; stray `[` + `{}` + `[{"arrId":42},{"kind":"array-of-objects"}]` | `strayId`, `arrId`, `kind` | 0 diags (single-pass `{` scanning; no rewind) |
| [edge-06-invalid-utf8.bin](edge-06-invalid-utf8.bin) | #6 | 46 B | Invalid UTF-8 `0xC2` immediately followed by `{"recovered":true,"next":{"v":2}}` | `recovered`, `next`, `v` | `invalid_utf8` @ `11` (recovered via Peek-Before-Fail) |
| [edge-07-noise-only-no-json.bin](edge-07-noise-only-no-json.bin) | #7 | 23 B | Binary noise, `{BB`, `{unquoted:1}`, and trailing `{` only | *(none)* | `no_json_found` @ `23`, `FalseStartsSkipped: 3` |
| [edge-08-deep-nesting.bin](edge-08-deep-nesting.bin) | #8 | 485 B | 80 nested `{"d":...}` objects exceeding `MaxDepth: 64` | `d` | `depth_limit_exceeded` @ `322` |

## 3. Live In-Progress Streaming Validation Payload

* **`samples/long-stream.bin`** (~170.2 MiB, `178,503,058 B`, **gitignored** so Git stays compact):
  * Upload via the dashboard (`Files` tab) to watch `status: "busy"`, the `Live SSE` transport badge, throttled `progress` events updating payload/byte percentages (~1.8s extraction time), and a final diagnostic (`invalid_utf8` @ `89251539`) alongside all 11 flat keys:
    * `stream`, `seq`, `region`, `metrics`, `cpu`, `latencyMs`, `items`, `sku`, `qty`, `meta`, `zone`
  * Note: ensure `-max-payload-bytes` is at least `180 MiB` (default `siftd` local setting is `256 MiB`).
