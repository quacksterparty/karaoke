package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"quackster/internal/party"
)

// sseHeartbeat keeps proxies from closing an idle stream.
const sseHeartbeat = 20 * time.Second

// Event is the push payload the pages parse: {kind, revision, play_id} and
// nothing else, because a page re-fetches its own fragment on a new revision.
//
// Exported so tygo can generate the matching TypeScript in
// static/stage-types.ts; keep the json tags and that file in step via 'just gen'.
type Event struct {
	Kind     string `json:"kind"`
	Revision int64  `json:"revision"`
	PlayID   int64  `json:"play_id"`
}

// events is the push channel: one stream per open page. Events carry only
// {kind, revision, play_id} — the page re-fetches its own fragment when the
// revision is newer, so there is no replay buffer and a duplicate is harmless.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind")
	switch kind {
	case "stage", "host":
		if !s.hostSession(r) {
			http.Error(w, "host only", http.StatusForbidden)
			return
		}
	case "room":
		if _, _, ok := s.guestSession(r); !ok {
			http.Error(w, "not signed in", http.StatusForbidden)
			return
		}
	default:
		http.Error(w, "kind must be stage, host or room", http.StatusBadRequest)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming is not supported", http.StatusInternalServerError)
		return
	}

	changes, unsubscribe := s.store.Hub().Subscribe()
	defer unsubscribe()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	// last is the revision this stream has already told the browser about.
	last := int64(-1)
	write := func(ev party.Change) bool {
		if ev.Revision <= last {
			return true // duplicate or replayed revision: the client would redraw nothing
		}
		last = ev.Revision
		data, err := json.Marshal(Event{Kind: kind, Revision: ev.Revision, PlayID: ev.PlayID})
		if err != nil {
			return false
		}
		// Unnamed on purpose: EventSource.onmessage only fires for those.
		if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	// Syncing on connect: a client that already rendered this revision is not
	// woken again, so a reconnect replays nothing; one that is behind gets the
	// current revision before any new one.
	since, sinceErr := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	cur := s.store.Change(r.Context())
	if sinceErr != nil || since != cur.Revision {
		if !write(cur) {
			return
		}
	} else {
		last = cur.Revision
	}

	heartbeat := time.NewTicker(sseHeartbeat)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-changes:
			if !write(ev) {
				return
			}
		case <-heartbeat.C:
			// A comment line is ignored by EventSource but keeps the socket warm.
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
