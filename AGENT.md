# AGENT.md — Engineering Standards, Linting & Project Sift Invariants

This document defines the Go (`1.27.4`) and Frontend (`Node 26 LTS / React 19.3 / TypeScript 6.0 / Vite 8.4`) coding standards, linting rules, architectural invariants, and verification requirements for all agents and contributors working in this repository.

For a high-level walkthrough of how `pkg/sift` works (including single-pass buffered reading and edge-case design decisions), see [ARCHITECTURE.md](ARCHITECTURE.md) and [DECISIONS.md](DECISIONS.md).

## 1. Toolchain & Mandatory Verification

* **Target Go Version**: `1.27.4` (defined in `go.mod`).
* **Zero External Dependencies in `pkg/sift`**: The core extraction library (`pkg/sift`) MUST remain strictly Go standard library only. Keep third-party dependencies (e.g., SQLite drivers for `cmd/siftd`) out of `pkg/sift`.
* **Required Checks Before Finishing Any Go Change**:
  1. `gofmt -l cmd internal pkg` (must produce no output)
  2. `go vet ./cmd/... ./internal/... ./pkg/...` (must pass with 0 issues)
  3. `go fix -diff ./cmd/... ./internal/... ./pkg/...` (must produce no pending modernizations)
  4. `go test -race ./cmd/... ./internal/... ./pkg/...` (must pass with zero data races)
  5. When modifying parser, reader, or extraction code: also run `go test -run=^$ -bench=. -benchmem ./pkg/sift` and `go test -fuzz=FuzzExtract -fuzztime=5s ./pkg/sift`.

## 2. Effective Go & Modern Go 1.27 Standards

Follow [Effective Go](https://go.dev/doc/effective_go) and [Go Code Review Comments](https://go.dev/wiki/CodeReviewComments):

* **Naming & Package Design**:
  * Use concise, idiomatic identifiers and short, consistent receiver names (e.g., `w` for `*byteWindow`, `e` for `*Extractor`, `k` for `*keySet`). Never use `this` or `self`.
  * Avoid stuttering in exported names (`sift.Extractor`, not `sift.SiftExtractor`).
  * Keep interfaces small and defined on the consumer side; accept interfaces (`io.Reader`) and return concrete types (`*Result`).
  * Document every exported package, type, constant group, function, and method with GoDoc comments starting with the symbol's name.
* **Modern Go Idioms (1.27)**:
  * Use standard library helpers: `slices.Equal`, `slices.Clone`, `maps`, `clear`, `min`, `max`, `strings.Builder`, `strconv`.
  * Use integer range loops (`for range N`) and `for b.Loop()` in benchmarks.
  * Use `t.Context()` and `b.Context()` in tests and benchmarks instead of `context.Background()`.
  * Use `log/slog` for structured logging in service packages (`cmd/siftd`); never log raw binary payloads or secrets.
* **Error Handling & JSON Contracts**:
  * Never ignore returned errors (`_ = ...` is only acceptable for guaranteed no-op cleanup or after an explicit `PeekByte` validation where `ReadByte` cannot fail).
  * Wrap errors with context using `fmt.Errorf("...: %w", err)` and inspect errors using `errors.Is` / `errors.As`.
  * Never `panic` on malformed, truncated, or adversarial inputs — return structured diagnostics or explicit errors.
  * Initialize exported slices returned in JSON payloads (`Keys`, `Diagnostics`) as non-nil empty slices (`[]T{}`) so JSON marshals as `[]` rather than `null`.

## 3. Concurrency, Streaming & Resource Guardrails

* **Context Propagation**: `context.Context` is always the first parameter of I/O or long-running functions/methods. Never store a `context.Context` inside a struct.
* **Stateless Shared Components**: Keep `sift.Extractor` stateless and safe for concurrent use across goroutines; keep mutable scratch buffers local to each `Extract` call.
* **Bounded Memory & CPU**:
  * Never call `io.ReadAll` on partner payloads. Always stream incrementally with bounded buffers.
  * Avoid recursion on untrusted input depth; use explicit iterative stacks bounded by `Options.MaxDepth`.
  * Enforce all configured limits (`MaxDepth`, `MaxKeyBytes`, `MaxStringBytes`, `MaxNumberBytes`, `MaxKeysPerDoc`, `MaxTotalKeys`, `MaxDiagnostics`).
  * Avoid per-byte or per-false-start heap allocations on hot paths (preserve zero-alloc false-start rejection).
* **Bounded Concurrency (Phase 2+)**: Use bounded worker pools, explicit timeouts on HTTP servers/clients (`ReadHeaderTimeout`, `IdleTimeout`), and cancel/drain goroutines cleanly on shutdown.

## 4. Project Sift Core Invariants

Do not break these invariants in `pkg/sift`:

1. **Peek-Before-Fail Lexical Invariant**: Whenever a candidate fails on an unexpected byte (including invalid UTF-8 continuation bytes, invalid escapes, invalid number syntax, or unexpected delimiters), the offending byte MUST be inspected with `PeekByte()` and left unconsumed so adjacent `{` JSON objects are never swallowed.
2. **Best-Effort Valid-Object Extraction**: Stage flat keys per candidate and commit them to `Result` only when the root `{...}` object closes cleanly as valid RFC 8259 JSON. Record truncated or malformed plausible JSON candidates in `Diagnostics` without polluting `Keys`.
3. **JSON Oracle Invariant**: For every carved object committed during fuzzing (`FuzzExtract` via `extract` commit hook), `data[startOffset:endOffset]` MUST satisfy `encoding/json.Valid`.
4. **Deduplicated Flat Keys**: Extract key strings verbatim in encounter order across nested objects and arrays of objects without mutating key text, deduplicating via `keySet`.

## 5. Testing Standards

* Write table-driven unit tests using `t.Run`, `t.Helper()`, `t.Context()`, and `slices.Equal`.
* Test streaming boundary behavior using `iotest.OneByteReader`.
* Maintain coverage across **well-formed**, **malformed/truncated**, and **adversarial** inputs (brace/bracket storms, deep nesting, key explosion, diagnostic floods, 100 MiB+ streaming), alongside allocation benchmarks (`-benchmem`) and fuzz tests (`FuzzExtract`).

---

## 6. Frontend Toolchain & Mandatory Verification (`web/`)

* **Target Stack**:
  * **Runtime**: Node.js `26 LTS` ("Lithium")
  * **UI & Language**: React `19.3.x` (`react`, `react-dom`) + TypeScript `6.0.x`
  * **Build & Styling**: Vite `8.4.x` (`@vitejs/plugin-react`) + Tailwind CSS `4.x` (`@tailwindcss/vite`)
  * **Testing**: Vitest `5.1.x` + `@testing-library/react` `16.3.x` + `@testing-library/user-event` + `@testing-library/jest-dom`
  * **Linting & Formatting**: ESLint `9.39.x` (flat config `eslint.config.js`, pinned at `9.39` for `eslint-plugin-jsx-a11y` peer compatibility) + `typescript-eslint` `8.74.x` + `eslint-plugin-react-hooks` `7.1.x` + `eslint-plugin-react-refresh` + `eslint-plugin-jsx-a11y` + Prettier `3.10.x` + `eslint-config-prettier`
* **Required Checks Before Finishing Any Frontend Change**:
  1. `npm run format:check` (`prettier --check .`)
  2. `npm run lint` (`eslint . --max-warnings=0`)
  3. `npm run typecheck` (`tsc --noEmit`)
  4. `npm test` (`vitest run`)
  5. `npm run build` (`vite build`)

## 7. TypeScript 6 Strict Standards

* **Mandatory `tsconfig.json` Compiler Options**:
  * `"strict": true`
  * `"noUncheckedIndexedAccess": true`
  * `"exactOptionalPropertyTypes": true`
  * `"noImplicitOverride": true`
  * `"verbatimModuleSyntax": true`
  * `"noUnusedLocals": true`
  * `"noUnusedParameters": true`
* **Type Safety Rules**:
  * Never use `any`; use `unknown` and narrow with explicit runtime type guards or validators.
  * Never use `@ts-ignore`. `@ts-expect-error` is permitted only with a brief explanatory comment in tests or unavoidable boundary code.
  * Always use `import type { ... }` for type-only imports (enforced by `verbatimModuleSyntax`).
  * Keep frontend API DTOs aligned with the backend OpenAPI 3.1 contract and validate/guard untrusted server or URL inputs at the boundary.

## 8. React 19 & Compiler-Safe Rules

* **Pure Components & React Compiler Compatibility**:
  * Write pure functional components only; never mutate props, state, or objects read during render, and never trigger side effects (fetches, timers, DOM mutations) inside render.
  * Strictly adhere to the Rules of React enforced by `eslint-plugin-react-hooks` `7.1+` (including bundled React Compiler diagnostics).
  * **Never** suppress `react-hooks/exhaustive-deps` or `react-hooks/rules-of-hooks` with `eslint-disable` comments — refactor reactive dependencies or extract helper hooks instead.
  * Prefer clean, single-purpose components and avoid redundant manual `useMemo`, `useCallback`, and `React.memo` wrappers where React 19 / React Compiler handles memoization automatically.
  * Use React 19 idioms: pass `ref` as a regular prop (no `forwardRef` boilerplate) and use React 19 Actions (`useActionState`, form `action`) where appropriate.
* **Streaming Updates, Lifecycles & Accessibility**:
  * Always clean up `EventSource` (SSE), polling intervals, and `AbortController` instances on unmount or when `batchId` changes, and support graceful SSE-to-polling fallback without duplicate state updates.
  * Surface explicit loading, empty, and error states (with an error boundary around major views).
  * Follow `jsx-a11y` rules strictly: semantic HTML (`<button>`, `<table>`, `<label>`), keyboard-accessible drag-and-drop and tree/list controls, and `aria-live="polite"` status announcements while a batch is `busy`.

## 9. ESLint Flat Config & Prettier Standards

* Configure ESLint `9.39` using a flat `eslint.config.js` with:
  * `@eslint/js` `configs.recommended`
  * `typescript-eslint` `configs.strictTypeChecked` and `configs.stylisticTypeChecked` (with `projectService: true`)
  * `eslint-plugin-react-hooks` `configs.flat.recommended` (enforces both hook rules and React Compiler checks)
  * `eslint-plugin-react-refresh` (`vite` preset)
  * `eslint-plugin-jsx-a11y` `flatConfigs.recommended`
  * `eslint-config-prettier` placed **last** so Prettier owns all formatting decisions without rule conflicts
* Enforce a **zero-warnings policy** (`--max-warnings=0`) in `npm run lint` and format all `.ts`, `.tsx`, `.css`, `.json`, and `.md` files in `web/` with Prettier `3.10`.

## 10. Frontend Testing Standards

* Use Vitest `5.1` + `@testing-library/react` `16.3` + `@testing-library/user-event` + `@testing-library/jest-dom`.
* Query elements by accessible roles, labels, and visible text (`getByRole`, `getByLabelText`, `findByText`) rather than CSS classes or internal DOM structure.
* Maintain test coverage for:
  * Multi-file staged uploads (drag-and-drop / file picker) and Raw Hex input parsing + staging
  * Live `busy` progress updates via SSE and HTTP polling fallback
  * Toggling between canonical dot-bracket paths (`paths`) and flat leaf keys (`flat`)
  * Search/filtering, diagnostic byte-offset display, export actions, and network/API error recovery
