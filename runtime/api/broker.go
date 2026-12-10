// broker.go is the runtime event stream (card ELR-96, M4.1d): a Broker
// that assigns increasing ids to published events and fans them out to
// its subscribers without ever blocking the publisher — a slow
// subscriber loses events, the loop does not stop for the UI.
package api

import (
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"
)

// Event is one message on the stream (M4.1d): a typed event tied to a
// job (and optionally one of its ops) with a JSON payload.
type Event struct {
	ID    int64           `json:"id"`
	Type  string          `json:"type"`
	JobID string          `json:"job_id,omitempty"`
	OpID  string          `json:"op_id,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// SubInfo describes one subscriber on the stream (card m9-6b): who is
// listening on /v1/events, since when, and how much it has received.
// Since is RFC3339 (UTC) and set at connect; LastEvent is
// "<Type>/<event id>" of the last event delivered, empty until then.
// Events counts delivered events and Dropped counts the ones lost on a
// full channel — the counters the Connections and Plugins pages show.
type SubInfo struct {
	ID        string `json:"id"`
	Since     string `json:"since"`
	LastEvent string `json:"last_event"`
	Events    int64  `json:"events"`
	Dropped   int64  `json:"dropped"`
}

// sub is one registered subscriber: its channel plus the identity
// counters kept under the broker lock. seq is the connect order the id
// ("s<seq>") is derived from, so Subs can sort ids numerically.
type sub struct {
	seq  int
	info SubInfo
	ch   chan Event
}

// Broker fans events out to its subscribers. A publisher never blocks:
// a subscriber whose channel is full drops the event. IDs start at 1 and
// increase by one per published event.
type Broker struct {
	mu     sync.Mutex
	next   int64
	subSeq int
	buffer int
	subs   map[*sub]struct{}
	closed bool
}

// NewBroker returns a Broker whose subscriber channels hold up to
// buffer events (a non-positive buffer is treated as 1).
func NewBroker(buffer int) *Broker {
	if buffer < 1 {
		buffer = 1
	}
	return &Broker{next: 1, buffer: buffer, subs: make(map[*sub]struct{})}
}

// Publish assigns the next id to e and sends it to every subscriber. It
// never blocks: a subscriber whose channel is full drops the event. A
// publish after Close is a no-op.
func (b *Broker) Publish(e Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	e.ID = b.next
	b.next++
	for s := range b.subs {
		select {
		case s.ch <- e:
			s.info.Events++
			s.info.LastEvent = fmt.Sprintf("%s/%d", e.Type, e.ID)
		default: // full: this subscriber is slow and drops the event.
			s.info.Dropped++
		}
	}
}

// Subscribe registers a listener and returns its identity (a snapshot
// taken at connect: id "s<seq>" in connect order, Since now), a channel
// that receives every event published from now on, and a function that
// unsubscribes and closes the channel (safe to call more than once).
// A subscribe after Close returns a zero SubInfo (it never registers),
// an already-closed channel and a no-op cancel.
func (b *Broker) Subscribe() (SubInfo, <-chan Event, func()) {
	b.mu.Lock()
	s := &sub{ch: make(chan Event, b.buffer)}
	if b.closed {
		b.mu.Unlock()
		close(s.ch)
		return s.info, s.ch, func() {}
	}
	b.subSeq++
	s.seq = b.subSeq
	s.info.ID = fmt.Sprintf("s%d", b.subSeq)
	s.info.Since = time.Now().UTC().Format(time.RFC3339)
	b.subs[s] = struct{}{}
	b.mu.Unlock()
	cancel := func() {
		b.mu.Lock()
		if _, ok := b.subs[s]; ok {
			delete(b.subs, s)
			close(s.ch)
		}
		b.mu.Unlock()
	}
	return s.info, s.ch, cancel
}

// Subs returns a snapshot of the live subscribers sorted by id
// (numeric: ids are assigned in connect order, so "s2" sorts before
// "s10"). Nil when nobody is listening.
func (b *Broker) Subs() []SubInfo {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.subs) == 0 {
		return nil
	}
	live := make([]*sub, 0, len(b.subs))
	for s := range b.subs {
		live = append(live, s)
	}
	sort.Slice(live, func(i, j int) bool { return live[i].seq < live[j].seq })
	out := make([]SubInfo, len(live))
	for i, s := range live {
		out[i] = s.info
	}
	return out
}

// subsLen returns the number of active subscribers (test support: it is
// how a test waits for a handler to have subscribed before it reads the
// recorder, whose header writes the handler made just before).
func (b *Broker) subsLen() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs)
}

// Close ends the stream: every subscriber's channel is closed (so their
// read loops see the end), later publishes are no-ops, and later
// subscribes get an already-closed channel. Safe to call more than once.
func (b *Broker) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	subs := b.subs
	b.subs = make(map[*sub]struct{})
	b.mu.Unlock()
	for s := range subs {
		close(s.ch)
	}
}
