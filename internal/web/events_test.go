package web

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"quackster/internal/party"
	"quackster/internal/web/api"
)

// sseStream reads one /api/v1/events response as the events a browser would see.
type sseStream struct {
	events   <-chan party.Change
	playback <-chan api.StagePlayback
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
	done := make(chan struct{})
	h.t.Cleanup(func() {
		close(done)
		res.Body.Close()
	})
	out := make(chan party.Change, 8)
	playback := make(chan api.StagePlayback, 8)
	go func() {
		defer close(out)
		defer close(playback)
		scanner := bufio.NewScanner(res.Body)
		name := ""
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				name = ""
			}
			if kind, ok := strings.CutPrefix(line, "event: "); ok {
				name = kind
			}
			data, ok := strings.CutPrefix(line, "data: ")
			if !ok {
				continue
			}
			if name == "playback" {
				var sample api.StagePlayback
				if json.Unmarshal([]byte(data), &sample) != nil {
					return
				}
				select {
				case playback <- sample:
				case <-done:
					return
				}
				continue
			}
			var event api.Event
			if json.Unmarshal([]byte(data), &event) != nil {
				return
			}
			revision, revErr := strconv.ParseInt(event.Revision, 10, 64)
			playID, playErr := strconv.ParseInt(event.PlayID, 10, 64)
			if revErr != nil || playErr != nil {
				return // the decimal-string contract broke
			}
			select {
			case out <- party.Change{Revision: revision, PlayID: playID}:
			case <-done:
				return
			}
		}
	}()
	return &sseStream{events: out, playback: playback}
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

	if res, data := h.apiDo(h.client(), "GET", "/events?kind=host", ""); res.StatusCode != http.StatusForbidden || !json.Valid(data) {
		t.Fatalf("host stream without host cookie: %d %s", res.StatusCode, data)
	}
	if res, data := h.apiDo(h.client(), "GET", "/events?kind=stage", ""); res.StatusCode != http.StatusForbidden {
		t.Fatalf("stage stream without host cookie: %d %s", res.StatusCode, data)
	}
	if res, data := h.apiDo(h.client(), "GET", "/events?kind=room", ""); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("room stream without guest cookie: %d %s", res.StatusCode, data)
	}
	if res, _ := h.apiDo(host, "GET", "/events?kind=room", ""); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("host cookie opened the guest stream: %d", res.StatusCode)
	}
	if res, data := h.apiDo(host, "GET", "/events?kind=everything", ""); res.StatusCode != http.StatusBadRequest || !json.Valid(data) {
		t.Fatalf("unknown kind: %d %s", res.StatusCode, data)
	}
}

func TestEventsDeliverMutation(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	h.hostActionDo(host, "/host/party", "")
	ada := h.guest("Ada")
	p, _ := h.store.Party(t.Context())

	stream := h.sse(host, fmt.Sprintf("/api/v1/events?kind=host&since=%d", p.Revision))
	if res, data := h.apiDo(ada, "POST", "/room/requests", `{"track_id":"f1"}`); res.StatusCode != http.StatusOK {
		t.Fatalf("request: %d %s", res.StatusCode, data)
	}
	ev := stream.next(t)
	if ev.Revision <= p.Revision || ev.PlayID != p.ActivePlay {
		t.Fatalf("event %+v, party was %+v", ev, p)
	}

	// The guest stream sees the same revision change.
	guest := h.sse(ada, fmt.Sprintf("/api/v1/events?kind=room&since=%d", ev.Revision))
	h.hostActionDo(host, "/host/play", "")
	if ev2 := guest.next(t); ev2.Revision <= ev.Revision {
		t.Fatalf("guest stream did not move: %+v after %+v", ev2, ev)
	}
}

func TestStageEventsStreamPlaybackWithoutBumpingRevision(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	h.hostActionDo(host, "/host/party", "")
	ada := h.guest("Ada")
	h.apiDo(ada, "POST", "/room/requests", `{"track_id":"f1"}`)
	h.hostActionDo(host, "/host/play", "")
	state := h.stageStateOf(host, "")

	hostFeed := h.sse(host, "/api/v1/events?kind=host&since="+state.Revision)
	stageFeed := h.sse(host, "/api/v1/events?kind=stage&since="+state.Revision)
	next := func() api.StagePlayback {
		t.Helper()
		select {
		case sample, ok := <-stageFeed.playback:
			if !ok {
				t.Fatal("stage stream closed before a playback sample")
			}
			return sample
		case <-time.After(3 * time.Second):
			t.Fatal("stage stream did not send a playback sample")
			return api.StagePlayback{}
		}
	}

	first, second := next(), next()
	for _, sample := range []api.StagePlayback{first, second} {
		if sample.Revision != state.Revision || sample.PlayID != state.PlayID || !sample.Available || !sample.Playing {
			t.Fatalf("stage sample doesn't match the playing attempt: %+v", sample)
		}
	}
	if second.Position <= first.Position || second.SampledAt <= first.SampledAt {
		t.Fatalf("playback did not advance: %+v -> %+v", first, second)
	}
	select {
	case sample := <-hostFeed.playback:
		t.Fatalf("host feed received a stage clock sample: %+v", sample)
	default:
	}
}

func TestEventsDuplicateReplayIsQuiet(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	h.hostActionDo(host, "/host/party", "")
	p, _ := h.store.Party(t.Context())

	// A reconnect with the revision the page already rendered replays nothing.
	stream := h.sse(host, fmt.Sprintf("/api/v1/events?kind=host&since=%d", p.Revision))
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
// snapshots still move on their own reads.
func TestPollingStillResyncs(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	h.hostActionDo(host, "/host/party", "")
	ada := h.guest("Ada")
	for _, track := range []string{"f1", "f2"} {
		h.apiDo(ada, "POST", "/room/requests", `{"track_id":"`+track+`"}`)
	}
	playing := h.hostActionDo(host, "/host/play", "")
	if playing.Now == nil || playing.Now.Title != "Dancing Queen" {
		t.Fatalf("host snapshot before skip: %+v", playing.Now)
	}
	if skipped := h.hostActionDo(host, "/host/skip", `{"play_id":"`+playing.Now.PlayID+`"}`); skipped.Now == nil || skipped.Now.Title != "Bohemian Rhapsody" {
		t.Fatalf("host snapshot after skip: %+v", skipped.Now)
	}
	if room := h.roomState(ada); room.Now == nil || room.Now.Title != "Bohemian Rhapsody" {
		t.Fatalf("guest snapshot after skip: %+v", room.Now)
	}
	if stage := h.stageStateOf(host, ""); stage.Track == nil || stage.Track.Title != "Bohemian Rhapsody" {
		t.Fatalf("stage after skip: %+v", stage.Track)
	}
}

// TestEndPartyReachesTheStage guards the reason the revision counter outlives
// the party row: the stage must leave the last song when the party ends.
func TestEndPartyReachesTheStage(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	h.hostActionDo(host, "/host/party", "")
	ada := h.guest("Ada")
	h.apiDo(ada, "POST", "/room/requests", `{"track_id":"f1"}`)
	h.hostActionDo(host, "/host/play", "")

	before := h.stageStateOf(host, "")
	if before.Track == nil {
		t.Fatal("stage is not showing the playing song")
	}
	h.hostActionDo(host, "/host/end", "")
	after := h.stageStateOf(host, "")
	if decimalID(t, after.Revision) <= decimalID(t, before.Revision) {
		t.Fatalf("revision after end = %s, was %s; the stage would ignore it", after.Revision, before.Revision)
	}
	if after.Track != nil {
		t.Fatalf("stage still has a track: %+v", after.Track)
	}
}

// TestEventsSyncOnConnect is the resync path: a page that loaded an older
// revision (or a client that never had one) is told the current one at once.
func TestEventsSyncOnConnect(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	h.hostActionDo(host, "/host/party", "")
	ada := h.guest("Ada")
	h.apiDo(ada, "POST", "/room/requests", `{"track_id":"f1"}`)
	h.hostActionDo(host, "/host/play", "")
	p, _ := h.store.Party(t.Context())

	stream := h.sse(host, fmt.Sprintf("/api/v1/events?kind=stage&since=%d", p.Revision-1))
	if ev := stream.next(t); ev.Revision != p.Revision || ev.PlayID != p.ActivePlay {
		t.Fatalf("connect sync = %+v, party = %+v", ev, p)
	}
	// A stream with no since at all is synced too.
	stream = h.sse(ada, "/api/v1/events?kind=room")
	if ev := stream.next(t); ev.Revision != p.Revision {
		t.Fatalf("sync without since = %+v", ev)
	}
}

// TestEventsWriteTypedErrors pins the API error shape before a stream starts.
func TestEventsWriteTypedErrors(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	res, data := h.apiDo(h.client(), "GET", "/events?kind=room", "")
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("stranger stream: %d %s", res.StatusCode, data)
	}
	if got := decode[api.ErrorBody](t, data); got.Code != "unauthenticated" {
		t.Fatalf("stranger code: %q", got.Code)
	}
	if got := res.Header.Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("content type: %q", got)
	}
}
