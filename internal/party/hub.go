package party

import "sync"

// Change wakes an open stream. Clients re-fetch metadata; the stage uses
// the attempt identity to sample playback without another store read.
type Change struct {
	Revision int64
	PartyID  int64
	PlayID   int64
	HasTrack bool
}

// Hub fans revision bumps out to the open SSE streams.
type Hub struct {
	mu   sync.Mutex
	next int
	subs map[int]chan Change
}

func NewHub() *Hub { return &Hub{subs: map[int]chan Change{}} }

// Publish wakes every subscriber. A subscriber that is still writing drops the
// wake-up; the event it is writing already leads to a fresh read of the store.
func (h *Hub) Publish(c Change) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, ch := range h.subs {
		select {
		case ch <- c:
		default:
		}
	}
}

// Subscribe returns the stream of changes and a function that closes it.
func (h *Hub) Subscribe() (<-chan Change, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.next++
	id := h.next
	ch := make(chan Change, 1)
	h.subs[id] = ch
	return ch, func() {
		h.mu.Lock()
		delete(h.subs, id)
		h.mu.Unlock()
	}
}
