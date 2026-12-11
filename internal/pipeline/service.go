package pipeline

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/ripsim/project-sift/internal/ingest"
	"github.com/ripsim/project-sift/internal/store"
	"github.com/ripsim/project-sift/pkg/sift"
)

var (
	// ErrQueueFull is returned when the bounded worker queue has reached capacity.
	ErrQueueFull = errors.New("pipeline: job queue is full")
	// ErrShuttingDown is returned when new uploads arrive during shutdown.
	ErrShuttingDown = errors.New("pipeline: service is shutting down")
)

// Config configures the asynchronous extraction pipeline service.
type Config struct {
	SpoolDir         string
	Workers          int
	QueueSize        int
	Limits           ingest.Limits
	ExtractOptions   sift.Options
	HexContextRadius int
	Logger           *slog.Logger
}

func normalizeConfig(cfg Config) Config {
	if cfg.Workers <= 0 {
		cfg.Workers = max(1, runtime.NumCPU())
	}
	if cfg.QueueSize <= 0 {
		cfg.QueueSize = 64
	}
	if cfg.Limits.MaxPayloadBytes <= 0 {
		cfg.Limits.MaxPayloadBytes = ingest.DefaultLimits().MaxPayloadBytes
	}
	if cfg.Limits.MaxBatchPayloads <= 0 {
		cfg.Limits.MaxBatchPayloads = ingest.DefaultLimits().MaxBatchPayloads
	}
	defOpts := sift.DefaultOptions()
	if cfg.ExtractOptions.MaxDepth <= 0 {
		cfg.ExtractOptions = defOpts
		cfg.ExtractOptions.ProgressInterval = 256 * 1024
	} else if cfg.ExtractOptions.ProgressInterval <= 0 {
		cfg.ExtractOptions.ProgressInterval = 256 * 1024
	}
	if cfg.HexContextRadius <= 0 {
		cfg.HexContextRadius = 32
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return cfg
}

// Service coordinates payload ingestion, SQLite persistence, worker execution,
// SSE notifications, and observability metrics.
type Service struct {
	cfg     Config
	store   store.Store
	broker  *EventBroker
	metrics *Metrics

	mu           sync.RWMutex
	started      bool
	closed       bool
	workerCtx    context.Context
	workerCancel context.CancelFunc
	jobs         chan string
	wg           sync.WaitGroup
}

// NewService constructs a Service backed by st and cfg.
func NewService(st store.Store, cfg Config) (*Service, error) {
	if st == nil {
		return nil, fmt.Errorf("pipeline: store must not be nil")
	}
	cfg = normalizeConfig(cfg)
	if cfg.SpoolDir == "" {
		return nil, fmt.Errorf("pipeline: SpoolDir must not be empty")
	}
	if err := os.MkdirAll(cfg.SpoolDir, 0o750); err != nil {
		return nil, fmt.Errorf("pipeline: create spool dir: %w", err)
	}

	return &Service{
		cfg:     cfg,
		store:   st,
		broker:  NewEventBroker(),
		metrics: NewMetrics(cfg.QueueSize),
		jobs:    make(chan string, cfg.QueueSize),
	}, nil
}

// Start recovers any interrupted busy batches and launches the bounded worker pool.
func (s *Service) Start(ctx context.Context) error {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return nil
	}
	if s.closed {
		s.mu.Unlock()
		return ErrShuttingDown
	}
	s.workerCtx, s.workerCancel = context.WithCancel(context.Background())
	s.started = true
	s.mu.Unlock()

	if err := s.recoverInterruptedBatches(ctx); err != nil {
		return err
	}

	for range s.cfg.Workers {
		s.wg.Add(1)
		go s.workerLoop()
	}

	s.cfg.Logger.Info("pipeline started",
		"workers", s.cfg.Workers,
		"queueSize", s.cfg.QueueSize,
		"spoolDir", s.cfg.SpoolDir,
	)
	return nil
}

// Shutdown stops accepting new uploads, cancels in-flight workers, and waits for them to exit.
func (s *Service) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	cancel := s.workerCancel
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) recoverInterruptedBatches(ctx context.Context) error {
	busy, err := s.store.ListBusyBatches(ctx)
	if err != nil {
		return fmt.Errorf("pipeline: list busy batches: %w", err)
	}

	for _, b := range busy {
		intact := len(b.Extracts) > 0
		for _, ex := range b.Extracts {
			if ex.Status == store.PayloadStatusCompleted {
				continue
			}
			if ex.SpoolPath == "" {
				intact = false
				break
			}
			if _, statErr := os.Stat(ex.SpoolPath); statErr != nil {
				intact = false
				break
			}
		}

		if intact {
			select {
			case s.jobs <- b.BatchID:
				s.metrics.RecordBatchSubmitted()
				s.cfg.Logger.Info("recovered interrupted batch for processing", "batchId", b.BatchID)
				continue
			default:
			}
		}

		_ = os.RemoveAll(filepath.Join(s.cfg.SpoolDir, b.BatchID))
		if finErr := s.store.FinalizeBatch(ctx, b.BatchID, store.BatchStatusFailed, "interrupted by server restart"); finErr != nil {
			s.cfg.Logger.Error("failed to finalize interrupted batch", "batchId", b.BatchID, "error", finErr)
		} else {
			s.metrics.RecordBatchFinished(store.BatchStatusFailed)
			s.cfg.Logger.Warn("marked unrecoverable interrupted batch as failed", "batchId", b.BatchID)
		}
	}
	return nil
}

// UploadBatch streams raw payloads from body to disk, creates a busy batch record,
// and enqueues it on the bounded worker pool.
func (s *Service) UploadBatch(ctx context.Context, contentType string, body io.Reader) (*store.Batch, error) {
	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return nil, ErrShuttingDown
	}
	if !s.started {
		s.mu.RUnlock()
		return nil, fmt.Errorf("pipeline: service not started")
	}
	if len(s.jobs) >= cap(s.jobs) {
		s.mu.RUnlock()
		s.metrics.RecordQueueRejected()
		return nil, ErrQueueFull
	}
	s.mu.RUnlock()

	batchID, err := newBatchID()
	if err != nil {
		return nil, err
	}

	spooled, err := ingest.SpoolBatch(ctx, s.cfg.SpoolDir, batchID, contentType, body, s.cfg.Limits)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	var totalBytes int64
	extracts := make([]store.PayloadExtract, len(spooled))
	for i, sp := range spooled {
		totalBytes += sp.SizeBytes
		extracts[i] = store.PayloadExtract{
			PayloadIndex: sp.PayloadIndex,
			Filename:     sp.Filename,
			Status:       store.PayloadStatusQueued,
			SizeBytes:    sp.SizeBytes,
			Keys:         []string{},
			FlatKeys:     []string{},
			Documents:    []sift.Document{},
			Diagnostics:  []store.PayloadDiagnostic{},
			SpoolPath:    sp.SpoolPath,
		}
	}

	batch := &store.Batch{
		BatchID: batchID,
		Status:  store.BatchStatusBusy,
		Progress: store.BatchProgress{
			TotalPayloads: len(spooled),
			TotalBytes:    totalBytes,
		},
		CreatedAt: now,
		UpdatedAt: now,
		Extracts:  extracts,
	}

	if err := s.store.CreateBatch(ctx, batch); err != nil {
		_ = os.RemoveAll(filepath.Join(s.cfg.SpoolDir, batchID))
		return nil, err
	}

	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		_ = os.RemoveAll(filepath.Join(s.cfg.SpoolDir, batchID))
		_ = s.store.DeleteBatch(context.WithoutCancel(ctx), batchID)
		return nil, ErrShuttingDown
	}
	select {
	case s.jobs <- batchID:
		s.mu.RUnlock()
		s.metrics.RecordBatchSubmitted()
	default:
		s.mu.RUnlock()
		_ = os.RemoveAll(filepath.Join(s.cfg.SpoolDir, batchID))
		_ = s.store.DeleteBatch(context.WithoutCancel(ctx), batchID)
		s.metrics.RecordQueueRejected()
		return nil, ErrQueueFull
	}

	s.cfg.Logger.Info("batch accepted",
		"batchId", batchID,
		"payloadCount", len(spooled),
		"totalBytes", totalBytes,
	)
	return batch, nil
}

// GetBatch retrieves a batch formatted according to format.
func (s *Service) GetBatch(ctx context.Context, batchID string, format sift.KeyFormat) (*store.Batch, error) {
	b, err := s.store.GetBatch(ctx, batchID)
	if err != nil {
		return nil, err
	}
	return b.WithKeyFormat(format), nil
}

// ListBatches returns paginated batch summaries.
func (s *Service) ListBatches(ctx context.Context, filter store.ListBatchesFilter) ([]store.Batch, int, error) {
	return s.store.ListBatches(ctx, filter)
}

// SubscribeBatch subscribes to live events for batchID before reading the current snapshot
// so no intermediate or terminal events can be missed.
func (s *Service) SubscribeBatch(ctx context.Context, batchID string, format sift.KeyFormat) (*store.Batch, <-chan BatchEvent, func(), error) {
	ch, cancel := s.broker.Subscribe(batchID)
	b, err := s.store.GetBatch(ctx, batchID)
	if err != nil {
		cancel()
		return nil, nil, nil, err
	}
	view := b.WithKeyFormat(format)
	if view.Status != store.BatchStatusBusy {
		cancel()
		return view, nil, func() {}, nil
	}
	return view, ch, cancel, nil
}

// Metrics returns a point-in-time snapshot of pipeline observability metrics.
func (s *Service) Metrics() MetricsSnapshot {
	return s.metrics.Snapshot(len(s.jobs))
}

// HealthCheck verifies database connectivity for /healthz.
func (s *Service) HealthCheck(ctx context.Context) error {
	return s.store.Ping(ctx)
}

func (s *Service) workerLoop() {
	defer s.wg.Done()
	for {
		select {
		case <-s.workerCtx.Done():
			return
		case batchID := <-s.jobs:
			s.metrics.IncActiveWorkers(1)
			s.processBatch(s.workerCtx, batchID)
			s.metrics.IncActiveWorkers(-1)
		}
	}
}

func (s *Service) processBatch(ctx context.Context, batchID string) {
	b, err := s.store.GetBatch(ctx, batchID)
	if err != nil {
		s.cfg.Logger.Error("load batch for processing", "batchId", batchID, "error", err)
		return
	}

	var failureMsg string
	for _, ex := range b.Extracts {
		if ex.Status == store.PayloadStatusCompleted {
			continue
		}
		if ctx.Err() != nil {
			// Leave remaining spool files intact so restart recovery can resume cleanly.
			return
		}

		completedEx, canceled, errMsg := s.processPayload(ctx, batchID, ex)
		if canceled {
			return
		}
		if errMsg != "" && failureMsg == "" {
			failureMsg = errMsg
		}

		if err := s.store.CompletePayload(ctx, batchID, completedEx); err != nil {
			s.cfg.Logger.Error("persist completed payload",
				"batchId", batchID,
				"payloadIndex", ex.PayloadIndex,
				"error", err,
			)
			if failureMsg == "" {
				failureMsg = err.Error()
			}
			continue
		}

		curBatch, curErr := s.store.GetBatch(ctx, batchID)
		if curErr == nil {
			idx := ex.PayloadIndex
			s.broker.Publish(BatchEvent{
				Type:                    EventPayloadCompleted,
				BatchID:                 batchID,
				Status:                  curBatch.Status,
				Progress:                curBatch.Progress,
				DiagnosticsCount:        curBatch.DiagnosticsCount,
				PayloadsWithDiagnostics: curBatch.PayloadsWithDiagnostics,
				PayloadIndex:            &idx,
				PayloadStatus:           completedEx.Status,
			})
		}
	}

	_ = os.RemoveAll(filepath.Join(s.cfg.SpoolDir, batchID))

	finalStatus := store.BatchStatusCompleted
	if failureMsg != "" {
		finalStatus = store.BatchStatusFailed
	}

	if err := s.store.FinalizeBatch(ctx, batchID, finalStatus, failureMsg); err != nil {
		s.cfg.Logger.Error("finalize batch", "batchId", batchID, "error", err)
		return
	}
	s.metrics.RecordBatchFinished(finalStatus)

	finalBatch, err := s.store.GetBatch(ctx, batchID)
	if err == nil {
		evtType := EventBatchCompleted
		if finalStatus == store.BatchStatusFailed {
			evtType = EventBatchFailed
		}
		s.broker.Publish(BatchEvent{
			Type:                    evtType,
			BatchID:                 batchID,
			Status:                  finalBatch.Status,
			Progress:                finalBatch.Progress,
			DiagnosticsCount:        finalBatch.DiagnosticsCount,
			PayloadsWithDiagnostics: finalBatch.PayloadsWithDiagnostics,
			ErrorMessage:            finalBatch.ErrorMessage,
			Batch:                   finalBatch,
		})
	}
	s.broker.CloseBatch(batchID)

	s.cfg.Logger.Info("batch finished",
		"batchId", batchID,
		"status", finalStatus,
		"error", failureMsg,
	)
}

func (s *Service) processPayload(ctx context.Context, batchID string, ex store.PayloadExtract) (out store.PayloadExtract, canceled bool, failMsg string) {
	start := time.Now()
	out = store.PayloadExtract{
		PayloadIndex: ex.PayloadIndex,
		Filename:     ex.Filename,
		SizeBytes:    ex.SizeBytes,
		Keys:         []string{},
		FlatKeys:     []string{},
		Documents:    []sift.Document{},
		Diagnostics:  []store.PayloadDiagnostic{},
	}

	f, err := os.Open(ex.SpoolPath)
	if err != nil {
		out.Status = store.PayloadStatusFailed
		out.ErrorMessage = fmt.Sprintf("open spool file: %v", err)
		s.metrics.RecordPayloadCompleted(out, time.Since(start))
		return out, false, out.ErrorMessage
	}

	var lastProgressBytes int64
	opts := s.cfg.ExtractOptions
	opts.OnProgress = func(bytesRead int64, _ int) {
		if bytesRead-lastProgressBytes < opts.ProgressInterval {
			return
		}
		lastProgressBytes = bytesRead
		if err := s.store.UpdatePayloadProgress(ctx, batchID, ex.PayloadIndex, bytesRead); err != nil {
			return
		}
		if cur, err := s.store.GetBatch(ctx, batchID); err == nil {
			idx := ex.PayloadIndex
			s.broker.Publish(BatchEvent{
				Type:                    EventProgress,
				BatchID:                 batchID,
				Status:                  cur.Status,
				Progress:                cur.Progress,
				DiagnosticsCount:        cur.DiagnosticsCount,
				PayloadsWithDiagnostics: cur.PayloadsWithDiagnostics,
				PayloadIndex:            &idx,
				PayloadStatus:           store.PayloadStatusProcessing,
			})
		}
	}

	res, err := sift.NewExtractor(opts).Extract(ctx, f)
	if err != nil {
		_ = f.Close()
		if errors.Is(err, context.Canceled) && ctx.Err() != nil {
			return out, true, ""
		}
		_ = os.Remove(ex.SpoolPath)
		out.Status = store.PayloadStatusFailed
		out.ErrorMessage = fmt.Sprintf("extract payload: %v", err)
		s.metrics.RecordPayloadCompleted(out, time.Since(start))
		return out, false, out.ErrorMessage
	}

	diags := make([]store.PayloadDiagnostic, len(res.Diagnostics))
	for i, d := range res.Diagnostics {
		diags[i] = store.PayloadDiagnostic{
			Diagnostic: d,
			Context:    CaptureHexContext(f, ex.SizeBytes, d.Offset, s.cfg.HexContextRadius),
		}
	}

	_ = f.Close()
	if rmErr := os.Remove(ex.SpoolPath); rmErr != nil && !os.IsNotExist(rmErr) {
		s.cfg.Logger.Warn("failed to remove spool file", "batchId", batchID, "payloadIndex", ex.PayloadIndex, "error", rmErr)
	}

	out.Status = store.PayloadStatusCompleted
	out.BytesProcessed = res.Stats.BytesProcessed
	out.Keys = res.Keys
	out.FlatKeys = res.FlatKeys
	out.Documents = res.Documents
	out.Diagnostics = diags
	out.Stats = res.Stats

	s.metrics.RecordPayloadCompleted(out, time.Since(start))
	if len(diags) > 0 {
		s.cfg.Logger.Info("payload extracted with diagnostics",
			"batchId", batchID,
			"payloadIndex", ex.PayloadIndex,
			"documentsFound", len(res.Documents),
			"diagnosticsCount", len(diags),
		)
	}
	return out, false, ""
}

func newBatchID() (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("pipeline: generate batch id: %w", err)
	}
	return "b_" + hex.EncodeToString(b[:]), nil
}
