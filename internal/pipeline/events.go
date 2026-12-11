package pipeline

import (
	"sync"
	"time"

	"github.com/ripsim/project-sift/internal/store"
)

// EventType names the Server-Sent Events emitted for a batch lifecycle.
type EventType string

const (
	EventSnapshot         EventType = "snapshot"
	EventProgress         EventType = "progress"
	EventPayloadCompleted EventType = "payload_completed"
	EventBatchCompleted   EventType = "batch_completed"
	EventBatchFailed      EventType = "batch_failed"
)

// BatchEvent is the JSON payload delivered on GET /v1/batches/{batchId}/events.
type BatchEvent struct {
	Type                    EventType           `json:"type"`
	BatchID                 string              `json:"batchId"`
	Status                  store.BatchStatus   `json:"status"`
	Progress                store.BatchProgress `json:"progress"`
	DiagnosticsCount        int                 `json:"diagnosticsCount"`
	PayloadsWithDiagnostics int                 `json:"payloadsWithDiagnostics"`
	PayloadIndex            *int                `json:"payloadIndex,omitempty"`
	PayloadStatus           store.PayloadStatus `json:"payloadStatus,omitempty"`
	ErrorMessage            string              `json:"errorMessage,omitempty"`
	Timestamp               time.Time           `json:"timestamp"`
	Batch                   *store.Batch        `json:"batch,omitempty"`
}

// EventBroker manages non-blocking per-batch SSE subscriber channels.
type EventBroker struct {
	mu   sync.RWMutex
	subs map[string]map[chan BatchEvent]struct{}
}

// NewEventBroker constructs an EventBroker.
func NewEventBroker() *EventBroker {
	return &EventBroker{
		subs: make(map[string]map[chan BatchEvent]struct{}),
	}
}

// Subscribe registers a buffered event channel for batchID and returns a cancel function.
func (b *EventBroker) Subscribe(batchID string) (<-chan BatchEvent, func()) {
	ch := make(chan BatchEvent, 32)
	b.mu.Lock()
	set := b.subs[batchID]
	if set == nil {
		set = make(map[chan BatchEvent]struct{})
		b.subs[batchID] = set
	}
	set[ch] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			b.mu.Lock()
			if set := b.subs[batchID]; set != nil {
				if _, ok := set[ch]; ok {
					delete(set, ch)
					close(ch)
				}
				if len(set) == 0 {
					delete(b.subs, batchID)
				}
			}
			b.mu.Unlock()
		})
	}
	return ch, cancel
}

// Publish fans out evt to all active subscribers of evt.BatchID without blocking workers.
func (b *EventBroker) Publish(evt BatchEvent) {
	if evt.Timestamp.IsZero() {
		evt.Timestamp = time.Now().UTC()
	}
	b.mu.RLock()
	set := b.subs[evt.BatchID]
	for ch := range set {
		select {
		case ch <- evt:
		default:
			// Drop intermediate progress event for slow subscriber; latest/terminal state remains available via GET.
		}
	}
	b.mu.RUnlock()
}

// CloseBatch closes and removes all subscriber channels for batchID after a terminal event.
func (b *EventBroker) CloseBatch(batchID string) {
	b.mu.Lock()
	set := b.subs[batchID]
	if set != nil {
		for ch := range set {
			close(ch)
		}
		delete(b.subs, batchID)
	}
	b.mu.Unlock()
}
