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

const stagePlaybackInterval = time.Second

// events sends revision invalidations on every stream and named playback
// samples on the stage stream only. Playback does not move the party revision.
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

	emit := func(name string, payload any) bool {
		data, err := json.Marshal(payload)
		if err != nil {
			return false
		}
		if name != "" {
			if _, err := fmt.Fprintf(w, "event: %s\n", name); err != nil {
				return false
			}
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	last := int64(-1)
	write := func(ev party.Change) bool {
		if ev.Revision <= last {
			return true
		}
		last = ev.Revision
		return emit("", api.Event{
			Kind:     kind,
			Revision: strconv.FormatInt(ev.Revision, 10),
			PlayID:   strconv.FormatInt(ev.PlayID, 10),
		})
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

	writePlayback := func() bool {
		sample := api.StagePlayback{
			Revision:  strconv.FormatInt(cur.Revision, 10),
			PlayID:    strconv.FormatInt(cur.PlayID, 10),
			SampledAt: time.Now().UnixMilli(),
		}
		if cur.HasTrack {
			attempt := party.Attempt{PartyID: cur.PartyID, PlayID: cur.PlayID}
			snap, ok := s.engine.PlaybackSnapshot(r.Context(), attempt)
			sample.Available = ok
			if ok {
				sample.Playing = snap.Playing
				sample.Position = snap.Position.Seconds()
			}
		}
		return emit("playback", sample)
	}

	var playbackTicks <-chan time.Time
	if kind == "stage" {
		if !writePlayback() {
			return
		}
		// Sample the Go cache, not MA or SQLite; the browser interpolates between samples.
		ticker := time.NewTicker(stagePlaybackInterval)
		defer ticker.Stop()
		playbackTicks = ticker.C
	}

	heartbeat := time.NewTicker(sseHeartbeat)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-changes:
			if kind == "stage" && ev.Revision > last {
				// Wakes may coalesce. Sample the committed attempt instead of the queued notice.
				cur = s.store.Change(r.Context())
				ev = cur
			}
			if !write(ev) {
				return
			}
		case <-playbackTicks:
			if cur.HasTrack && !writePlayback() {
				return
			}
		case <-heartbeat.C:
			if kind == "stage" && !s.hostSession(r) {
				return
			}
			// A comment line is ignored by EventSource but keeps the socket warm.
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
