// Package feed tells the page, and the daemon's own parts, what changed.
package feed

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"
)

// Sink is where events go: nchan's channel on a server.
type Sink interface {
	// Send publishes one event, a JSON document.
	Send(ctx context.Context, event []byte) error
}

// Event is the contract's Event.
type Event struct {
	Type    string `json:"type"`
	Subject string `json:"subject,omitempty"`
	Payload any    `json:"payload"`
}

const (
	// room is how many events wait for a slow sink. The page asks again when
	// it misses some, so the oldest are dropped.
	room = 256
	// sendTimeout bounds one event.
	sendTimeout = 5 * time.Second
)

// Feed publishes events. Publish never waits for the sink.
type Feed struct {
	mu    sync.Mutex
	watch map[int]func(Event)
	next  int
	queue chan []byte
}

// New returns a feed whose events wait for Run.
func New() *Feed { return &Feed{watch: map[int]func(Event){}, queue: make(chan []byte, room)} }

// Watch calls w with every event published until it is stopped. The publisher
// may hold its locks, so w must not wait for it.
func (f *Feed) Watch(w func(Event)) (stop func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := f.next
	f.next++
	f.watch[n] = w
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		delete(f.watch, n)
	}
}

// Publish sends an event about subject. A nil payload is an empty one.
func (f *Feed) Publish(typ, subject string, payload any) {
	if payload == nil {
		payload = struct{}{}
	}
	ev := Event{typ, subject, payload}
	b, err := json.Marshal(ev)
	if err != nil {
		slog.Error("encode an event", "type", typ, "err", err)
		return
	}
	for sent := false; !sent; {
		select {
		case f.queue <- b:
			sent = true
		default:
			select {
			case <-f.queue:
			default:
			}
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, w := range f.watch {
		w(ev)
	}
}

// Run sends what is published to out until ctx ends.
func (f *Feed) Run(ctx context.Context, out Sink) {
	failing := false
	for {
		select {
		case <-ctx.Done():
			return
		case b := <-f.queue:
			ctx, cancel := context.WithTimeout(ctx, sendTimeout)
			err := out.Send(ctx, b)
			cancel()
			if err != nil && !failing {
				slog.Warn("events don't reach the page", "err", err)
			}
			failing = err != nil
		}
	}
}
