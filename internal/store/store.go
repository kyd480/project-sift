// Package store defines persistence models and storage interfaces for Project Sift batches.
package store

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/ripsim/project-sift/pkg/sift"
)

// ErrNotFound is returned when a requested batch does not exist in the store.
var ErrNotFound = errors.New("store: batch not found")

// BatchStatus represents the top-level lifecycle state of an extraction batch.
type BatchStatus string

const (
	BatchStatusBusy      BatchStatus = "busy"
	BatchStatusCompleted BatchStatus = "completed"
	BatchStatusFailed    BatchStatus = "failed"
)

// PayloadStatus represents the processing state of an individual payload within a batch.
type PayloadStatus string

const (
	PayloadStatusQueued     PayloadStatus = "queued"
	PayloadStatusProcessing PayloadStatus = "processing"
	PayloadStatusCompleted  PayloadStatus = "completed"
	PayloadStatusFailed     PayloadStatus = "failed"
)

// HexContext captures a small byte window around a diagnostic offset before spool cleanup.
type HexContext struct {
	StartOffset int64  `json:"startOffset"`
	FocusOffset int64  `json:"focusOffset"`
	Hex         string `json:"hex"`
	ASCII       string `json:"ascii"`
}

// PayloadDiagnostic pairs a sift.Diagnostic with an optional hex/ASCII context window.
type PayloadDiagnostic struct {
	sift.Diagnostic
	Context *HexContext `json:"context,omitempty"`
}

// BatchProgress tracks payload and byte completion counters for a batch.
type BatchProgress struct {
	TotalPayloads     int   `json:"totalPayloads"`
	ProcessedPayloads int   `json:"processedPayloads"`
	TotalBytes        int64 `json:"totalBytes"`
	BytesProcessed    int64 `json:"bytesProcessed"`
}

// PayloadExtract stores the extraction result and metadata for a single binary payload.
type PayloadExtract struct {
	PayloadIndex   int                 `json:"payloadIndex"`
	Filename       string              `json:"filename,omitempty"`
	Status         PayloadStatus       `json:"status"`
	SizeBytes      int64               `json:"sizeBytes"`
	BytesProcessed int64               `json:"bytesProcessed"`
	Keys           []string            `json:"keys"`
	FlatKeys       []string            `json:"-"`
	Documents      []sift.Document     `json:"documents"`
	Diagnostics    []PayloadDiagnostic `json:"diagnostics"`
	Stats          sift.Stats          `json:"stats"`
	ErrorMessage   string              `json:"errorMessage,omitempty"`
	SpoolPath      string              `json:"-"`
	CompletedAt    *time.Time          `json:"completedAt,omitempty"`
}

// Batch represents a persisted batch job and its per-payload extracts.
type Batch struct {
	BatchID                 string           `json:"batchId"`
	Status                  BatchStatus      `json:"status"`
	Progress                BatchProgress    `json:"progress"`
	DiagnosticsCount        int              `json:"diagnosticsCount"`
	PayloadsWithDiagnostics int              `json:"payloadsWithDiagnostics"`
	ErrorMessage            string           `json:"errorMessage,omitempty"`
	CreatedAt               time.Time        `json:"createdAt"`
	UpdatedAt               time.Time        `json:"updatedAt"`
	CompletedAt             *time.Time       `json:"completedAt,omitempty"`
	Extracts                []PayloadExtract `json:"extracts"`
}

// ListBatchesFilter configures pagination and optional status filtering for ListBatches.
type ListBatchesFilter struct {
	Limit  int
	Offset int
	Status BatchStatus
}

// Store defines the persistence contract for batch metadata and extraction results.
type Store interface {
	CreateBatch(ctx context.Context, batch *Batch) error
	DeleteBatch(ctx context.Context, batchID string) error
	GetBatch(ctx context.Context, batchID string) (*Batch, error)
	ListBatches(ctx context.Context, filter ListBatchesFilter) ([]Batch, int, error)
	UpdatePayloadProgress(ctx context.Context, batchID string, payloadIndex int, bytesProcessed int64) error
	CompletePayload(ctx context.Context, batchID string, extract PayloadExtract) error
	FinalizeBatch(ctx context.Context, batchID string, status BatchStatus, errMsg string) error
	ListBusyBatches(ctx context.Context) ([]Batch, error)
	Ping(ctx context.Context) error
	Close() error
}

// WithKeyFormat returns a copy of b whose Keys fields reflect the requested KeyFormat
// without mutating b. All returned slices are guaranteed to be non-nil.
func (b *Batch) WithKeyFormat(format sift.KeyFormat) *Batch {
	if b == nil {
		return nil
	}
	cp := *b
	if len(b.Extracts) == 0 {
		cp.Extracts = []PayloadExtract{}
		return &cp
	}

	cp.Extracts = make([]PayloadExtract, len(b.Extracts))
	for i, ex := range b.Extracts {
		exCopy := ex
		if format == sift.KeyFormatFlat {
			exCopy.Keys = nonNilStrings(ex.FlatKeys)
		} else {
			exCopy.Keys = nonNilStrings(ex.Keys)
		}
		exCopy.FlatKeys = nonNilStrings(ex.FlatKeys)

		if len(ex.Documents) == 0 {
			exCopy.Documents = []sift.Document{}
		} else {
			exCopy.Documents = make([]sift.Document, len(ex.Documents))
			for j, doc := range ex.Documents {
				docCopy := doc
				if format == sift.KeyFormatFlat {
					docCopy.Keys = nonNilStrings(doc.FlatKeys)
				} else {
					docCopy.Keys = nonNilStrings(doc.Keys)
				}
				docCopy.FlatKeys = nonNilStrings(doc.FlatKeys)
				exCopy.Documents[j] = docCopy
			}
		}

		if len(ex.Diagnostics) == 0 {
			exCopy.Diagnostics = []PayloadDiagnostic{}
		} else {
			exCopy.Diagnostics = slices.Clone(ex.Diagnostics)
		}
		cp.Extracts[i] = exCopy
	}
	return &cp
}

func nonNilStrings(s []string) []string {
	if len(s) == 0 {
		return []string{}
	}
	return slices.Clone(s)
}
