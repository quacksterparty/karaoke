package web

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"quackster/internal/party"
)

// sseStream reads one /events response as the parsed events a browser would see.
type sseStream struct {
	events <-chan party.Change
}

func (h *harness) sse(c *http.Client, path string) *sseStream {
	h.t.Helper()
	res, err := c.Get(h.srv.URL + path)
	if err != nil {
		h.t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		h.t.Fatalf("stream %s: %d", path, res.StatusCode)
	}
	if got := res.Header.Get("Content-Type"); got != "text/event-stream" {
		h.t.Fatalf("Content-Type = %q", got)
	}
	if got := res.Header.Get("X-Accel-Buffering"); got != "no" {
		h.t.Fatalf("X-Accel-Buffering = %q", got)
	}
	if got := res.Header.Get("Cache-Control"); got != "no-store" {
		h.t.Fatalf("Cache-Control = %q", got)
	}
	h.t.Cleanup(func() { res.Body.Close() })
	out := make(chan party.Change, 8)
	go func() {
		defer close(out)
		scanner := bufio.NewScanner(res.Body)
		for scanner.Scan() {
			line := scanner.Text()
			if !strings.HasPrefix(line, "data: ") {
				continue // "event: change" and the heartbeat comment
			}
			var event struct {
				Kind     string `json:"kind"`
				Revision int64  `json:"revision"`
				PlayID   int64  `json:"play_id"`
			}
			if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event) != nil {
				return
			}
			out <- party.Change{Revision: event.Revision, PlayID: event.PlayID}
		}
	}()
	return &sseStream{events: out}
}

func (s *sseStream) next(t *testing.T) party.Change {
	t.Helper()
	select {
	case ev, ok := <-s.events:
		if !ok {
			t.Fatal("stream closed before an event")
		}
		return ev
	case <-time.After(2 * time.Second):
		t.Fatal("no event within 2s")
		return party.Change{}
	}
}

func (s *sseStream) quiet(t *testing.T) {
	t.Helper()
	select {
	case ev := <-s.events:
		t.Fatalf("unexpected event %+v", ev)
	case <-time.After(250 * time.Millisecond):
	}
}

func TestEventsRequireAuth(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	h.party()

	if res, _ := h.get(h.client(), "/events?kind=host"); res.StatusCode != http.StatusForbidden {
		t.Fatalf("host stream without host cookie: %d", res.StatusCode)
	}
	if res, _ := h.get(h.client(), "/events?kind=stage"); res.StatusCode != http.StatusForbidden {
		t.Fatalf("stage stream without host cookie: %d", res.StatusCode)
	}
	if res, _ := h.get(h.client(), "/events?kind=room"); res.StatusCode != http.StatusForbidden {
		t.Fatalf("room stream without guest cookie: %d", res.StatusCode)
	}
	if res, _ := h.get(host, "/events?kind=room"); res.StatusCode != http.StatusForbidden {
		t.Fatalf("host cookie opened the guest stream: %d", res.StatusCode)
	}
	if res, _ := h.get(host, "/events?kind=everything"); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown kind: %d", res.StatusCode)
	}
}

func TestEventsDeliverMutation(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	if res, _ := h.post(host, "/host/start-party", nil); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("start party: %d", res.StatusCode)
	}
	ada := h.guest("Ada")
	p, _ := h.store.Party(t.Context())

	stream := h.sse(host, fmt.Sprintf("/events?kind=host&since=%d", p.Revision))
	if res, _ := h.post(ada, "/room/requests", url.Values{"track": {"f1"}}); res.StatusCode != http.StatusOK {
		t.Fatalf("request: %d", res.StatusCode)
	}
	ev := stream.next(t)
	if ev.Revision <= p.Revision || ev.PlayID != p.ActivePlay {
		t.Fatalf("event %+v, party was %+v", ev, p)
	}

	// The guest stream sees the same revision change.
	guest := h.sse(ada, fmt.Sprintf("/events?kind=room&since=%d", ev.Revision))
	if res, _ := h.post(host, "/host/play", nil); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("play: %d", res.StatusCode)
	}
	if ev2 := guest.next(t); ev2.Revision <= ev.Revision {
		t.Fatalf("guest stream did not move: %+v after %+v", ev2, ev)
	}
}

func TestEventsDuplicateReplayIsQuiet(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	h.post(host, "/host/start-party", nil)
	p, _ := h.store.Party(t.Context())

	// A reconnect with the revision the page already rendered replays nothing.
	stream := h.sse(host, fmt.Sprintf("/events?kind=host&since=%d", p.Revision))
	stream.quiet(t)

	// A duplicate publish carries a revision the client already has.
	h.store.Hub().Publish(party.Change{Revision: p.Revision, PlayID: p.ActivePlay})
	stream.quiet(t)

	// A newer one does arrive, and an older replayed revision after it is
	// dropped again: the stage animation can only restart on a real change.
	h.store.Hub().Publish(party.Change{Revision: p.Revision + 1, PlayID: p.ActivePlay})
	if ev := stream.next(t); ev.Revision != p.Revision+1 {
		t.Fatalf("event %+v", ev)
	}
	h.store.Hub().Publish(party.Change{Revision: p.Revision, PlayID: p.ActivePlay})
	stream.quiet(t)
}

// TestPollingStillResyncs is the fallback path: with no stream open at all the
// HTMX fragments and /stage/state still move.
func TestPollingStillResyncs(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	h.post(host, "/host/start-party", nil)
	ada := h.guest("Ada")
	h.post(ada, "/room/requests", url.Values{"track": {"f1"}})
	h.post(ada, "/room/requests", url.Values{"track": {"f2"}})
	h.post(host, "/host/play", nil)

	_, body := h.get(host, "/host/live")
	if !strings.Contains(body, "Dancing Queen") {
		t.Fatalf("host fragment before skip: %s", body)
	}
	if res, _ := h.post(host, "/host/skip", nil); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("skip: %d", res.StatusCode)
	}
	_, body = h.get(host, "/host/live")
	if !strings.Contains(body, "Bohemian Rhapsody") || strings.Contains(body, "Dancing Queen") {
		t.Fatalf("host fragment after skip: %s", body)
	}
	_, body = h.get(ada, "/room/now")
	if !strings.Contains(body, "Bohemian Rhapsody") {
		t.Fatalf("guest now fragment after skip: %s", body)
	}
	_, body = h.get(host, "/stage/state")
	if !strings.Contains(body, "Bohemian Rhapsody") {
		t.Fatalf("stage state after skip: %s", body)
	}
}

// TestEndPartyReachesTheStage guards the reason the revision counter outlives
// the party row: the stage must leave the last song when the party ends.
func TestEndPartyReachesTheStage(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	h.post(host, "/host/start-party", nil)
	ada := h.guest("Ada")
	h.post(ada, "/room/requests", url.Values{"track": {"f1"}})
	h.post(host, "/host/play", nil)

	_, body := h.get(host, "/stage/state")
	var before stageState
	if err := json.Unmarshal([]byte(body), &before); err != nil {
		t.Fatal(err)
	}
	if before.Track == nil {
		t.Fatal("stage is not showing the playing song")
	}
	if res, _ := h.post(host, "/host/end-party", nil); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("end party: %d", res.StatusCode)
	}
	_, body = h.get(host, "/stage/state")
	var after stageState
	if err := json.Unmarshal([]byte(body), &after); err != nil {
		t.Fatal(err)
	}
	if after.Revision <= before.Revision {
		t.Fatalf("revision after end = %d, was %d; the stage would ignore it", after.Revision, before.Revision)
	}
	if after.Track != nil {
		t.Fatalf("stage still has a track: %s", body)
	}
}

// TestEventsSyncOnConnect is the resync path: a page that loaded an older
// revision (or a client that never had one) is told the current one at once.
func TestEventsSyncOnConnect(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	h.post(host, "/host/start-party", nil)
	ada := h.guest("Ada")
	h.post(ada, "/room/requests", url.Values{"track": {"f1"}})
	h.post(host, "/host/play", nil)
	p, _ := h.store.Party(t.Context())

	stream := h.sse(host, fmt.Sprintf("/events?kind=stage&since=%d", p.Revision-1))
	if ev := stream.next(t); ev.Revision != p.Revision || ev.PlayID != p.ActivePlay {
		t.Fatalf("connect sync = %+v, party = %+v", ev, p)
	}
	// A stream with no since at all is synced too.
	stream = h.sse(ada, "/events?kind=room")
	if ev := stream.next(t); ev.Revision != p.Revision {
		t.Fatalf("sync without since = %+v", ev)
	}
}
