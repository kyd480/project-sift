package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	specpkg "github.com/ripsim/project-sift/api"
	"github.com/ripsim/project-sift/internal/ingest"
	"github.com/ripsim/project-sift/internal/pipeline"
	"github.com/ripsim/project-sift/internal/store"
	"github.com/ripsim/project-sift/pkg/sift"
)

func contextWithRequestID(ctx context.Context, reqID string) context.Context {
	return context.WithValue(ctx, requestIDKey, reqID)
}

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type uploadBatchResponse struct {
	BatchID      string            `json:"batchId"`
	Status       store.BatchStatus `json:"status"`
	PayloadCount int               `json:"payloadCount"`
	TotalBytes   int64             `json:"totalBytes"`
	CreatedAt    time.Time         `json:"createdAt"`
}

type batchSummaryDTO struct {
	BatchID                 string              `json:"batchId"`
	Status                  store.BatchStatus   `json:"status"`
	Progress                store.BatchProgress `json:"progress"`
	DiagnosticsCount        int                 `json:"diagnosticsCount"`
	PayloadsWithDiagnostics int                 `json:"payloadsWithDiagnostics"`
	ErrorMessage            string              `json:"errorMessage,omitempty"`
	CreatedAt               time.Time           `json:"createdAt"`
	UpdatedAt               time.Time           `json:"updatedAt"`
	CompletedAt             *time.Time          `json:"completedAt,omitempty"`
}

type listBatchesResponse struct {
	Batches []batchSummaryDTO `json:"batches"`
	Total   int               `json:"total"`
	Limit   int               `json:"limit"`
	Offset  int               `json:"offset"`
}

func (s *Server) handleUploadBatch(w http.ResponseWriter, r *http.Request) {
	batch, err := s.svc.UploadBatch(r.Context(), r.Header.Get("Content-Type"), r.Body)
	if err != nil {
		switch {
		case errors.Is(err, pipeline.ErrQueueFull), errors.Is(err, pipeline.ErrShuttingDown):
			w.Header().Set("Retry-After", "2")
			writeError(w, http.StatusServiceUnavailable, "queue_full", "extraction queue is at capacity; retry shortly")
		case errors.Is(err, ingest.ErrUnsupportedMediaType):
			writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", err.Error())
		case errors.Is(err, ingest.ErrPayloadTooLarge), errors.Is(err, ingest.ErrTooManyPayloads):
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", err.Error())
		case errors.Is(err, ingest.ErrInvalidBatch):
			writeError(w, http.StatusBadRequest, "invalid_batch", err.Error())
		default:
			s.cfg.Logger.Error("upload batch failed", "error", err)
			writeError(w, http.StatusInternalServerError, "internal_error", "failed to ingest batch")
		}
		return
	}

	writeJSON(w, http.StatusAccepted, uploadBatchResponse{
		BatchID:      batch.BatchID,
		Status:       batch.Status,
		PayloadCount: batch.Progress.TotalPayloads,
		TotalBytes:   batch.Progress.TotalBytes,
		CreatedAt:    batch.CreatedAt,
	})
}

func (s *Server) handleListBatches(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 50
	if raw := q.Get("limit"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 || v > 200 {
			writeError(w, http.StatusBadRequest, "invalid_query", "limit must be an integer between 1 and 200")
			return
		}
		limit = v
	}

	offset := 0
	if raw := q.Get("offset"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			writeError(w, http.StatusBadRequest, "invalid_query", "offset must be a non-negative integer")
			return
		}
		offset = v
	}

	var statusFilter store.BatchStatus
	if raw := q.Get("status"); raw != "" {
		switch store.BatchStatus(raw) {
		case store.BatchStatusBusy, store.BatchStatusCompleted, store.BatchStatusFailed:
			statusFilter = store.BatchStatus(raw)
		default:
			writeError(w, http.StatusBadRequest, "invalid_query", "status must be one of: busy, completed, failed")
			return
		}
	}

	batches, total, err := s.svc.ListBatches(r.Context(), store.ListBatchesFilter{
		Limit:  limit,
		Offset: offset,
		Status: statusFilter,
	})
	if err != nil {
		s.cfg.Logger.Error("list batches failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to list batches")
		return
	}

	items := make([]batchSummaryDTO, len(batches))
	for i, b := range batches {
		items[i] = batchSummaryDTO{
			BatchID:                 b.BatchID,
			Status:                  b.Status,
			Progress:                b.Progress,
			DiagnosticsCount:        b.DiagnosticsCount,
			PayloadsWithDiagnostics: b.PayloadsWithDiagnostics,
			ErrorMessage:            b.ErrorMessage,
			CreatedAt:               b.CreatedAt,
			UpdatedAt:               b.UpdatedAt,
			CompletedAt:             b.CompletedAt,
		}
	}

	writeJSON(w, http.StatusOK, listBatchesResponse{
		Batches: items,
		Total:   total,
		Limit:   limit,
		Offset:  offset,
	})
}

func (s *Server) handleGetBatch(w http.ResponseWriter, r *http.Request) {
	batchID := r.PathValue("batchId")
	if batchID == "" {
		writeError(w, http.StatusBadRequest, "invalid_batch_id", "batchId is required")
		return
	}

	format, ok := parseKeyFormat(r.URL.Query().Get("keyFormat"))
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_query", "keyFormat must be 'paths' or 'flat'")
		return
	}

	b, err := s.svc.GetBatch(r.Context(), batchID, format)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "batch_not_found", fmt.Sprintf("batch %q not found", batchID))
			return
		}
		s.cfg.Logger.Error("get batch failed", "batchId", batchID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to retrieve batch")
		return
	}

	writeJSON(w, http.StatusOK, b)
}

func (s *Server) handleBatchEvents(w http.ResponseWriter, r *http.Request) {
	batchID := r.PathValue("batchId")
	if batchID == "" {
		writeError(w, http.StatusBadRequest, "invalid_batch_id", "batchId is required")
		return
	}

	format, ok := parseKeyFormat(r.URL.Query().Get("keyFormat"))
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_query", "keyFormat must be 'paths' or 'flat'")
		return
	}

	view, ch, cancel, err := s.svc.SubscribeBatch(r.Context(), batchID, format)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "batch_not_found", fmt.Sprintf("batch %q not found", batchID))
			return
		}
		s.cfg.Logger.Error("subscribe batch failed", "batchId", batchID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to subscribe to batch events")
		return
	}
	defer cancel()

	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	if err := writeSSEEvent(w, rc, pipeline.BatchEvent{
		Type:                    pipeline.EventSnapshot,
		BatchID:                 view.BatchID,
		Status:                  view.Status,
		Progress:                view.Progress,
		DiagnosticsCount:        view.DiagnosticsCount,
		PayloadsWithDiagnostics: view.PayloadsWithDiagnostics,
		ErrorMessage:            view.ErrorMessage,
		Timestamp:               time.Now().UTC(),
		Batch:                   view,
	}); err != nil {
		return
	}

	if ch == nil {
		termType := pipeline.EventBatchCompleted
		if view.Status == store.BatchStatusFailed {
			termType = pipeline.EventBatchFailed
		}
		_ = writeSSEEvent(w, rc, pipeline.BatchEvent{
			Type:                    termType,
			BatchID:                 view.BatchID,
			Status:                  view.Status,
			Progress:                view.Progress,
			DiagnosticsCount:        view.DiagnosticsCount,
			PayloadsWithDiagnostics: view.PayloadsWithDiagnostics,
			ErrorMessage:            view.ErrorMessage,
			Timestamp:               time.Now().UTC(),
			Batch:                   view,
		})
		return
	}

	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepalive.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			if err := rc.Flush(); err != nil {
				return
			}
		case evt, open := <-ch:
			if !open {
				return
			}
			if evt.Batch != nil {
				evt.Batch = evt.Batch.WithKeyFormat(format)
			}
			if err := writeSSEEvent(w, rc, evt); err != nil {
				return
			}
			if evt.Type == pipeline.EventBatchCompleted || evt.Type == pipeline.EventBatchFailed {
				return
			}
		}
	}
}

func (s *Server) handleOpenAPI(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(specpkg.OpenAPISpec)
}

func (s *Server) handleSwaggerUI(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(specpkg.SwaggerUIHTML)
}

func (s *Server) handleSwaggerRedirect(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/docs", http.StatusFound)
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.HealthCheck(r.Context()); err != nil {
		writeError(w, http.StatusServiceUnavailable, "unhealthy", "database readiness check failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleMetrics(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.svc.Metrics())
}

func parseKeyFormat(raw string) (sift.KeyFormat, bool) {
	switch raw {
	case "", string(sift.KeyFormatPaths):
		return sift.KeyFormatPaths, true
	case string(sift.KeyFormatFlat):
		return sift.KeyFormatFlat, true
	default:
		return "", false
	}
}

func writeSSEEvent(w http.ResponseWriter, rc *http.ResponseController, evt pipeline.BatchEvent) error {
	payload, err := json.Marshal(evt)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", evt.Type, payload); err != nil {
		return err
	}
	return rc.Flush()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, errorEnvelope{
		Error: errorBody{
			Code:    code,
			Message: msg,
		},
	})
}
