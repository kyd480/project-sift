package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ripsim/project-sift/pkg/sift"
	_ "modernc.org/sqlite" // Register pure-Go SQLite database/sql driver.
)

const schemaSQL = `
CREATE TABLE IF NOT EXISTS batches (
	batch_id TEXT PRIMARY KEY,
	status TEXT NOT NULL,
	total_payloads INTEGER NOT NULL,
	processed_payloads INTEGER NOT NULL DEFAULT 0,
	total_bytes INTEGER NOT NULL DEFAULT 0,
	bytes_processed INTEGER NOT NULL DEFAULT 0,
	diagnostics_count INTEGER NOT NULL DEFAULT 0,
	payloads_with_diagnostics INTEGER NOT NULL DEFAULT 0,
	error_message TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	completed_at TEXT
);

CREATE INDEX IF NOT EXISTS idx_batches_created_at ON batches(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_batches_status ON batches(status);

CREATE TABLE IF NOT EXISTS payloads (
	batch_id TEXT NOT NULL,
	payload_index INTEGER NOT NULL,
	filename TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL,
	size_bytes INTEGER NOT NULL DEFAULT 0,
	bytes_processed INTEGER NOT NULL DEFAULT 0,
	keys_json TEXT NOT NULL DEFAULT '[]',
	flat_keys_json TEXT NOT NULL DEFAULT '[]',
	documents_json TEXT NOT NULL DEFAULT '[]',
	diagnostics_json TEXT NOT NULL DEFAULT '[]',
	diagnostics_count INTEGER NOT NULL DEFAULT 0,
	stats_json TEXT NOT NULL DEFAULT '{}',
	error_message TEXT NOT NULL DEFAULT '',
	spool_path TEXT NOT NULL DEFAULT '',
	completed_at TEXT,
	PRIMARY KEY (batch_id, payload_index),
	FOREIGN KEY (batch_id) REFERENCES batches(batch_id) ON DELETE CASCADE
);
`

// SQLiteStore implements Store backed by pure-Go SQLite in WAL mode.
type SQLiteStore struct {
	db *sql.DB
}

// OpenSQLite opens (or creates) a SQLite database at dbPath, configures WAL mode,
// and applies the schema.
func OpenSQLite(ctx context.Context, dbPath string) (*SQLiteStore, error) {
	if dbPath == "" {
		return nil, fmt.Errorf("store: dbPath must not be empty")
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("store: open sqlite: %w", err)
	}
	// Single connection eliminates SQLITE_BUSY write-lock contention under concurrent workers.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA foreign_keys=ON;",
		"PRAGMA synchronous=NORMAL;",
	}
	for _, p := range pragmas {
		if _, err := db.ExecContext(ctx, p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("store: apply %q: %w", p, err)
		}
	}

	if _, err := db.ExecContext(ctx, schemaSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: init schema: %w", err)
	}

	return &SQLiteStore{db: db}, nil
}

// Ping verifies database connectivity.
func (s *SQLiteStore) Ping(ctx context.Context) error {
	return s.db.PingContext(ctx)
}

// Close closes the underlying SQLite connection pool.
func (s *SQLiteStore) Close() error {
	return s.db.Close()
}

// CreateBatch persists a new batch and its initial queued payload rows atomically.
func (s *SQLiteStore) CreateBatch(ctx context.Context, batch *Batch) error {
	if batch == nil {
		return fmt.Errorf("store: batch must not be nil")
	}
	now := time.Now().UTC()
	if batch.CreatedAt.IsZero() {
		batch.CreatedAt = now
	}
	if batch.UpdatedAt.IsZero() {
		batch.UpdatedAt = batch.CreatedAt
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin create batch tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var completedAt sql.NullString
	if batch.CompletedAt != nil {
		completedAt = sql.NullString{String: batch.CompletedAt.UTC().Format(time.RFC3339Nano), Valid: true}
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO batches (
			batch_id, status, total_payloads, processed_payloads, total_bytes, bytes_processed,
			diagnostics_count, payloads_with_diagnostics, error_message, created_at, updated_at, completed_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		batch.BatchID,
		string(batch.Status),
		batch.Progress.TotalPayloads,
		batch.Progress.ProcessedPayloads,
		batch.Progress.TotalBytes,
		batch.Progress.BytesProcessed,
		batch.DiagnosticsCount,
		batch.PayloadsWithDiagnostics,
		batch.ErrorMessage,
		batch.CreatedAt.UTC().Format(time.RFC3339Nano),
		batch.UpdatedAt.UTC().Format(time.RFC3339Nano),
		completedAt,
	)
	if err != nil {
		return fmt.Errorf("store: insert batch: %w", err)
	}

	for _, ex := range batch.Extracts {
		keysJSON, flatJSON, docsJSON, diagsJSON, statsJSON, err := marshalExtractFields(ex)
		if err != nil {
			return err
		}
		var exCompletedAt sql.NullString
		if ex.CompletedAt != nil {
			exCompletedAt = sql.NullString{String: ex.CompletedAt.UTC().Format(time.RFC3339Nano), Valid: true}
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO payloads (
				batch_id, payload_index, filename, status, size_bytes, bytes_processed,
				keys_json, flat_keys_json, documents_json, diagnostics_json, diagnostics_count,
				stats_json, error_message, spool_path, completed_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			batch.BatchID,
			ex.PayloadIndex,
			ex.Filename,
			string(ex.Status),
			ex.SizeBytes,
			ex.BytesProcessed,
			keysJSON,
			flatJSON,
			docsJSON,
			diagsJSON,
			len(ex.Diagnostics),
			statsJSON,
			ex.ErrorMessage,
			ex.SpoolPath,
			exCompletedAt,
		)
		if err != nil {
			return fmt.Errorf("store: insert payload %d: %w", ex.PayloadIndex, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit create batch: %w", err)
	}
	return nil
}

// DeleteBatch removes a batch and its child payloads (via ON DELETE CASCADE).
func (s *SQLiteStore) DeleteBatch(ctx context.Context, batchID string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM batches WHERE batch_id = ?`, batchID)
	if err != nil {
		return fmt.Errorf("store: delete batch: %w", err)
	}
	affected, err := res.RowsAffected()
	if err == nil && affected == 0 {
		return ErrNotFound
	}
	return nil
}

// GetBatch loads a batch and all of its ordered payload extracts.
func (s *SQLiteStore) GetBatch(ctx context.Context, batchID string) (*Batch, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT batch_id, status, total_payloads, processed_payloads, total_bytes, bytes_processed,
			diagnostics_count, payloads_with_diagnostics, error_message, created_at, updated_at, completed_at
		FROM batches WHERE batch_id = ?`, batchID)

	b, err := scanBatchRow(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("store: get batch: %w", err)
	}

	extracts, err := s.loadPayloads(ctx, batchID)
	if err != nil {
		return nil, err
	}
	b.Extracts = extracts
	return b, nil
}

// ListBatches returns paginated batch summaries ordered newest-first alongside the total match count.
func (s *SQLiteStore) ListBatches(ctx context.Context, filter ListBatchesFilter) ([]Batch, int, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset := max(0, filter.Offset)

	var total int
	var countErr error
	if filter.Status != "" {
		countErr = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM batches WHERE status = ?`, string(filter.Status)).Scan(&total)
	} else {
		countErr = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM batches`).Scan(&total)
	}
	if countErr != nil {
		return nil, 0, fmt.Errorf("store: count batches: %w", countErr)
	}

	var rows *sql.Rows
	var err error
	if filter.Status != "" {
		rows, err = s.db.QueryContext(ctx, `
			SELECT batch_id, status, total_payloads, processed_payloads, total_bytes, bytes_processed,
				diagnostics_count, payloads_with_diagnostics, error_message, created_at, updated_at, completed_at
			FROM batches WHERE status = ?
			ORDER BY created_at DESC LIMIT ? OFFSET ?`,
			string(filter.Status), limit, offset)
	} else {
		rows, err = s.db.QueryContext(ctx, `
			SELECT batch_id, status, total_payloads, processed_payloads, total_bytes, bytes_processed,
				diagnostics_count, payloads_with_diagnostics, error_message, created_at, updated_at, completed_at
			FROM batches
			ORDER BY created_at DESC LIMIT ? OFFSET ?`,
			limit, offset)
	}
	if err != nil {
		return nil, 0, fmt.Errorf("store: list batches: %w", err)
	}
	defer rows.Close()

	batches := make([]Batch, 0)
	for rows.Next() {
		b, err := scanBatchRow(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("store: scan batch row: %w", err)
		}
		b.Extracts = []PayloadExtract{}
		batches = append(batches, *b)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("store: iterate batches: %w", err)
	}
	return batches, total, nil
}

// UpdatePayloadProgress updates the byte progress of an in-flight payload and recomputes batch bytesProcessed.
func (s *SQLiteStore) UpdatePayloadProgress(ctx context.Context, batchID string, payloadIndex int, bytesProcessed int64) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin progress tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	res, err := tx.ExecContext(ctx, `
		UPDATE payloads
		SET status = ?, bytes_processed = ?
		WHERE batch_id = ? AND payload_index = ? AND status IN (?, ?)`,
		string(PayloadStatusProcessing),
		bytesProcessed,
		batchID,
		payloadIndex,
		string(PayloadStatusQueued),
		string(PayloadStatusProcessing),
	)
	if err != nil {
		return fmt.Errorf("store: update payload progress: %w", err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM batches WHERE batch_id = ?`, batchID).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE batches
		SET bytes_processed = (SELECT COALESCE(SUM(bytes_processed), 0) FROM payloads WHERE batch_id = ?),
			updated_at = ?
		WHERE batch_id = ?`,
		batchID, now, batchID,
	); err != nil {
		return fmt.Errorf("store: recompute batch progress: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit progress tx: %w", err)
	}
	return nil
}

// CompletePayload persists the final extraction output for one payload and updates parent batch aggregates.
func (s *SQLiteStore) CompletePayload(ctx context.Context, batchID string, extract PayloadExtract) error {
	nowTime := time.Now().UTC()
	if extract.CompletedAt == nil {
		extract.CompletedAt = &nowTime
	}
	nowStr := nowTime.Format(time.RFC3339Nano)

	keysJSON, flatJSON, docsJSON, diagsJSON, statsJSON, err := marshalExtractFields(extract)
	if err != nil {
		return err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin complete payload tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	res, err := tx.ExecContext(ctx, `
		UPDATE payloads
		SET status = ?, bytes_processed = ?, keys_json = ?, flat_keys_json = ?,
			documents_json = ?, diagnostics_json = ?, diagnostics_count = ?,
			stats_json = ?, error_message = ?, completed_at = ?
		WHERE batch_id = ? AND payload_index = ?`,
		string(extract.Status),
		extract.BytesProcessed,
		keysJSON,
		flatJSON,
		docsJSON,
		diagsJSON,
		len(extract.Diagnostics),
		statsJSON,
		extract.ErrorMessage,
		extract.CompletedAt.UTC().Format(time.RFC3339Nano),
		batchID,
		extract.PayloadIndex,
	)
	if err != nil {
		return fmt.Errorf("store: update completed payload: %w", err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrNotFound
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE batches
		SET bytes_processed = (SELECT COALESCE(SUM(bytes_processed), 0) FROM payloads WHERE batch_id = ?),
			processed_payloads = (SELECT COUNT(*) FROM payloads WHERE batch_id = ? AND status IN (?, ?)),
			diagnostics_count = (SELECT COALESCE(SUM(diagnostics_count), 0) FROM payloads WHERE batch_id = ?),
			payloads_with_diagnostics = (SELECT COUNT(*) FROM payloads WHERE batch_id = ? AND diagnostics_count > 0),
			updated_at = ?
		WHERE batch_id = ?`,
		batchID,
		batchID, string(PayloadStatusCompleted), string(PayloadStatusFailed),
		batchID,
		batchID,
		nowStr,
		batchID,
	); err != nil {
		return fmt.Errorf("store: update batch aggregates: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit complete payload tx: %w", err)
	}
	return nil
}

// FinalizeBatch marks a batch as completed or failed and sets CompletedAt.
func (s *SQLiteStore) FinalizeBatch(ctx context.Context, batchID string, status BatchStatus, errMsg string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx, `
		UPDATE batches
		SET status = ?, error_message = ?, updated_at = ?, completed_at = ?
		WHERE batch_id = ?`,
		string(status), errMsg, now, now, batchID,
	)
	if err != nil {
		return fmt.Errorf("store: finalize batch: %w", err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListBusyBatches returns all batches currently in busy status, including their payloads,
// ordered oldest-first for restart recovery.
func (s *SQLiteStore) ListBusyBatches(ctx context.Context) ([]Batch, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT batch_id, status, total_payloads, processed_payloads, total_bytes, bytes_processed,
			diagnostics_count, payloads_with_diagnostics, error_message, created_at, updated_at, completed_at
		FROM batches WHERE status = ? ORDER BY created_at ASC`, string(BatchStatusBusy))
	if err != nil {
		return nil, fmt.Errorf("store: list busy batches: %w", err)
	}
	defer rows.Close()

	var batches []Batch
	for rows.Next() {
		b, err := scanBatchRow(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan busy batch: %w", err)
		}
		batches = append(batches, *b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate busy batches: %w", err)
	}

	for i := range batches {
		extracts, err := s.loadPayloads(ctx, batches[i].BatchID)
		if err != nil {
			return nil, err
		}
		batches[i].Extracts = extracts
	}
	if batches == nil {
		return []Batch{}, nil
	}
	return batches, nil
}

func (s *SQLiteStore) loadPayloads(ctx context.Context, batchID string) ([]PayloadExtract, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT payload_index, filename, status, size_bytes, bytes_processed,
			keys_json, flat_keys_json, documents_json, diagnostics_json, stats_json,
			error_message, spool_path, completed_at
		FROM payloads WHERE batch_id = ? ORDER BY payload_index ASC`, batchID)
	if err != nil {
		return nil, fmt.Errorf("store: load payloads: %w", err)
	}
	defer rows.Close()

	extracts := make([]PayloadExtract, 0)
	for rows.Next() {
		var ex PayloadExtract
		var statusStr string
		var keysJSON, flatJSON, docsJSON, diagsJSON, statsJSON string
		var completedAt sql.NullString

		if err := rows.Scan(
			&ex.PayloadIndex,
			&ex.Filename,
			&statusStr,
			&ex.SizeBytes,
			&ex.BytesProcessed,
			&keysJSON,
			&flatJSON,
			&docsJSON,
			&diagsJSON,
			&statsJSON,
			&ex.ErrorMessage,
			&ex.SpoolPath,
			&completedAt,
		); err != nil {
			return nil, fmt.Errorf("store: scan payload row: %w", err)
		}
		ex.Status = PayloadStatus(statusStr)

		if err := unmarshalExtractFields(&ex, keysJSON, flatJSON, docsJSON, diagsJSON, statsJSON); err != nil {
			return nil, err
		}
		if completedAt.Valid && completedAt.String != "" {
			t, err := time.Parse(time.RFC3339Nano, completedAt.String)
			if err != nil {
				return nil, fmt.Errorf("store: parse payload completed_at: %w", err)
			}
			ex.CompletedAt = &t
		}
		extracts = append(extracts, ex)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate payloads: %w", err)
	}
	return extracts, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanBatchRow(row rowScanner) (*Batch, error) {
	var b Batch
	var statusStr, createdStr, updatedStr string
	var completedAt sql.NullString

	err := row.Scan(
		&b.BatchID,
		&statusStr,
		&b.Progress.TotalPayloads,
		&b.Progress.ProcessedPayloads,
		&b.Progress.TotalBytes,
		&b.Progress.BytesProcessed,
		&b.DiagnosticsCount,
		&b.PayloadsWithDiagnostics,
		&b.ErrorMessage,
		&createdStr,
		&updatedStr,
		&completedAt,
	)
	if err != nil {
		return nil, err
	}
	b.Status = BatchStatus(statusStr)

	b.CreatedAt, err = time.Parse(time.RFC3339Nano, createdStr)
	if err != nil {
		return nil, fmt.Errorf("store: parse created_at: %w", err)
	}
	b.UpdatedAt, err = time.Parse(time.RFC3339Nano, updatedStr)
	if err != nil {
		return nil, fmt.Errorf("store: parse updated_at: %w", err)
	}
	if completedAt.Valid && completedAt.String != "" {
		t, err := time.Parse(time.RFC3339Nano, completedAt.String)
		if err != nil {
			return nil, fmt.Errorf("store: parse completed_at: %w", err)
		}
		b.CompletedAt = &t
	}
	return &b, nil
}

func marshalExtractFields(ex PayloadExtract) (keysJSON, flatJSON, docsJSON, diagsJSON, statsJSON string, err error) {
	keys := nonNilStrings(ex.Keys)
	flat := nonNilStrings(ex.FlatKeys)
	docs := ex.Documents
	if docs == nil {
		docs = []sift.Document{}
	}
	diags := ex.Diagnostics
	if diags == nil {
		diags = []PayloadDiagnostic{}
	}

	bKeys, err := json.Marshal(keys)
	if err != nil {
		return "", "", "", "", "", fmt.Errorf("store: marshal keys: %w", err)
	}
	bFlat, err := json.Marshal(flat)
	if err != nil {
		return "", "", "", "", "", fmt.Errorf("store: marshal flat keys: %w", err)
	}
	bDocs, err := json.Marshal(docs)
	if err != nil {
		return "", "", "", "", "", fmt.Errorf("store: marshal documents: %w", err)
	}
	bDiags, err := json.Marshal(diags)
	if err != nil {
		return "", "", "", "", "", fmt.Errorf("store: marshal diagnostics: %w", err)
	}
	bStats, err := json.Marshal(ex.Stats)
	if err != nil {
		return "", "", "", "", "", fmt.Errorf("store: marshal stats: %w", err)
	}
	return string(bKeys), string(bFlat), string(bDocs), string(bDiags), string(bStats), nil
}

func unmarshalExtractFields(ex *PayloadExtract, keysJSON, flatJSON, docsJSON, diagsJSON, statsJSON string) error {
	if err := json.Unmarshal([]byte(keysJSON), &ex.Keys); err != nil {
		return fmt.Errorf("store: unmarshal keys: %w", err)
	}
	if ex.Keys == nil {
		ex.Keys = []string{}
	}
	if err := json.Unmarshal([]byte(flatJSON), &ex.FlatKeys); err != nil {
		return fmt.Errorf("store: unmarshal flat keys: %w", err)
	}
	if ex.FlatKeys == nil {
		ex.FlatKeys = []string{}
	}
	if err := json.Unmarshal([]byte(docsJSON), &ex.Documents); err != nil {
		return fmt.Errorf("store: unmarshal documents: %w", err)
	}
	if ex.Documents == nil {
		ex.Documents = []sift.Document{}
	}
	if err := json.Unmarshal([]byte(diagsJSON), &ex.Diagnostics); err != nil {
		return fmt.Errorf("store: unmarshal diagnostics: %w", err)
	}
	if ex.Diagnostics == nil {
		ex.Diagnostics = []PayloadDiagnostic{}
	}
	if err := json.Unmarshal([]byte(statsJSON), &ex.Stats); err != nil {
		return fmt.Errorf("store: unmarshal stats: %w", err)
	}
	return nil
}
