package web

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"quackster/internal/lyrics"
	"quackster/internal/party"
	"quackster/internal/web/api"
)

// roomState reads the guest snapshot, failing the test on a non-200.
func (h *harness) roomState(c *http.Client) api.RoomState {
	h.t.Helper()
	res, data := h.apiDo(c, "GET", "/room/state", "")
	if res.StatusCode != http.StatusOK {
		h.t.Fatalf("room state: %d %s", res.StatusCode, data)
	}
	return decode[api.RoomState](h.t, data)
}

// revisionOf parses the decimal revision string the wire carries.
func revisionOf(t *testing.T, state api.RoomState) int64 {
	t.Helper()
	n, err := strconv.ParseInt(state.Revision, 10, 64)
	if err != nil {
		t.Fatalf("revision is not decimal: %q", state.Revision)
	}
	return n
}

func rowByEntryID(t *testing.T, state api.RoomState, entryID string) api.QueueEntry {
	t.Helper()
	for _, row := range state.Queue {
		if row.EntryID == entryID {
			return row
		}
	}
	t.Fatalf("queue lost entry %q: %+v", entryID, state.Queue)
	return api.QueueEntry{}
}

// TestAPIRoomStateShape pins the wire shape the generated TypeScript mirrors and
// the empty values a guest room relies on: an empty queue and no song are still
// an array and null, never omitted.
func TestAPIRoomStateShape(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ada := h.guest("Ada")

	_, data := h.apiDo(ada, "GET", "/room/state", "")
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		t.Fatalf("decode %s: %v", data, err)
	}
	for _, want := range []string{"revision", "name", "state", "boost_spent", "now", "queue", "missing_lyrics"} {
		if _, ok := keys[want]; !ok {
			t.Fatalf("room state lost %q: %s", want, data)
		}
	}
	if string(keys["revision"])[0] != '"' {
		t.Fatalf("revision is not a decimal string: %s", keys["revision"])
	}
	if string(keys["now"]) != "null" || string(keys["queue"]) != "[]" || string(keys["missing_lyrics"]) != "[]" {
		t.Fatalf("empty room is not null/empty arrays: %s", data)
	}

	h.apiDo(ada, "POST", "/room/requests", `{"track_id":"f1"}`)
	state := h.roomState(ada)
	if len(state.Queue) != 1 {
		t.Fatalf("queue: %+v", state.Queue)
	}
	if state.Name != "Ada" || state.State != party.StateIdle || state.BoostSpent {
		t.Fatalf("guest state: %+v", state)
	}
	if got := state.Queue[0]; got.EntryID == "" || got.Title != "Dancing Queen" || got.Guest != "Ada" {
		t.Fatalf("queue row: %+v", got)
	}
	if _, err := strconv.ParseInt(state.Queue[0].EntryID, 10, 64); err != nil {
		t.Fatalf("entry id is not decimal: %q", state.Queue[0].EntryID)
	}
}

// TestAPIRoomStateIsPerGuest: two guests read the same ordered queue, but the
// boost capability is decided by Go per guest and missing lyrics name only the
// caller's own songs.
func TestAPIRoomStateIsPerGuest(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ada, bob := h.guest("Ada"), h.guest("Bob")

	_, data := h.apiDo(ada, "POST", "/room/requests", `{"track_id":"f1"}`)
	adaEntry := decode[api.AddResponse](t, data)
	_, data = h.apiDo(bob, "POST", "/room/requests", `{"track_id":"f2"}`)
	bobEntry := decode[api.AddResponse](t, data)

	// Neither song has lyrics, and the nag may only name its own.
	p := h.party()
	for _, id := range []string{adaEntry.EntryID, bobEntry.EntryID} {
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.store.AttachLyrics(t.Context(), p.ID, n, lyrics.NotFound, "", ""); err != nil {
			t.Fatal(err)
		}
	}

	adaState := h.roomState(ada)
	bobState := h.roomState(bob)
	if len(adaState.Queue) != 2 || len(bobState.Queue) != 2 {
		t.Fatalf("queues: %+v %+v", adaState.Queue, bobState.Queue)
	}
	// The order is Go's, and both guests see the same one.
	if adaState.Queue[0].EntryID != adaEntry.EntryID || adaState.Queue[1].EntryID != bobEntry.EntryID {
		t.Fatalf("order: %+v", adaState.Queue)
	}
	if bobState.Queue[0].EntryID != adaState.Queue[0].EntryID {
		t.Fatalf("two guests disagree on order: %+v %+v", adaState.Queue, bobState.Queue)
	}
	if row := rowByEntryID(t, adaState, adaEntry.EntryID); !row.Mine || !row.CanBoost {
		t.Fatalf("own waiting row: %+v", row)
	}
	if row := rowByEntryID(t, adaState, bobEntry.EntryID); row.Mine || row.CanBoost {
		t.Fatalf("other guest's row leaks a capability: %+v", row)
	}
	if row := rowByEntryID(t, bobState, bobEntry.EntryID); !row.Mine || !row.CanBoost {
		t.Fatalf("bob's own row: %+v", row)
	}
	if len(adaState.MissingLyrics) != 1 || adaState.MissingLyrics[0] != adaEntry.EntryID {
		t.Fatalf("ada missing lyrics: %+v", adaState.MissingLyrics)
	}
	if len(bobState.MissingLyrics) != 1 || bobState.MissingLyrics[0] != bobEntry.EntryID {
		t.Fatalf("bob missing lyrics: %+v", bobState.MissingLyrics)
	}
}

// TestAPIRoomBoost moves an own request once, returns the refreshed snapshot and
// keeps another guest's request and a second boost refusals.
func TestAPIRoomBoost(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ada, bob := h.guest("Ada"), h.guest("Bob")

	_, data := h.apiDo(ada, "POST", "/room/requests", `{"track_id":"f1"}`)
	first := decode[api.AddResponse](t, data)
	_, data = h.apiDo(bob, "POST", "/room/requests", `{"track_id":"f2"}`)
	bobEntry := decode[api.AddResponse](t, data)

	before := h.roomState(ada)

	// Bob cannot spend Ada's boost, and a malformed or unknown id is a typed refusal.
	if res, data := h.apiDo(bob, "POST", "/room/requests/"+first.EntryID+"/boost", ""); res.StatusCode != http.StatusForbidden {
		t.Fatalf("boost another guest's song: %d %s", res.StatusCode, data)
	} else if got := decode[api.ErrorBody](t, data); got.Code != "not_your_entry" {
		t.Fatalf("code: %q", got.Code)
	}
	if res, data := h.apiDo(ada, "POST", "/room/requests/notanid/boost", ""); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed id: %d %s", res.StatusCode, data)
	}
	if res, data := h.apiDo(ada, "POST", "/room/requests/999999/boost", ""); res.StatusCode != http.StatusConflict {
		t.Fatalf("unknown id: %d %s", res.StatusCode, data)
	} else if got := decode[api.ErrorBody](t, data); got.Code != "not_waiting" {
		t.Fatalf("code: %q", got.Code)
	}

	// A boost returns the snapshot the acting page then shows, with the boosted
	// row first among the waiting ones in Go's order.
	res, data := h.apiDo(ada, "POST", "/room/requests/"+first.EntryID+"/boost", "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("boost: %d %s", res.StatusCode, data)
	}
	boosted := decode[api.RoomState](t, data)
	if revisionOf(t, boosted) < revisionOf(t, before) {
		t.Fatalf("boost revision went backwards: %s < %s", boosted.Revision, before.Revision)
	}
	if !boosted.BoostSpent {
		t.Fatalf("boost not recorded as spent: %+v", boosted)
	}
	if boosted.Queue[0].EntryID != first.EntryID || !boosted.Queue[0].Boosted {
		t.Fatalf("boosted row is not first: %+v", boosted.Queue)
	}
	if row := rowByEntryID(t, boosted, first.EntryID); row.CanBoost {
		t.Fatalf("spent boost still offered: %+v", row)
	}
	if row := rowByEntryID(t, boosted, bobEntry.EntryID); row.CanBoost {
		t.Fatalf("other guest's row gained a capability: %+v", row)
	}

	// The store spends one boost per party: a second boost on another own song
	// is a stable conflict, not a silent no-op.
	_, data = h.apiDo(ada, "POST", "/room/requests", `{"track_id":"f3"}`)
	second := decode[api.AddResponse](t, data)
	res, data = h.apiDo(ada, "POST", "/room/requests/"+second.EntryID+"/boost", "")
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("second boost: %d %s", res.StatusCode, data)
	}
	if got := decode[api.ErrorBody](t, data); got.Code != "boost_spent" {
		t.Fatalf("code: %q", got.Code)
	}
}

// TestAPIRoomNowPlaying reports the current attempt with opaque ids and the
// playback sample, so the status card follows play and pause.
func TestAPIRoomNowPlaying(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ada := h.guest("Ada")
	_, data := h.apiDo(ada, "POST", "/room/requests", `{"track_id":"f1"}`)
	added := decode[api.AddResponse](t, data)
	p := h.party()
	if err := h.engine.Resume(t.Context(), p.ID); err != nil {
		t.Fatal(err)
	}

	state := h.roomState(ada)
	if state.Now == nil {
		t.Fatalf("nothing playing: %+v", state)
	}
	now := *state.Now
	playing, _ := strconv.ParseInt(now.PlayID, 10, 64)
	nowParty, err := h.store.Party(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if playing != nowParty.ActivePlay {
		t.Fatalf("play id %q is not the active attempt %d", now.PlayID, nowParty.ActivePlay)
	}
	if now.EntryID != added.EntryID || now.Title != "Dancing Queen" || now.Requester != "Ada" {
		t.Fatalf("now playing: %+v", now)
	}
	if !now.Playing || now.Position < 0 {
		t.Fatalf("sample: %+v", now)
	}
	if row := rowByEntryID(t, state, added.EntryID); row.State != party.EntryCurrent || row.CanBoost {
		t.Fatalf("current row: %+v", row)
	}

	if err := h.engine.Pause(t.Context(), p.ID); err != nil {
		t.Fatal(err)
	}
	paused := h.roomState(ada)
	if paused.Now == nil || paused.Now.PlayID != now.PlayID || paused.Now.Playing {
		t.Fatalf("paused sample: %+v", paused.Now)
	}
	if paused.State != party.StatePaused {
		t.Fatalf("party state: %q", paused.State)
	}
}

// TestAPIRoomEndedParty: ending a party deletes its guest sessions, so both the
// read and the boost are the same "no guest place" refusal the room shows as an
// ended party instead of a transient failure.
func TestAPIRoomEndedParty(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ada := h.guest("Ada")
	p := h.party()
	if err := h.store.EndParty(t.Context(), p.ID); err != nil {
		t.Fatal(err)
	}

	for _, call := range []struct{ method, path, body string }{
		{"GET", "/room/state", ""},
		{"POST", "/room/requests/1/boost", ""},
	} {
		res, data := h.apiDo(ada, call.method, call.path, call.body)
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s %s: %d %s", call.method, call.path, res.StatusCode, data)
		}
		if got := decode[api.ErrorBody](t, data); got.Code != "unauthenticated" {
			t.Fatalf("%s %s code: %q", call.method, call.path, got.Code)
		}
	}
}

// TestAPIRoomNeedsGuest is the stranger and host-only case: neither has a guest
// place, so no party data leaves the server.
func TestAPIRoomNeedsGuest(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.guest("Ada")

	for _, c := range []*http.Client{h.client(), h.host()} {
		res, data := h.apiDo(c, "GET", "/room/state", "")
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("room state: %d %s", res.StatusCode, data)
		}
		if got := decode[api.ErrorBody](t, data); got.Code != "unauthenticated" {
			t.Fatalf("code: %q", got.Code)
		}
	}
}
