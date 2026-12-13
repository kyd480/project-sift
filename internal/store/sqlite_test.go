package store

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/kyd480/project-sift/pkg/sift"
)

func TestSQLiteStoreLifecycleAndPersistence(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "sift.db")

	st, err := OpenSQLite(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	if err := st.Ping(ctx); err != nil {
		t.Fatalf("Ping: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Millisecond)
	batch := &Batch{
		BatchID: "b_test01",
		Status:  BatchStatusBusy,
		Progress: BatchProgress{
			TotalPayloads: 2,
			TotalBytes:    150,
		},
		CreatedAt: now,
		UpdatedAt: now,
		Extracts: []PayloadExtract{
			{
				PayloadIndex: 0,
				Filename:     "a.bin",
				Status:       PayloadStatusQueued,
				SizeBytes:    50,
				SpoolPath:    "/tmp/spool/0.bin",
			},
			{
				PayloadIndex: 1,
				Filename:     "b.bin",
				Status:       PayloadStatusQueued,
				SizeBytes:    100,
				SpoolPath:    "/tmp/spool/1.bin",
			},
		},
	}

	if err := st.CreateBatch(ctx, batch); err != nil {
		t.Fatalf("CreateBatch: %v", err)
	}

	busy, err := st.ListBusyBatches(ctx)
	if err != nil {
		t.Fatalf("ListBusyBatches: %v", err)
	}
	if len(busy) != 1 || busy[0].BatchID != "b_test01" || len(busy[0].Extracts) != 2 {
		t.Fatalf("unexpected busy batches: %+v", busy)
	}

	if err := st.UpdatePayloadProgress(ctx, "b_test01", 0, 25); err != nil {
		t.Fatalf("UpdatePayloadProgress: %v", err)
	}
	got, err := st.GetBatch(ctx, "b_test01")
	if err != nil {
		t.Fatalf("GetBatch after progress: %v", err)
	}
	if got.Progress.BytesProcessed != 25 || got.Extracts[0].Status != PayloadStatusProcessing {
		t.Fatalf("unexpected progress: %+v", got.Progress)
	}

	if err := st.CompletePayload(ctx, "b_test01", PayloadExtract{
		PayloadIndex:   0,
		Status:         PayloadStatusCompleted,
		BytesProcessed: 50,
		Keys:           []string{"warehouse", "zone"},
		Diagnostics:    []PayloadDiagnostic{},
		Stats:          sift.Stats{BytesProcessed: 50},
	}); err != nil {
		t.Fatalf("CompletePayload 0: %v", err)
	}

	if err := st.CompletePayload(ctx, "b_test01", PayloadExtract{
		PayloadIndex:   1,
		Status:         PayloadStatusCompleted,
		BytesProcessed: 100,
		Keys:           []string{},
		Diagnostics: []PayloadDiagnostic{
			{
				Code:           sift.DiagMalformedJSON,
				Offset:         48,
				CandidateStart: 18,
				Message:        "expected ',' or '}'",
				Context: &HexContext{
					StartOffset: 16,
					FocusOffset: 48,
					Hex:         "DE AD BE EF",
					ASCII:       "....",
				},
			},
		},
		Stats: sift.Stats{BytesProcessed: 100, DiagnosticsCount: 1},
	}); err != nil {
		t.Fatalf("CompletePayload 1: %v", err)
	}

	if err := st.FinalizeBatch(ctx, "b_test01", BatchStatusCompleted, ""); err != nil {
		t.Fatalf("FinalizeBatch: %v", err)
	}

	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Re-open database and verify persistence and key format projection.
	st2, err := OpenSQLite(ctx, dbPath)
	if err != nil {
		t.Fatalf("re-open SQLite: %v", err)
	}
	defer st2.Close()

	reloaded, err := st2.GetBatch(ctx, "b_test01")
	if err != nil {
		t.Fatalf("GetBatch after reopen: %v", err)
	}
	if reloaded.Status != BatchStatusCompleted {
		t.Errorf("Status = %q, want completed", reloaded.Status)
	}
	if reloaded.Progress.ProcessedPayloads != 2 || reloaded.Progress.BytesProcessed != 150 {
		t.Errorf("Progress = %+v", reloaded.Progress)
	}
	if reloaded.DiagnosticsCount != 1 || reloaded.PayloadsWithDiagnostics != 1 {
		t.Errorf("DiagnosticsCount=%d, PayloadsWithDiagnostics=%d", reloaded.DiagnosticsCount, reloaded.PayloadsWithDiagnostics)
	}
	if reloaded.Extracts[1].Diagnostics[0].Context == nil || reloaded.Extracts[1].Diagnostics[0].Context.Hex != "DE AD BE EF" {
		t.Errorf("expected persisted HexContext, got %+v", reloaded.Extracts[1].Diagnostics[0].Context)
	}

	if !slices.Equal(reloaded.Extracts[0].Keys, []string{"warehouse", "zone"}) {
		t.Errorf("reloaded keys = %v, want [warehouse zone]", reloaded.Extracts[0].Keys)
	}
	if reloaded.Extracts[0].Diagnostics == nil {
		t.Errorf("expected non-nil Diagnostics slice")
	}

	// Second batch for pagination & filtering.
	if err := st2.CreateBatch(ctx, &Batch{
		BatchID:   "b_test02",
		Status:    BatchStatusFailed,
		CreatedAt: now.Add(time.Second),
		UpdatedAt: now.Add(time.Second),
		Extracts:  []PayloadExtract{},
	}); err != nil {
		t.Fatalf("CreateBatch 2: %v", err)
	}

	all, total, err := st2.ListBatches(ctx, ListBatchesFilter{Limit: 10, Offset: 0})
	if err != nil {
		t.Fatalf("ListBatches: %v", err)
	}
	if total != 2 || len(all) != 2 || all[0].BatchID != "b_test02" || all[1].BatchID != "b_test01" {
		t.Fatalf("ListBatches page 0: total=%d len=%d items=%+v", total, len(all), all)
	}
	if all[0].Progress != (BatchProgress{}) || all[0].DiagnosticsCount != 0 || all[0].PayloadsWithDiagnostics != 0 {
		t.Fatalf("expected zero aggregates for empty batch b_test02, got progress=%+v diags=%d payloadDiags=%d", all[0].Progress, all[0].DiagnosticsCount, all[0].PayloadsWithDiagnostics)
	}
	if all[1].Progress != (BatchProgress{TotalPayloads: 2, ProcessedPayloads: 2, TotalBytes: 150, BytesProcessed: 150}) {
		t.Fatalf("unexpected aggregated progress on ListBatches for b_test01: %+v", all[1].Progress)
	}
	if all[1].DiagnosticsCount != 1 || all[1].PayloadsWithDiagnostics != 1 {
		t.Fatalf("unexpected aggregated diagnostics on ListBatches for b_test01: diags=%d payloadDiags=%d", all[1].DiagnosticsCount, all[1].PayloadsWithDiagnostics)
	}

	paged, totalPaged, err := st2.ListBatches(ctx, ListBatchesFilter{Limit: 1, Offset: 0})
	if err != nil || totalPaged != 2 || len(paged) != 1 || paged[0].BatchID != "b_test02" {
		t.Fatalf("ListBatches limit=1: total=%d len=%d err=%v", totalPaged, len(paged), err)
	}

	failedOnly, totalFailed, err := st2.ListBatches(ctx, ListBatchesFilter{Status: BatchStatusFailed})
	if err != nil {
		t.Fatalf("ListBatches failed filter: %v", err)
	}
	if totalFailed != 1 || len(failedOnly) != 1 || failedOnly[0].BatchID != "b_test02" {
		t.Fatalf("ListBatches failed filter mismatch: %+v", failedOnly)
	}

	if err := st2.DeleteBatch(ctx, "b_test02"); err != nil {
		t.Fatalf("DeleteBatch: %v", err)
	}
	if _, err := st2.GetBatch(ctx, "b_test02"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}
