// Package sift implements a streaming, stdlib-only binary JSON carver and
// flat key extraction engine.
package sift

// DiagnosticCode categorizes non-fatal issues or guardrail events encountered during extraction.
type DiagnosticCode string

const (
	DiagNoJSONFound        DiagnosticCode = "no_json_found"
	DiagEmptyPayload       DiagnosticCode = "empty_payload"
	DiagTruncatedJSON      DiagnosticCode = "truncated_json"
	DiagMalformedJSON      DiagnosticCode = "malformed_json"
	DiagInvalidUTF8        DiagnosticCode = "invalid_utf8"
	DiagDepthLimitExceeded DiagnosticCode = "depth_limit_exceeded"
	DiagKeyTooLarge        DiagnosticCode = "key_too_large"
	DiagStringTooLarge     DiagnosticCode = "string_too_large"
	DiagKeyLimitExceeded   DiagnosticCode = "key_limit_exceeded"
)

// Diagnostic records a structured extraction failure or guardrail warning at a byte offset.
type Diagnostic struct {
	Code           DiagnosticCode `json:"code"`
	Offset         int64          `json:"offset"`
	CandidateStart int64          `json:"candidateStart"`
	Message        string         `json:"message"`
}

// Stats summarizes stream processing metrics for a single payload extraction run.
type Stats struct {
	BytesProcessed        int64 `json:"bytesProcessed"`
	FalseStartsSkipped    int   `json:"falseStartsSkipped"`
	DiagnosticsCount      int   `json:"diagnosticsCount"`
	SuppressedDiagnostics int   `json:"suppressedDiagnostics"`
}

// Result contains the deduplicated flat keys, diagnostics, and stats
// extracted from a binary payload.
type Result struct {
	Keys        []string     `json:"keys"`
	Diagnostics []Diagnostic `json:"diagnostics"`
	Stats       Stats        `json:"stats"`
}

// ValueKind identifies the JSON type of an observed value for extension hooks.
type ValueKind string

const (
	ValueString ValueKind = "string"
	ValueNumber ValueKind = "number"
	ValueBool   ValueKind = "bool"
	ValueNull   ValueKind = "null"
	ValueObject ValueKind = "object"
	ValueArray  ValueKind = "array"
)

// ValueObserver is invoked for each parsed JSON value with its enclosing flat key and kind.
type ValueObserver func(key string, kind ValueKind)

// ProgressFunc is invoked periodically during streaming extraction with bytes read so far.
type ProgressFunc func(bytesRead int64)

// Options configures extraction limits, buffer sizes, and optional callbacks.
type Options struct {
	MaxDepth         int
	MaxKeyBytes      int64
	MaxStringBytes   int64
	MaxNumberBytes   int64
	MaxDiagnostics   int
	MaxKeysPerDoc    int
	MaxTotalKeys     int
	ReadBufferSize   int
	ProgressInterval int64
	OnProgress       ProgressFunc
	OnValue          ValueObserver
}

// DefaultOptions returns production-safe defaults for streaming extraction.
func DefaultOptions() Options {
	return Options{
		MaxDepth:         64,
		MaxKeyBytes:      64 * 1024,
		MaxStringBytes:   64 * 1024 * 1024,
		MaxNumberBytes:   1024,
		MaxDiagnostics:   100,
		MaxKeysPerDoc:    100_000,
		MaxTotalKeys:     100_000,
		ReadBufferSize:   64 * 1024,
		ProgressInterval: 1024 * 1024,
	}
}

func normalizeOptions(opts Options) Options {
	def := DefaultOptions()
	if opts.MaxDepth <= 0 {
		opts.MaxDepth = def.MaxDepth
	}
	if opts.MaxKeyBytes <= 0 {
		opts.MaxKeyBytes = def.MaxKeyBytes
	}
	if opts.MaxStringBytes <= 0 {
		opts.MaxStringBytes = def.MaxStringBytes
	}
	if opts.MaxNumberBytes <= 0 {
		opts.MaxNumberBytes = def.MaxNumberBytes
	}
	if opts.MaxDiagnostics <= 0 {
		opts.MaxDiagnostics = def.MaxDiagnostics
	}
	if opts.MaxKeysPerDoc <= 0 {
		opts.MaxKeysPerDoc = def.MaxKeysPerDoc
	}
	if opts.MaxTotalKeys <= 0 {
		opts.MaxTotalKeys = def.MaxTotalKeys
	}
	if opts.ReadBufferSize <= 0 {
		opts.ReadBufferSize = def.ReadBufferSize
	}
	if opts.ProgressInterval <= 0 {
		opts.ProgressInterval = def.ProgressInterval
	}
	return opts
}
