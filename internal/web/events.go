package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"quackster/internal/party"
	"quackster/internal/web/api"
)

// sseHeartbeat keeps proxies from closing an idle stream.
const sseHeartbeat = 20 * time.Second

// events is the push channel: one stream per open route. Events carry only
// {kind, revision, play_id} — the route re-fetches its own snapshot when the
// revision is newer, so there is no replay buffer and a duplicate is harmless.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind")
	switch kind {
	case "stage", "host":
		if !s.hostSession(r) {
			writeAPIError(w, http.StatusForbidden, "forbidden", "Sign in as the host to open this stream.")
			return
		}
	case "room":
		if _, _, ok := s.guestSession(r); !ok {
			writeAPIError(w, http.StatusUnauthorized, "unauthenticated", "Open your party invite link to join the queue.")
			return
		}
	default:
		writeAPIError(w, http.StatusBadRequest, "bad_request", "kind must be stage, host or room.")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeAPIError(w, http.StatusInternalServerError, "internal", "Streaming is not supported here.")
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
		data, err := json.Marshal(api.Event{
			Kind:     kind,
			Revision: strconv.FormatInt(ev.Revision, 10),
			PlayID:   strconv.FormatInt(ev.PlayID, 10),
		})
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
