package pipeline

import (
	"maps"
	"sync"
	"time"

	"github.com/ripsim/project-sift/internal/store"
)

// LatencySummary summarizes extraction durations in milliseconds.
type LatencySummary struct {
	Count int64   `json:"count"`
	MinMs float64 `json:"minMs"`
	MaxMs float64 `json:"maxMs"`
	AvgMs float64 `json:"avgMs"`
}

// MetricsSnapshot is the JSON payload served by GET /metrics.
type MetricsSnapshot struct {
	UptimeSeconds            float64          `json:"uptimeSeconds"`
	ActiveWorkers            int              `json:"activeWorkers"`
	QueueDepth               int              `json:"queueDepth"`
	QueueCapacity            int              `json:"queueCapacity"`
	BatchesSubmitted         int64            `json:"batchesSubmitted"`
	BatchesRejectedQueueFull int64            `json:"batchesRejectedQueueFull"`
	BatchesCompleted         int64            `json:"batchesCompleted"`
	BatchesFailed            int64            `json:"batchesFailed"`
	PayloadsProcessed        int64            `json:"payloadsProcessed"`
	PayloadsFailed           int64            `json:"payloadsFailed"`
	BytesProcessed           int64            `json:"bytesProcessed"`
	DocumentsExtracted       int64            `json:"documentsExtracted"`
	DiagnosticsTotal         int64            `json:"diagnosticsTotal"`
	DiagnosticsByCode        map[string]int64 `json:"diagnosticsByCode"`
	ExtractionLatencyMs      LatencySummary   `json:"extractionLatencyMs"`
}

// Metrics tracks runtime extraction and observability counters safely across goroutines.
type Metrics struct {
	mu                sync.Mutex
	startedAt         time.Time
	activeWorkers     int
	queueCapacity     int
	batchesSubmitted  int64
	batchesRejected   int64
	batchesCompleted  int64
	batchesFailed     int64
	payloadsProcessed int64
	payloadsFailed    int64
	bytesProcessed    int64
	docsExtracted     int64
	diagnosticsTotal  int64
	diagnosticsByCode map[string]int64
	latencyCount      int64
	latencySumMs      float64
	latencyMinMs      float64
	latencyMaxMs      float64
}

// NewMetrics initializes a Metrics recorder.
func NewMetrics(queueCapacity int) *Metrics {
	return &Metrics{
		startedAt:         time.Now().UTC(),
		queueCapacity:     queueCapacity,
		diagnosticsByCode: make(map[string]int64),
	}
}

func (m *Metrics) RecordBatchSubmitted() {
	m.mu.Lock()
	m.batchesSubmitted++
	m.mu.Unlock()
}

func (m *Metrics) RecordQueueRejected() {
	m.mu.Lock()
	m.batchesRejected++
	m.mu.Unlock()
}

func (m *Metrics) IncActiveWorkers(delta int) {
	m.mu.Lock()
	m.activeWorkers += delta
	m.mu.Unlock()
}

func (m *Metrics) RecordBatchFinished(status store.BatchStatus) {
	m.mu.Lock()
	if status == store.BatchStatusCompleted {
		m.batchesCompleted++
	} else if status == store.BatchStatusFailed {
		m.batchesFailed++
	}
	m.mu.Unlock()
}

func (m *Metrics) RecordPayloadCompleted(ex store.PayloadExtract, dur time.Duration) {
	ms := float64(dur.Nanoseconds()) / 1e6
	m.mu.Lock()
	if ex.Status == store.PayloadStatusFailed {
		m.payloadsFailed++
	} else {
		m.payloadsProcessed++
	}
	m.bytesProcessed += ex.BytesProcessed
	docCount := max(ex.Stats.DocumentsFound, len(ex.Documents))
	m.docsExtracted += int64(docCount)
	m.diagnosticsTotal += int64(len(ex.Diagnostics))
	for _, d := range ex.Diagnostics {
		m.diagnosticsByCode[string(d.Code)]++
	}
	m.latencyCount++
	m.latencySumMs += ms
	if m.latencyCount == 1 || ms < m.latencyMinMs {
		m.latencyMinMs = ms
	}
	if ms > m.latencyMaxMs {
		m.latencyMaxMs = ms
	}
	m.mu.Unlock()
}

// Snapshot returns a consistent point-in-time copy of all metrics.
func (m *Metrics) Snapshot(queueDepth int) MetricsSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()

	var avg float64
	if m.latencyCount > 0 {
		avg = m.latencySumMs / float64(m.latencyCount)
	}
	byCode := make(map[string]int64, len(m.diagnosticsByCode))
	maps.Copy(byCode, m.diagnosticsByCode)

	return MetricsSnapshot{
		UptimeSeconds:            time.Since(m.startedAt).Seconds(),
		ActiveWorkers:            m.activeWorkers,
		QueueDepth:               queueDepth,
		QueueCapacity:            m.queueCapacity,
		BatchesSubmitted:         m.batchesSubmitted,
		BatchesRejectedQueueFull: m.batchesRejected,
		BatchesCompleted:         m.batchesCompleted,
		BatchesFailed:            m.batchesFailed,
		PayloadsProcessed:        m.payloadsProcessed,
		PayloadsFailed:           m.payloadsFailed,
		BytesProcessed:           m.bytesProcessed,
		DocumentsExtracted:       m.docsExtracted,
		DiagnosticsTotal:         m.diagnosticsTotal,
		DiagnosticsByCode:        byCode,
		ExtractionLatencyMs: LatencySummary{
			Count: m.latencyCount,
			MinMs: m.latencyMinMs,
			MaxMs: m.latencyMaxMs,
			AvgMs: avg,
		},
	}
}
