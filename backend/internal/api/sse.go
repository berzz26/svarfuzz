package api

import (
	"sync"

	"github.com/berzz26/svarfuzz/backend/internal/ingest"
)

// Broker fans out lecture ingestion ProgressEvents to connected SSE clients.
type Broker struct {
	mu     sync.RWMutex
	subs   map[string]map[chan ingest.ProgressEvent]struct{}
	latest map[string]ingest.ProgressEvent
}

// NewBroker constructs an SSE event broker.
func NewBroker() *Broker {
	return &Broker{
		subs:   make(map[string]map[chan ingest.ProgressEvent]struct{}),
		latest: make(map[string]ingest.ProgressEvent),
	}
}

// Publish records the latest event for a lecture and broadcasts it non-blockingly.
func (b *Broker) Publish(ev ingest.ProgressEvent) {
	b.mu.Lock()
	b.latest[ev.LectureID] = ev
	clients := b.subs[ev.LectureID]
	for ch := range clients {
		select {
		case ch <- ev:
		default:
			// Drop slow-client backlog rather than stalling ingestion.
		}
	}
	b.mu.Unlock()
}

// Subscribe registers a listener channel for a lectureID and returns its latest known event.
func (b *Broker) Subscribe(lectureID string) (ch chan ingest.ProgressEvent, latest *ingest.ProgressEvent, unsubscribe func()) {
	ch = make(chan ingest.ProgressEvent, 16)
	b.mu.Lock()
	if b.subs[lectureID] == nil {
		b.subs[lectureID] = make(map[chan ingest.ProgressEvent]struct{})
	}
	b.subs[lectureID][ch] = struct{}{}
	if ev, ok := b.latest[lectureID]; ok {
		cp := ev
		latest = &cp
	}
	b.mu.Unlock()

	unsubscribe = func() {
		b.mu.Lock()
		if clients := b.subs[lectureID]; clients != nil {
			delete(clients, ch)
			if len(clients) == 0 {
				delete(b.subs, lectureID)
			}
		}
		b.mu.Unlock()
		close(ch)
	}
	return ch, latest, unsubscribe
}
