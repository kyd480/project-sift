# Sample Binary Payloads (`samples/`)

Pre-built binary payloads for exercising the Project Sift carver (`pkg/sift`), HTTP API (`cmd/siftd`), and React dashboard (`web/`).

All outputs below were verified against `sift.Extract` using `DefaultOptions()`.

## 1. Proposal Sample Payloads

| File | Size | Embedded JSON / Binary Framing | Expected `paths` Keys | Expected `flat` Keys | Expected Diagnostics / Stats |
| :--- | ---: | :--- | :--- | :--- | :--- |
| [payload-a.bin](payload-a.bin) | 39 B | Binary framing wrapping `{"orderId":"A1B2-9F"}` | `orderId` | `orderId` | 0 diags, 1 doc |
| [payload-b.bin](payload-b.bin) | 65 B | Binary framing wrapping nested object `{"sku":"X-100","qty":5,"warehouse":{"zone":"C4"}}` | `sku`, `qty`, `warehouse`, `warehouse.zone` | `sku`, `qty`, `warehouse`, `zone` | 0 diags, 1 doc |
| [payload-c.bin](payload-c.bin) | 53 B | `{BB` binary false-start + `{"note":"use { with care","status":"ok"}` | `note`, `status` | `note`, `status` | 0 diags, 1 doc, `FalseStartsSkipped: 1` |

## 2. Design Decision Edge-Case Payloads ([ARCHITECTURE.md Section 5](../ARCHITECTURE.md#5-design-decisions--edge-case-behavior-matrix))

| File | Decision # | Size | Edge Case Exercised | Expected `paths` Keys | Expected `flat` Keys | Expected Diagnostics / Stats |
| :--- | :---: | ---: | :--- | :--- | :--- | :--- |
| [edge-01-partial-outer.bin](edge-01-partial-outer.bin) | #1 | 58 B | Unclosed outer `{"test": {"orderId":"A1B2-9F"}\xEF...` | *(none)* | *(none)* | `malformed_json` @ `48` (outer object failure discards inner `orderId`) |
| [edge-01b-truncated-eof.bin](edge-01b-truncated-eof.bin) | #1 | 23 B | Truncated object hitting EOF: `{"outer":{"inner":1}` | *(none)* | *(none)* | `truncated_json` @ `23` (`EOF` highlight in Hex viewer) |
| [edge-02-stray-bracket-rewind.bin](edge-02-stray-bracket-rewind.bin) | #2 | 47 B | Stray `[` byte before valid object: `\xDE\xAD\x00[{"orderId":"RW-01","status":"recovered"}\x00...` | `orderId`, `status` | `orderId`, `status` | 0 diags, 1 doc, `RewindsPerformed: 1` |
| [edge-03-rewind-budget-exhausted.bin](edge-03-rewind-budget-exhausted.bin) | #3 | 204,831 B | Stray `[` before a ~200 KiB object exceeding the `64 KiB` `MaxRewindBytes` cap | *(none)* | *(none)* | `rewind_budget_exhausted` @ `204830` |
| [edge-04-mixed-valid-malformed-valid.bin](edge-04-mixed-valid-malformed-valid.bin) | #4 | 73 B | Valid doc + corrupt middle doc + valid nested doc | `first`, `second`, `nested`, `nested.ok` | `first`, `second`, `nested`, `ok` | `malformed_json` @ `37`, 2 carved docs |
| [edge-05-false-starts-and-string-braces.bin](edge-05-false-starts-and-string-braces.bin) | #5 | 60 B | Multiple `{` false starts (`{{{{BB`, `{XX`) + `{`/`}` inside string value | `note`, `status` | `note`, `status` | 0 diags, 1 doc, `FalseStartsSkipped: 5` |
| [edge-06-nested-arrays-special-keys.bin](edge-06-nested-arrays-special-keys.bin) | #6 | 104 B | Special key characters (`"a.b"`, `"x[0]"`, `""`, `"quote\"key"`) + nested array of objects | `["a.b"]`, `a`, `a.b`, `["x[0]"]`, `[""]`, `items`, `items[].id`, `items[]["meta.v1"]`, `items[]["meta.v1"].tag`, `["quote\"key"]` | `a.b`, `a`, `b`, `x[0]`, `""`, `items`, `id`, `meta.v1`, `tag`, `quote"key` | 0 diags, 1 doc |
| [edge-07-root-arrays-and-empty-obj.bin](edge-07-root-arrays-and-empty-obj.bin) | #7 | 60 B | Primitive arrays (`[]`, `[1,2,3]`) ignored; `{}` and `[{"rootArrId":42,"kind":"array-of-objects"}]` carved | `[].rootArrId`, `[].kind` | `rootArrId`, `kind` | 0 diags, 2 docs (`{}` + array of objects), `FalseStartsSkipped: 2` |
| [edge-08-invalid-utf8.bin](edge-08-invalid-utf8.bin) | #8 | 46 B | Invalid UTF-8 `0xC2` immediately followed by `{"recovered":true,"next":{"v":2}}` | `recovered`, `next`, `next.v` | `recovered`, `next`, `v` | `invalid_utf8` @ `11`, 1 doc recovered via Peek-Before-Fail |
| [edge-09-noise-only-no-json.bin](edge-09-noise-only-no-json.bin) | #9 | 23 B | Binary noise, `{BB`, `{unquoted:1}`, and trailing `{` only | *(none)* | *(none)* | `no_json_found` @ `23`, `FalseStartsSkipped: 3` |
| [edge-10-deep-nesting.bin](edge-10-deep-nesting.bin) | #10 | 485 B | 80 nested `{"d":...}` objects exceeding `MaxDepth: 64` | 16 nested `d` paths (`d` .. `d.(x16)`) | `d` | `depth_limit_exceeded` @ `322`, 1 inner `<=64`-deep valid doc carved |

## 3. Live In-Progress Streaming Validation Payload

* **`samples/long-stream.bin`** (~170.2 MiB, `178,503,058 B`, **gitignored** so Git stays compact):
  * Upload via the dashboard (`Files` tab) to watch `status: "busy"`, the `Live SSE` transport badge, throttled `progress` events updating payload/byte percentages (~170 progress increments over ~3.4s of extraction), and a final diagnostic jump (`invalid_utf8` @ `89251539`) alongside all 11 carved keys:
    * `paths`: `stream`, `stream.seq`, `stream.region`, `metrics`, `metrics.cpu`, `metrics.latencyMs`, `items`, `items[].sku`, `items[].qty`, `items[].meta`, `items[].meta.zone`
    * `flat`: `stream`, `seq`, `region`, `metrics`, `cpu`, `latencyMs`, `items`, `sku`, `qty`, `meta`, `zone`
  * Note: ensure `-max-payload-bytes` is at least `180 MiB` (default `siftd` local setting is `256 MiB`).
