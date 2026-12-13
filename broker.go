package main

import (
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// Broker fans out Server-Sent Events to every browser watching an event.
// Messages are just event names (e.g. "people", "gifts-12"); the browser
// reacts by re-fetching the matching HTML fragment via htmx.
type Broker struct {
	mu   sync.Mutex
	subs map[string]map[chan string]struct{}
	seq  atomic.Int64
}

func NewBroker() *Broker { return &Broker{subs: map[string]map[chan string]struct{}{}} }

func (b *Broker) subscribe(eventID string) chan string {
	ch := make(chan string, 16)
	b.mu.Lock()
	if b.subs[eventID] == nil {
		b.subs[eventID] = map[chan string]struct{}{}
	}
	b.subs[eventID][ch] = struct{}{}
	b.mu.Unlock()
	return ch
}

func (b *Broker) unsubscribe(eventID string, ch chan string) {
	b.mu.Lock()
	delete(b.subs[eventID], ch)
	if len(b.subs[eventID]) == 0 {
		delete(b.subs, eventID)
	}
	b.mu.Unlock()
}

// Publish notifies all listeners of an event. Never blocks: a client whose
// buffer is full is too slow and will simply miss a (redundant) refresh.
func (b *Broker) Publish(eventID string, names ...string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs[eventID] {
		for _, n := range names {
			select {
			case ch <- n:
			default:
			}
		}
	}
}

func (b *Broker) ServeEvent(w http.ResponseWriter, r *http.Request, eventID string) {
	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no") // disable proxy buffering (nginx)

	ch := b.subscribe(eventID)
	defer b.unsubscribe(eventID, ch)

	send := func(name string) bool {
		_, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: 1\n\n", b.seq.Add(1), name)
		return err == nil && rc.Flush() == nil
	}

	// The bare id line (no data) sets the browser's last-event-id without
	// dispatching anything, so even a quiet stream resyncs after a reconnect.
	fmt.Fprintf(w, "retry: 3000\nid: %d\n\n", b.seq.Add(1))
	// A reconnecting browser sends Last-Event-ID; it may have missed
	// updates while offline (phone asleep, tunnel...), so tell it to resync.
	if r.Header.Get("Last-Event-ID") != "" {
		if !send("resync") {
			return
		}
	} else if rc.Flush() != nil {
		return
	}

	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case name := <-ch:
			if !send(name) {
				return
			}
		case <-ping.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil || rc.Flush() != nil {
				return
			}
		}
	}
}
