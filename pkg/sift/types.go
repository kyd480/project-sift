// Package sift implements a streaming, stdlib-only binary JSON carver and
// key extraction engine.
package sift

// KeyFormat controls how extracted keys are formatted when returned to consumers.
type KeyFormat string

const (
	// KeyFormatPaths formats keys as canonical dot-bracket paths including parents
	// (e.g., "warehouse", "warehouse.zone", "items[].sku").
	KeyFormatPaths KeyFormat = "paths"
	// KeyFormatFlat formats keys as deduplicated leaf/field names without nesting paths.
	KeyFormatFlat KeyFormat = "flat"
)

// DiagnosticCode categorizes non-fatal issues or guardrail events encountered during extraction.
type DiagnosticCode string

const (
	DiagNoJSONFound           DiagnosticCode = "no_json_found"
	DiagEmptyPayload          DiagnosticCode = "empty_payload"
	DiagTruncatedJSON         DiagnosticCode = "truncated_json"
	DiagMalformedJSON         DiagnosticCode = "malformed_json"
	DiagInvalidUTF8           DiagnosticCode = "invalid_utf8"
	DiagDepthLimitExceeded    DiagnosticCode = "depth_limit_exceeded"
	DiagKeyTooLarge           DiagnosticCode = "key_too_large"
	DiagStringTooLarge        DiagnosticCode = "string_too_large"
	DiagKeyLimitExceeded      DiagnosticCode = "key_limit_exceeded"
	DiagRewindBudgetExhausted DiagnosticCode = "rewind_budget_exhausted"
)

// Diagnostic records a structured extraction failure or guardrail warning at a byte offset.
type Diagnostic struct {
	Code           DiagnosticCode `json:"code"`
	Offset         int64          `json:"offset"`
	CandidateStart int64          `json:"candidateStart"`
	Message        string         `json:"message"`
}

// Document represents a single valid JSON document carved from a binary payload.
type Document struct {
	Index       int      `json:"index"`
	StartOffset int64    `json:"startOffset"`
	EndOffset   int64    `json:"endOffset"`
	Keys        []string `json:"keys"`
	FlatKeys    []string `json:"flatKeys"`
}

// Stats summarizes stream processing metrics for a single payload extraction run.
type Stats struct {
	BytesProcessed        int64 `json:"bytesProcessed"`
	DocumentsFound        int   `json:"documentsFound"`
	FalseStartsSkipped    int   `json:"falseStartsSkipped"`
	DiagnosticsCount      int   `json:"diagnosticsCount"`
	SuppressedDiagnostics int   `json:"suppressedDiagnostics"`
	SuppressedDocuments   int   `json:"suppressedDocuments"`
	RewindsPerformed      int64 `json:"rewindsPerformed"`
}

// Result contains the deduplicated keys, carved documents, diagnostics, and stats
// extracted from a binary payload.
type Result struct {
	Keys        []string     `json:"keys"`
	FlatKeys    []string     `json:"flatKeys"`
	Documents   []Document   `json:"documents"`
	Diagnostics []Diagnostic `json:"diagnostics"`
	Stats       Stats        `json:"stats"`
}

// KeysWithFormat returns either flat keys or canonical path keys based on format.
// Returned slices are guaranteed to be non-nil.
func (r *Result) KeysWithFormat(format KeyFormat) []string {
	if r == nil {
		return []string{}
	}
	if format == KeyFormatFlat {
		if r.FlatKeys == nil {
			return []string{}
		}
		return r.FlatKeys
	}
	if r.Keys == nil {
		return []string{}
	}
	return r.Keys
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

// ValueObserver is invoked for each parsed JSON value with its canonical key path and kind.
type ValueObserver func(path string, kind ValueKind)

// ProgressFunc is invoked periodically during streaming extraction.
type ProgressFunc func(bytesRead int64, docsFound int)

// Options configures extraction limits, buffer sizes, and optional callbacks.
type Options struct {
	MaxDepth         int
	MaxKeyBytes      int64
	MaxStringBytes   int64
	MaxNumberBytes   int64
	MaxDiagnostics   int
	MaxDocuments     int
	MaxKeysPerDoc    int
	ReadBufferSize   int
	MaxRewindBytes   int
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
		MaxDocuments:     100,
		MaxKeysPerDoc:    100_000,
		ReadBufferSize:   64 * 1024,
		MaxRewindBytes:   64 * 1024,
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
	if opts.MaxDocuments <= 0 {
		opts.MaxDocuments = def.MaxDocuments
	}
	if opts.MaxKeysPerDoc <= 0 {
		opts.MaxKeysPerDoc = def.MaxKeysPerDoc
	}
	if opts.ReadBufferSize <= 0 {
		opts.ReadBufferSize = def.ReadBufferSize
	}
	if opts.MaxRewindBytes <= 0 {
		opts.MaxRewindBytes = def.MaxRewindBytes
	}
	if opts.ProgressInterval <= 0 {
		opts.ProgressInterval = def.ProgressInterval
	}
	return opts
}
