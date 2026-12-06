package party

import "sync"

// Change wakes an open stream. It carries no state — clients re-fetch what they
// show — so no replay buffer is needed and a duplicate is harmless.
type Change struct {
	Revision int64
	PlayID   int64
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
func (h *Hub) Publish(revision, playID int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, ch := range h.subs {
		select {
		case ch <- Change{Revision: revision, PlayID: playID}:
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
