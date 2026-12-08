package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"quackster/internal/catalog"
	"quackster/internal/party"
	"quackster/internal/web/api"
)

// hostState reads the console snapshot, failing the test on a non-200.
func (h *harness) hostState(c *http.Client) api.HostState {
	h.t.Helper()
	res, data := h.apiDo(c, "GET", "/host/state", "")
	if res.StatusCode != http.StatusOK {
		h.t.Fatalf("host state: %d %s", res.StatusCode, data)
	}
	return decode[api.HostState](h.t, data)
}

// hostAction posts one console action and returns the fresh snapshot it answers
// with, so a test sees exactly what the acting page would show.
func (h *harness) hostActionDo(c *http.Client, path, body string) api.HostState {
	h.t.Helper()
	res, data := h.apiDo(c, "POST", path, body)
	if res.StatusCode != http.StatusOK {
		h.t.Fatalf("%s: %d %s", path, res.StatusCode, data)
	}
	return decode[api.HostState](h.t, data)
}

func decimalID(t *testing.T, id string) int64 {
	t.Helper()
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 {
		t.Fatalf("not a decimal id: %q", id)
	}
	return n
}

// TestAPIHostStateInactive pins the no-party console: a complete, typed shape
// with an empty queue and no invite, and the revision still a decimal string.
func TestAPIHostStateInactive(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()

	res, data := h.apiDo(host, "GET", "/host/state", "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("host state: %d %s", res.StatusCode, data)
	}
	if got := res.Header.Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("content type: %q", got)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		t.Fatalf("decode %s: %v", data, err)
	}
	for _, want := range []string{"revision", "active", "state", "invite_url", "invite_qr", "output", "output_id", "output_ready", "now", "queue"} {
		if _, ok := keys[want]; !ok {
			t.Fatalf("host state lost %q: %s", want, data)
		}
	}
	if string(keys["now"]) != "null" || string(keys["queue"]) != "[]" {
		t.Fatalf("empty console is not null/empty array: %s", data)
	}

	state := decode[api.HostState](t, data)
	decimalID(t, state.Revision)
	if state.Active || state.State != "" || state.InviteURL != "" || state.InviteQR != "" {
		t.Fatalf("inactive state: %+v", state)
	}
	if state.Output != "fake player (development)" || state.OutputID != "" || !state.OutputReady {
		t.Fatalf("outputs: %+v", state)
	}
	if state.Now != nil || state.Queue == nil || len(state.Queue) != 0 {
		t.Fatalf("song/queue: %+v", state)
	}
}

// TestAPIHostActiveState covers the party view through the same endpoints the
// console uses, and proves a second host reads the same revision and attempt.
func TestAPIHostActiveState(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	first, second := h.host(), h.host()
	ada := h.guest("Ada")
	h.apiDo(ada, "POST", "/room/requests", `{"track_id":"f1"}`)
	h.apiDo(ada, "POST", "/room/requests", `{"track_id":"f2"}`)

	started := h.hostActionDo(first, "/host/party", "")
	if !started.Active || started.State != party.StateIdle || started.Now != nil {
		t.Fatalf("started console: %+v", started)
	}
	p := h.party()
	if started.InviteURL != "http://localhost:8080/join/"+p.Invite || !strings.HasPrefix(started.InviteQR, "data:image/png;base64,") {
		t.Fatalf("invite: %+v", started)
	}
	if len(started.Queue) != 2 || started.Queue[0].Title != "Dancing Queen" || !started.Queue[0].CanRemove {
		t.Fatalf("queue: %+v", started.Queue)
	}

	playing := h.hostActionDo(first, "/host/play", "")
	if playing.State != party.StateRunning || playing.Now == nil {
		t.Fatalf("playing: %+v", playing)
	}
	playID := decimalID(t, playing.Now.PlayID)
	after, err := h.store.Party(t.Context())
	if err != nil || after.ActivePlay != playID {
		t.Fatalf("play id %q is not the active attempt %d (%v)", playing.Now.PlayID, after.ActivePlay, err)
	}
	if row := playing.Queue[0]; row.State != party.EntryCurrent || row.CanRemove {
		t.Fatalf("current row: %+v", row)
	}

	// The other host sees the same party, revision and attempt, and can drive it.
	seen := h.hostState(second)
	if seen.Revision != playing.Revision || seen.Now == nil || seen.Now.PlayID != playing.Now.PlayID {
		t.Fatalf("second host: %+v vs %+v", seen, playing)
	}
	paused := h.hostActionDo(second, "/host/pause", "")
	if paused.State != party.StatePaused || paused.Now == nil || paused.Now.Playing || paused.Now.PlayID != playing.Now.PlayID {
		t.Fatalf("paused: %+v", paused)
	}
	resumed := h.hostActionDo(first, "/host/play", "")
	if resumed.State != party.StateRunning || resumed.Now == nil || !resumed.Now.Playing {
		t.Fatalf("resumed: %+v", resumed)
	}
}

// TestAPIHostOutputs covers the separate player listing: only the host may read
// it, duplicate display names stay distinct by id, and the selected marker
// follows the current player id rather than its name.
func TestAPIHostOutputs(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	currentID := "p1"
	h.ws.SetOutputPicker(OutputPicker{
		Name:    func() string { return "Web (Firefox on Linux)" },
		Current: func() string { return currentID },
		List: func(context.Context) ([]OutputOption, error) {
			return []OutputOption{
				{ID: "p1", Name: "Web (Firefox on Linux)"},
				{ID: "p2", Name: "Web (Firefox on Linux)"},
				{ID: "p3", Name: "Kitchen"},
			}, nil
		},
		Select: func(_ context.Context, id string) (string, error) {
			if id == "p3" {
				return "", errors.New("unusable output")
			}
			currentID = id
			return "Web (Firefox on Linux)", nil
		},
	})
	host, guest := h.host(), h.guest("Ada")

	res, data := h.apiDo(host, "GET", "/host/outputs", "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("outputs: %d %s", res.StatusCode, data)
	}
	choices := decode[api.OutputsResponse](t, data)
	if choices.CurrentID != "p1" || len(choices.Outputs) != 3 {
		t.Fatalf("choices: %+v", choices)
	}
	selected := 0
	for _, choice := range choices.Outputs {
		if choice.Selected {
			selected++
			if choice.ID != "p1" {
				t.Fatalf("selected a row by name, not id: %+v", choice)
			}
		}
	}
	if selected != 1 {
		t.Fatalf("selected rows = %d, want 1: %+v", selected, choices.Outputs)
	}
	// Two players share a display name, so their labels must still differ.
	if choices.Outputs[0].Label == choices.Outputs[1].Label || !strings.Contains(choices.Outputs[0].Label, "p1") {
		t.Fatalf("duplicate labels: %+v", choices.Outputs)
	}

	if res, data := h.apiDo(guest, "GET", "/host/outputs", ""); res.StatusCode != http.StatusForbidden {
		t.Fatalf("guest listed outputs: %d %s", res.StatusCode, data)
	}
	if res, data := h.apiDo(h.client(), "GET", "/host/outputs", ""); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("stranger listed outputs: %d %s", res.StatusCode, data)
	}

	// Selecting by id returns the refreshed console the host then shows.
	picked := h.hostActionDo(host, "/host/output", `{"output_id":"p2"}`)
	if picked.OutputID != "p2" {
		t.Fatalf("selected output: %+v", picked)
	}
	if id, name, ok := h.store.Output(t.Context()); !ok || id != "p2" || name != "Web (Firefox on Linux)" {
		t.Fatalf("stored output = %q %q %v", id, name, ok)
	}
	res, data = h.apiDo(host, "POST", "/host/output", `{"output_id":"p3"}`)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("unusable output: %d %s", res.StatusCode, data)
	}
	if got := decode[api.ErrorBody](t, data); got.Code != "output_unavailable" {
		t.Fatalf("code: %q", got.Code)
	}
	if res, _ := h.apiDo(host, "POST", "/host/output", `{"output_id":""}`); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty output id: %d", res.StatusCode)
	}

	// A provider failure listing players is a typed, recoverable error: the
	// live snapshot itself still works.
	h.ws.SetOutputPicker(OutputPicker{
		Name:    func() string { return "Web (Firefox on Linux)" },
		Current: func() string { return currentID },
		List: func(context.Context) ([]OutputOption, error) {
			return nil, errors.New("provider down")
		},
	})
	res, data = h.apiDo(host, "GET", "/host/outputs", "")
	if res.StatusCode != http.StatusBadGateway {
		t.Fatalf("listing failure: %d %s", res.StatusCode, data)
	}
	if got := decode[api.ErrorBody](t, data); got.Code != "outputs_unavailable" {
		t.Fatalf("code: %q", got.Code)
	}
	if state := h.hostState(host); !state.OutputReady && state.Output == "" {
		t.Fatalf("snapshot depends on the provider listing: %+v", state)
	}
}

// TestAPIHostStartGate: a configured provider with no selected player must not
// start a party; picking one first unblocks it.
func TestAPIHostStartGate(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	name := ""
	h.ws.SetOutputPicker(OutputPicker{
		Name:    func() string { return name },
		Current: func() string { return "" },
		List: func(context.Context) ([]OutputOption, error) {
			return []OutputOption{{ID: "p1", Name: "Kitchen"}}, nil
		},
		Select: func(_ context.Context, id string) (string, error) {
			if id != "p1" {
				return "", errors.New("unusable output")
			}
			name = "Kitchen"
			return name, nil
		},
	})
	host := h.host()

	inactive := h.hostState(host)
	if inactive.OutputReady || inactive.Output != "none selected" {
		t.Fatalf("no-output state: %+v", inactive)
	}
	res, data := h.apiDo(host, "POST", "/host/party", "")
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("start without output: %d %s", res.StatusCode, data)
	}
	if got := decode[api.ErrorBody](t, data); got.Code != "no_output" {
		t.Fatalf("code: %q", got.Code)
	}
	if _, err := h.store.Party(t.Context()); !errors.Is(err, party.ErrNoParty) {
		t.Fatalf("party created without an output: %v", err)
	}

	h.hostActionDo(host, "/host/output", `{"output_id":"p1"}`)
	started := h.hostActionDo(host, "/host/party", "")
	if !started.Active || !started.OutputReady || started.Output != "Kitchen" {
		t.Fatalf("after picking an output: %+v", started)
	}
}

// TestAPIHostStaleSkip is the race that matters: the operator's Skip names the
// attempt on screen, and a song change before the click must not consume the
// next song.
func TestAPIHostStaleSkip(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	ada := h.guest("Ada")
	for _, track := range []string{"f1", "f2", "f3"} {
		h.apiDo(ada, "POST", "/room/requests", `{"track_id":"`+track+`"}`)
	}
	h.hostActionDo(host, "/host/party", "")
	shown := h.hostActionDo(host, "/host/play", "")
	if shown.Now == nil {
		t.Fatalf("nothing playing: %+v", shown)
	}
	staleAttempt := shown.Now.PlayID

	// A natural end moves the queue while the host still shows the old song.
	p := h.party()
	if err := h.engine.Skip(t.Context(), p.ID, 0); err != nil {
		t.Fatal(err)
	}
	next := h.hostState(host)
	if next.Now == nil || next.Now.PlayID == staleAttempt || next.Now.Title != "Bohemian Rhapsody" {
		t.Fatalf("queue did not advance: %+v", next.Now)
	}

	// The stale Skip is refused, and nothing was consumed by the refusal.
	res, data := h.apiDo(host, "POST", "/host/skip", `{"play_id":"`+staleAttempt+`"}`)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("stale skip: %d %s", res.StatusCode, data)
	}
	if got := decode[api.ErrorBody](t, data); got.Code != "stale_attempt" {
		t.Fatalf("code: %q", got.Code)
	}
	after := h.hostState(host)
	if after.Now == nil || after.Now.PlayID != next.Now.PlayID || after.Now.EntryID != next.Now.EntryID {
		t.Fatalf("stale skip changed the song: %+v -> %+v", next.Now, after.Now)
	}
	if after.Now.Title != "Bohemian Rhapsody" {
		t.Fatalf("stale skip advanced past the next song: %+v", after.Now)
	}

	// A missing or malformed attempt is a bad request, never "whatever plays now".
	for _, body := range []string{"", `{}`, `{"play_id":""}`, `{"play_id":"0"}`, `{"play_id":"nope"}`} {
		res, data := h.apiDo(host, "POST", "/host/skip", body)
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("skip %q: %d %s", body, res.StatusCode, data)
		}
		if got := decode[api.ErrorBody](t, data); got.Code != "bad_request" {
			t.Fatalf("skip %q code: %q", body, got.Code)
		}
	}
	unchanged := h.hostState(host)
	if unchanged.Now == nil || unchanged.Now.PlayID != after.Now.PlayID {
		t.Fatalf("malformed skip changed the song: %+v -> %+v", after.Now, unchanged.Now)
	}

	// The attempt the host now sees is accepted and advances exactly once.
	skipped := h.hostActionDo(host, "/host/skip", `{"play_id":"`+unchanged.Now.PlayID+`"}`)
	if skipped.Now == nil || skipped.Now.Title != "Total Eclipse of the Heart" {
		t.Fatalf("skip: %+v", skipped.Now)
	}
}

// TestAPIHostRemove: the host removes a waiting request, a second removal is a
// stale conflict, and a guest or stranger never gets the capability.
func TestAPIHostRemove(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host, guest := h.host(), h.guest("Ada")
	h.apiDo(guest, "POST", "/room/requests", `{"track_id":"f1"}`)
	_, data := h.apiDo(guest, "POST", "/room/requests", `{"track_id":"f2"}`)
	waiting := decode[api.AddResponse](t, data)
	h.hostActionDo(host, "/host/party", "")
	h.hostActionDo(host, "/host/play", "")

	res, data := h.apiDo(host, "DELETE", "/host/requests/"+waiting.EntryID, "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("remove: %d %s", res.StatusCode, data)
	}
	removed := decode[api.HostState](t, data)
	if len(removed.Queue) != 1 {
		t.Fatalf("queue after remove: %+v", removed.Queue)
	}
	res, data = h.apiDo(host, "DELETE", "/host/requests/"+waiting.EntryID, "")
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("stale remove: %d %s", res.StatusCode, data)
	}
	if got := decode[api.ErrorBody](t, data); got.Code != "not_waiting" {
		t.Fatalf("code: %q", got.Code)
	}
	if res, _ := h.apiDo(guest, "DELETE", "/host/requests/"+waiting.EntryID, ""); res.StatusCode != http.StatusForbidden {
		t.Fatalf("guest removed a request: %d", res.StatusCode)
	}
	if res, _ := h.apiDo(host, "DELETE", "/host/requests/nope", ""); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed remove: %d", res.StatusCode)
	}
}

// TestAPIHostCrossRole: no host place is a 401, a guest place is a 403, and no
// party data leaks to either through the console endpoints.
func TestAPIHostCrossRole(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.host()
	guest := h.guest("Ada")
	h.apiDo(guest, "POST", "/room/requests", `{"track_id":"f1"}`)

	for _, c := range []*http.Client{h.client(), guest} {
		want := http.StatusUnauthorized
		if c == guest {
			want = http.StatusForbidden
		}
		for _, call := range []struct{ method, path, body string }{
			{"GET", "/host/state", ""},
			{"GET", "/host/outputs", ""},
			{"POST", "/host/party", ""},
			{"POST", "/host/output", `{"output_id":"p1"}`},
			{"POST", "/host/play", ""},
			{"POST", "/host/pause", ""},
			{"POST", "/host/skip", `{"play_id":"1"}`},
			{"POST", "/host/end", ""},
			{"DELETE", "/host/requests/1", ""},
		} {
			res, data := h.apiDo(c, call.method, call.path, call.body)
			if res.StatusCode != want {
				t.Fatalf("%s %s: %d %s (want %d)", call.method, call.path, res.StatusCode, data, want)
			}
			body := decode[api.ErrorBody](t, data)
			if body.Code == "" || body.Message == "" {
				t.Fatalf("%s %s body: %+v", call.method, call.path, body)
			}
		}
	}
}

// TestAPIHostEndFromAnotherHost: one host ends the party, the other host sees
// the no-party console at a newer revision while guest data is gone.
func TestAPIHostEndFromAnotherHost(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	first, second := h.host(), h.host()
	ada := h.guest("Ada")
	h.hostActionDo(first, "/host/party", "")
	h.apiDo(ada, "POST", "/room/requests", `{"track_id":"f1"}`)
	before := h.hostState(second)

	ended := h.hostActionDo(first, "/host/end", "")
	if ended.Active || ended.InviteURL != "" || ended.Now != nil || len(ended.Queue) != 0 {
		t.Fatalf("ended console: %+v", ended)
	}
	if decimalID(t, ended.Revision) < decimalID(t, before.Revision) {
		t.Fatalf("revision moved backwards: %s < %s", ended.Revision, before.Revision)
	}

	seen := h.hostState(second)
	if seen.Active || seen.InviteURL != "" || decimalID(t, seen.Revision) < decimalID(t, ended.Revision) {
		t.Fatalf("second host after end: %+v", seen)
	}
	if res, data := h.apiDo(ada, "GET", "/room/state", ""); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("guest room after end: %d %s", res.StatusCode, data)
	}

	// The same host may start a fresh party with a new invite.
	restarted := h.hostActionDo(second, "/host/party", "")
	if !restarted.Active || restarted.InviteURL == "" || restarted.InviteURL == before.InviteURL {
		t.Fatalf("restarted console: %+v", restarted)
	}
}

// TestAPIHostSSE: the host stream wakes the other host's console with a newer
// revision after a mutation, so two operators converge without a reload.
func TestAPIHostSSE(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	first, second := h.host(), h.host()
	before := h.hostState(second)

	stream := h.sse(second, "/api/v1/events?kind=host&since="+before.Revision)
	h.hostActionDo(first, "/host/party", "")
	event := stream.next(t)
	if event.Revision <= decimalID(t, before.Revision) {
		t.Fatalf("host stream revision %d did not pass %s", event.Revision, before.Revision)
	}
	converged := h.hostState(second)
	if converged.Revision != strconv.FormatInt(event.Revision, 10) || !converged.Active {
		t.Fatalf("pushed revision %d vs console %+v", event.Revision, converged)
	}
}

// raceTarget moves the queue the first time the console samples playback,
// standing in for a natural end landing between the queue read and the sample.
type raceTarget struct {
	*party.FakeTarget
	mu   sync.Mutex
	move func(context.Context)
}

// arm queues one move for the next sample, so the playback that starts the
// test is not the sample that races.
func (t *raceTarget) arm(move func(context.Context)) {
	t.mu.Lock()
	t.move = move
	t.mu.Unlock()
}

func (t *raceTarget) Snapshot(ctx context.Context, a party.Attempt) (party.Snapshot, bool) {
	t.mu.Lock()
	move := t.move
	t.move = nil
	t.mu.Unlock()
	if move != nil {
		move(ctx)
	}
	return t.FakeTarget.Snapshot(ctx, a)
}

// TestAPIHostInconsistentAttemptWindow: a sample taken across an attempt
// boundary is retried and never reported as the current song.
func TestAPIHostInconsistentAttemptWindow(t *testing.T) {
	t.Parallel()
	store, err := party.Open(t.TempDir() + "/web.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	fake := party.NewFakeTarget()
	t.Cleanup(fake.Close)
	target := &raceTarget{FakeTarget: fake}
	engine := party.NewEngine(store, target)
	ws, err := New(Config{PublicURL: testOrigin, HostSecret: "s3cret"}, store, engine, catalog.NewFake(), StaticFS())
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(ws.Handler())
	t.Cleanup(srv.Close)
	h := &harness{t: t, store: store, engine: engine, ws: ws, srv: srv}

	host, ada := h.host(), h.guest("Ada")
	h.apiDo(ada, "POST", "/room/requests", `{"track_id":"f1"}`)
	h.apiDo(ada, "POST", "/room/requests", `{"track_id":"f2"}`)
	h.hostActionDo(host, "/host/party", "")
	playing := h.hostActionDo(host, "/host/play", "")
	if playing.Now == nil {
		t.Fatalf("nothing playing: %+v", playing)
	}
	p := h.party()
	target.arm(func(ctx context.Context) {
		if err := engine.Skip(ctx, p.ID, 0); err != nil {
			t.Errorf("skip inside the sample: %v", err)
		}
	})

	state := h.hostState(host)
	if state.Now == nil {
		t.Fatalf("nothing current after the race: %+v", state)
	}
	current, err := store.Party(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if decimalID(t, state.Now.PlayID) != current.ActivePlay {
		t.Fatalf("console reported attempt %s, active is %d", state.Now.PlayID, current.ActivePlay)
	}
	if state.Now.Title != "Bohemian Rhapsody" {
		t.Fatalf("console called the old attempt current: %+v", state.Now)
	}
}
