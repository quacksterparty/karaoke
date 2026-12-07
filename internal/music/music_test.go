package music

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"quackster/internal/catalog"
	"quackster/internal/party"
)

type fakeMA struct {
	mu      sync.Mutex
	state   string
	ended   bool
	elapsed float64
	uri     string
	itemID  string
	itemSeq int
	items   int
	player  player
	extra   []player
	grouped bool
	unavail bool
	calls   []string
	search  []track
	failOn  map[string]bool
	queueID string

	queueMismatch bool
	tidalID       string
	reported      []string
}

func newFakeMA() *fakeMA {
	return &fakeMA{
		state:   "idle",
		player:  player{PlayerID: "p1", DisplayName: "Web (Firefox on Linux)", Available: true},
		queueID: "p1",
		tidalID: "tidal--x",
		failOn:  map[string]bool{},
		search: []track{
			{ItemID: "1", Provider: "tidal--x", Name: "Song 2", URI: "tidal--x://track/1", Duration: 122,
				Artists: []artist{{Name: "Blur"}},
				Metadata: struct {
					Images []image `json:"images"`
				}{Images: []image{
					{Type: "thumb", Path: "https://music.example/imageproxy?path=x", RemotelyAccessible: true},
					{Type: "thumb", Path: "https://resources.tidal.com/images/abc/750x750.jpg", RemotelyAccessible: true},
				}}},
			{ItemID: "2", Provider: "library", Name: "Not Tidal", URI: "library://track/2", Duration: 100},
		},
	}
}

func (f *fakeMA) serveHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Command string         `json:"command"`
		Args    map[string]any `json:"args"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, req.Command)
	if f.failOn[req.Command] {
		http.Error(w, "provider exploded", http.StatusBadGateway)
		return
	}
	write := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	switch req.Command {
	case "players/all":
		p := f.player
		p.Available = !f.unavail
		if f.grouped {
			p.GroupMembers = []string{"other"}
		}
		write(append([]player{p}, f.extra...))
	case "providers":
		write([]provider{{InstanceID: f.tidalID, Domain: "tidal", Available: true}})
	case "player_queues/get":
		queueID := f.queueID
		if requested, ok := req.Args["queue_id"].(string); ok && f.knownPlayer(requested) {
			queueID = requested // each real player has a queue with its own id
		}
		if f.queueMismatch {
			queueID = "someone-elses-queue"
		}
		q := playerQueue{QueueID: queueID, State: f.state, Ended: f.ended, ElapsedTime: f.elapsed,
			Items: f.items, RepeatMode: "off"}
		if f.uri != "" {
			q.CurrentItem = &queueItem{QueueItemID: f.itemID, Name: "Song", MediaItem: &struct {
				URI  string `json:"uri"`
				Name string `json:"name"`
			}{URI: f.uri}}
		}
		write(q)
	case "player_queues/play_media":
		media, _ := req.Args["media"].([]any)
		if len(media) > 0 {
			f.uri, _ = media[0].(string)
		}
		// MA creates a fresh queue item per play, even for the same track.
		f.itemSeq++
		f.itemID = "qi-" + strconv.Itoa(f.itemSeq)
		f.state, f.ended, f.elapsed, f.items = "playing", false, 0, 1
		write(nil)
	case "player_queues/pause":
		f.state = "idle"
		write(nil)
	case "player_queues/resume":
		f.state = "playing"
		write(nil)
	case "player_queues/stop":
		f.state, f.ended = "idle", false
		write(nil)
	case "music/search":
		f.reported = append(f.reported, req.Args["search_query"].(string))
		write(searchResults{Tracks: f.search})
	default:
		write(nil)
	}
}

func (f *fakeMA) knownPlayer(id string) bool {
	if id == f.player.PlayerID {
		return true
	}
	for _, p := range f.extra {
		if p.PlayerID == id {
			return true
		}
	}
	return false
}

func (f *fakeMA) snapshot() (state string, uri string, calls []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state, f.uri, append([]string(nil), f.calls...)
}

func (f *fakeMA) set(state string, elapsed float64, ended bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state, f.elapsed, f.ended = state, elapsed, ended
}

func newTarget(t *testing.T, c *Client) *Target {
	t.Helper()
	tg := NewTarget(c)
	t.Cleanup(tg.Close)
	return tg
}

func open(t *testing.T, f *fakeMA) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(f.serveHTTP))
	t.Cleanup(srv.Close)
	c, err := Open(t.Context(), Config{URL: srv.URL, Token: "tok", PlayerID: "p1"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestOpenValidatesFixedTarget(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(*fakeMA){
		"unknown player": func(f *fakeMA) { f.player.PlayerID = "other" },
		"unavailable":    func(f *fakeMA) { f.unavail = true },
		"grouped":        func(f *fakeMA) { f.grouped = true },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeMA()
			mutate(f)
			srv := httptest.NewServer(http.HandlerFunc(f.serveHTTP))
			defer srv.Close()
			_, err := Open(t.Context(), Config{URL: srv.URL, Token: "tok", PlayerID: "p1"})
			if err == nil {
				t.Fatal("expected startup to reject this target")
			}
			// Only a vanished player is recoverable: startup clears it and lets
			// the host pick again. An unavailable or grouped target is not.
			if got, want := errors.Is(err, ErrPlayerNotFound), name == "unknown player"; got != want {
				t.Fatalf("ErrPlayerNotFound = %v, want %v (err: %v)", got, want, err)
			}
		})
	}

	// MA answering with someone else's queue is refused: the queue must be the
	// player's own, or playback would land on another device.
	f := newFakeMA()
	f.queueMismatch = true
	srv := httptest.NewServer(http.HandlerFunc(f.serveHTTP))
	defer srv.Close()
	if _, err := Open(t.Context(), Config{URL: srv.URL, Token: "tok", PlayerID: "p1"}); err == nil {
		t.Fatal("expected startup to reject a foreign queue id")
	}
}

func TestSearchMapsTrustedTracksOnly(t *testing.T) {
	t.Parallel()
	f := newFakeMA()
	c := open(t, f)
	tracks, err := c.Search(t.Context(), "song 2", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(tracks) != 1 {
		t.Fatalf("got %d tracks, want only the TIDAL one", len(tracks))
	}
	got := tracks[0]
	if got.Provider != "tidal--x" || got.ID != "tidal--x://track/1" {
		t.Fatalf("ids = %q %q", got.Provider, got.ID)
	}
	if got.Title != "Song 2" || got.Artist != "Blur" || got.DurationMs != 122_000 {
		t.Fatalf("metadata = %+v", got)
	}
	if got.CoverURL != "https://resources.tidal.com/images/abc/750x750.jpg" {
		t.Fatalf("cover must come from the approved TIDAL host, got %q", got.CoverURL)
	}

	if _, err := c.Lookup(t.Context(), got.ID); err != nil {
		t.Fatalf("search result should be enqueueable: %v", err)
	}
	if _, err := c.Lookup(t.Context(), "tidal--x://track/999"); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("unsearched id must not resolve, got %v", err)
	}
}

func TestAdoptReattachesToTheItemAPreviousRunStarted(t *testing.T) {
	t.Parallel()
	f := newFakeMA()
	c := open(t, f)
	tg := newTarget(t, c)
	a := party.Attempt{PartyID: 1, PlayID: 7, TrackID: "tidal--x://track/1", Duration: 200 * time.Second}
	if err := tg.Play(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	f.set("playing", 12, false)

	// The process died; MA kept playing. A fresh target knows nothing until it
	// is handed the queue item the old one captured.
	restarted := newTarget(t, c)
	if _, ok := restarted.Snapshot(t.Context(), a); ok {
		t.Fatal("a fresh target must not be on the old attempt")
	}
	snap, ok := restarted.Adopt(t.Context(), a, tg.ItemID(a))
	if !ok || !snap.Playing {
		t.Fatalf("adopt = %+v, ok=%v", snap, ok)
	}
	if snap.Position != 12*time.Second {
		t.Fatalf("position = %v, want the player's 12s", snap.Position)
	}

	// A record MA no longer has must be refused, not followed.
	if _, ok := newTarget(t, c).Adopt(t.Context(), a, "queue-item-that-is-gone"); ok {
		t.Fatal("an unknown queue item must not be adopted")
	}
}

func TestTargetPredictsEndAndUsesEndedAsConfirmation(t *testing.T) {
	t.Parallel()
	f := newFakeMA()
	c := open(t, f)
	tg := newTarget(t, c)
	a := party.Attempt{PartyID: 1, PlayID: 1, TrackID: "tidal--x://track/1", Duration: 122 * time.Second}
	if err := tg.Play(t.Context(), a); err != nil {
		t.Fatal(err)
	}

	// MA lags behind the audio: position reaches the duration before `ended`.
	f.set("playing", 121.5, false)
	select {
	case ev := <-tg.Events():
		if ev.PartyID != 1 || ev.PlayID != 1 {
			t.Fatalf("event = %+v", ev)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("predicted end did not fire")
	}

	// The later `ended=true` must not advance a second time.
	f.set("idle", 0, true)
	select {
	case ev := <-tg.Events():
		t.Fatalf("duplicate end event: %+v", ev)
	case <-time.After(2500 * time.Millisecond):
	}
}

func TestTargetIgnoresUnrelatedPlayback(t *testing.T) {
	t.Parallel()
	f := newFakeMA()
	c := open(t, f)
	tg := newTarget(t, c)
	a := party.Attempt{PartyID: 1, PlayID: 1, TrackID: "tidal--x://track/1", Duration: 60 * time.Second}
	if err := tg.Play(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.uri, f.itemID = "tidal--x://track/other", "external"
	f.state, f.ended = "idle", true
	f.mu.Unlock()
	select {
	case ev := <-tg.Events():
		t.Fatalf("unrelated source ended Quackster's attempt: %+v", ev)
	case <-time.After(2500 * time.Millisecond):
	}
}

func TestTargetNoEndWhilePaused(t *testing.T) {
	t.Parallel()
	f := newFakeMA()
	c := open(t, f)
	tg := newTarget(t, c)
	a := party.Attempt{PartyID: 1, PlayID: 1, TrackID: "tidal--x://track/1", Duration: 120 * time.Second}
	if err := tg.Play(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	f.set("idle", 30, false) // paused, as MA reports it
	select {
	case ev := <-tg.Events():
		t.Fatalf("paused attempt reported an end: %+v", ev)
	case <-time.After(2500 * time.Millisecond):
	}
}

func TestResumeRestartsWhenQueueWasReplaced(t *testing.T) {
	t.Parallel()
	f := newFakeMA()
	c := open(t, f)
	tg := newTarget(t, c)
	a := party.Attempt{PartyID: 1, PlayID: 1, TrackID: "tidal--x://track/1", Duration: 60 * time.Second}
	if err := tg.Play(t.Context(), a); err != nil {
		t.Fatal(err)
	}

	f.mu.Lock()
	// Another source took the queue: new item id and uri.
	f.uri, f.itemID, f.state, f.ended, f.elapsed = "tidal--x://track/other", "external", "playing", false, 12
	f.mu.Unlock()
	if err := tg.Resume(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	state, uri, calls := f.snapshot()
	if uri != a.TrackID || state != "playing" {
		t.Fatalf("resume should replay the attempt, got state=%s uri=%s", state, uri)
	}
	if !contains(calls, "player_queues/play_media") {
		t.Fatalf("expected play_media, calls: %v", calls)
	}
}

func TestReconcileStopsOnlyOurLeftoverTrack(t *testing.T) {
	t.Parallel()
	f := newFakeMA()
	c := open(t, f)
	f.mu.Lock()
	f.uri, f.state = "tidal--x://track/1", "playing"
	f.mu.Unlock()
	if err := c.Reconcile(t.Context(), "tidal--x://track/1"); err != nil {
		t.Fatal(err)
	}
	if state, _, _ := f.snapshot(); state != "idle" {
		t.Fatalf("leftover track still playing: %s", state)
	}

	f.mu.Lock()
	f.uri, f.state = "tidal--x://track/other", "playing"
	f.mu.Unlock()
	if err := c.Reconcile(t.Context(), "tidal--x://track/1"); err != nil {
		t.Fatal(err)
	}
	if state, _, _ := f.snapshot(); state != "playing" {
		t.Fatalf("reconcile touched an unrelated source: %s", state)
	}
}

func TestSwitcherMovesBetweenUsablePlayers(t *testing.T) {
	t.Parallel()
	f := newFakeMA()
	f.extra = []player{
		{PlayerID: "p2", DisplayName: "Kitchen", Available: true},
		{PlayerID: "p3", DisplayName: "Grouped", Available: true, GroupMembers: []string{"p1"}},
		{PlayerID: "p4", DisplayName: "Offline", Available: false},
	}
	srv := httptest.NewServer(http.HandlerFunc(f.serveHTTP))
	defer srv.Close()
	sw, err := NewSwitcher(t.Context(), Config{URL: srv.URL, Token: "tok", PlayerID: "p1"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sw.Close)
	opts, err := sw.Players(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(opts) != 2 || opts[0].Name != "Web (Firefox on Linux)" || opts[1].Name != "Kitchen" {
		t.Fatalf("usable outputs = %+v, want grouped/offline filtered", opts)
	}
	for _, bad := range []string{"p3", "p4", "nope"} {
		if _, err := sw.Select(t.Context(), bad); !errors.Is(err, ErrUnknownPlayer) {
			t.Fatalf("selecting %q should be refused, got %v", bad, err)
		}
	}
	if _, err := sw.Select(t.Context(), "p2"); err != nil {
		t.Fatal(err)
	}
	if sw.Name() != "Kitchen" {
		t.Fatalf("switcher name = %q", sw.Name())
	}
	if sw.Target() == nil || sw.Catalog() == nil {
		t.Fatal("switch must leave a target and catalog")
	}
}

// The host picks the room output in the UI, so a switcher must come up without
// one: search works, nothing can play, and Select binds the queue.
func TestSwitcherStartsWithoutAPlayer(t *testing.T) {
	t.Parallel()
	f := newFakeMA()
	f.extra = []player{{PlayerID: "p2", DisplayName: "Kitchen", Available: true}}
	srv := httptest.NewServer(http.HandlerFunc(f.serveHTTP))
	t.Cleanup(srv.Close)

	sw, err := NewSwitcher(t.Context(), Config{URL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatalf("open without a player: %v", err)
	}
	t.Cleanup(sw.Close)
	if sw.Target() != nil {
		t.Fatal("a playback target exists before a player is picked")
	}
	if sw.Name() != "" {
		t.Fatalf("switcher name = %q, want empty", sw.Name())
	}
	opts, err := sw.Players(t.Context())
	if err != nil || len(opts) != 2 {
		t.Fatalf("players = %+v, %v", opts, err)
	}
	if _, err := sw.Select(t.Context(), "p2"); err != nil {
		t.Fatalf("select after start: %v", err)
	}
	if sw.Target() == nil || sw.Name() != "Kitchen" {
		t.Fatalf("after select: target=%v name=%q", sw.Target(), sw.Name())
	}
}

func TestProviderFailureIsReportedNotSwallowed(t *testing.T) {
	t.Parallel()
	f := newFakeMA()
	f.failOn["player_queues/play_media"] = true
	c := open(t, f)
	tg := newTarget(t, c)
	err := tg.Play(t.Context(), party.Attempt{PartyID: 1, PlayID: 1, TrackID: "tidal--x://track/1", Duration: time.Minute})
	if err == nil {
		t.Fatal("play failure must surface to the engine")
	}
	if !strings.Contains(err.Error(), "play_media") {
		t.Fatalf("error should name the command: %v", err)
	}
}

func contains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// TestMain fails the package when a test leaves a goroutine behind: targets,
// workers and their provider clients all own one.
func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}
