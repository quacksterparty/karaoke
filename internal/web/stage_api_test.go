package web

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"quackster/internal/lyrics"
	"quackster/internal/web/api"
)

// stageStateOf reads the API stage snapshot and fails the test on a refusal.
func (h *harness) stageStateOf(c *http.Client, query string) api.StageState {
	h.t.Helper()
	res, data := h.apiDo(c, "GET", "/stage/state"+query, "")
	if res.StatusCode != http.StatusOK {
		h.t.Fatalf("stage state: %d %s", res.StatusCode, data)
	}
	return decode[api.StageState](h.t, data)
}

// TestAPIStageNeedsHost: the display is private. A stranger and a guest are told
// apart, and neither ever sees party data.
func TestAPIStageNeedsHost(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	guest := h.guest("Ada")

	res, data := h.apiDo(h.client(), "GET", "/stage/state", "")
	if res.StatusCode != http.StatusUnauthorized || !json.Valid(data) {
		t.Fatalf("stranger stage: %d %s", res.StatusCode, data)
	}
	if got := decode[api.ErrorBody](t, data).Code; got != "unauthenticated" {
		t.Fatalf("stranger code: %q", got)
	}
	res, data = h.apiDo(guest, "GET", "/stage/state", "")
	if res.StatusCode != http.StatusForbidden || !json.Valid(data) {
		t.Fatalf("guest stage: %d %s", res.StatusCode, data)
	}
	if got := decode[api.ErrorBody](t, data).Code; got != "forbidden" {
		t.Fatalf("guest code: %q", got)
	}
	res, data = h.apiDo(guest, "POST", "/stage/qr", `{"x":10,"y":10,"size":150}`)
	if res.StatusCode != http.StatusForbidden || !json.Valid(data) {
		t.Fatalf("guest qr: %d %s", res.StatusCode, data)
	}
}

// TestAPIStageWireShape pins the contract the generated TypeScript mirrors: the
// revisions and the attempt id are decimal strings, an empty queue is an array
// and each nullable part is explicit.
func TestAPIStageWireShape(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()

	res, data := h.apiDo(host, "GET", "/stage/state", "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("stage state: %d %s", res.StatusCode, data)
	}
	if got := res.Header.Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("content type: %q", got)
	}
	if got := res.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("private stage response cacheable: %q", got)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"revision", "play_id", "state", "playing", "position", "sampled_at", "output",
		"qr", "qr_x", "qr_y", "qr_size", "idle", "track", "lyrics_revision", "manual",
		"cursor", "cursor_revision", "queue",
	} {
		if _, ok := keys[want]; !ok {
			t.Fatalf("stage state lost %q: %s", want, data)
		}
	}
	for _, decimal := range []string{"revision", "play_id", "lyrics_revision", "cursor_revision"} {
		var s string
		if err := json.Unmarshal(keys[decimal], &s); err != nil {
			t.Fatalf("%s is not a string: %s", decimal, keys[decimal])
		}
		if _, err := strconv.ParseInt(s, 10, 64); err != nil {
			t.Fatalf("%s is not decimal: %q", decimal, s)
		}
	}
	if string(keys["queue"]) != "[]" {
		t.Fatalf("empty queue is not an array: %s", keys["queue"])
	}
	if string(keys["track"]) != "null" {
		t.Fatalf("no song is not null: %s", keys["track"])
	}

	// A started party with nothing playing is the join screen, not a song.
	h.party()
	idle := h.stageStateOf(host, "")
	if idle.State != "idle" || idle.Idle == nil {
		t.Fatalf("idle stage: %+v", idle)
	}
	if idle.Idle.JoinURL == "" || idle.Idle.QR == "" {
		t.Fatalf("idle invite missing: %+v", idle.Idle)
	}
	if idle.PlayID != "0" || idle.LyricsRevision != "0" {
		t.Fatalf("idle revisions: %q %q", idle.PlayID, idle.LyricsRevision)
	}
}

// TestAPIStagePlaying: the playing display carries the song, the queue order and
// the host's saved invite placement, all from one read.
func TestAPIStagePlaying(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	ada := h.guest("Ada")
	entry := h.lyricsTestEntry(ada)

	state := h.stageStateOf(host, "")
	if state.Track == nil || state.Track.Title != "Total Eclipse of the Heart" || state.Track.Requester != "Ada" {
		t.Fatalf("track: %+v", state.Track)
	}
	if state.PlayID != "1" || state.LyricsRevision != strconv.FormatInt(entry.LyricRev, 10) {
		t.Fatalf("ids: play %q lyrics %q", state.PlayID, state.LyricsRevision)
	}
	if len(state.Queue) != 1 || !state.Queue[0].Current || state.Queue[0].Position != 0 {
		t.Fatalf("queue: %+v", state.Queue)
	}
	if state.QR == "" || state.QRX != -1 || state.QRSize != -1 {
		t.Fatalf("invite qr: %+v", state)
	}
	if state.Lyrics == nil || state.Lyrics.Status != lyrics.LookingUp {
		t.Fatalf("lyrics: %+v", state.Lyrics)
	}
}

// TestAPIStageLyricsFollowTheAttempt: unchanged lyrics of the shown attempt are
// omitted, but a read naming another attempt always gets its own payload even
// when both songs carry the same lyric revision.
func TestAPIStageLyricsFollowTheAttempt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	ada := h.guest("Ada")
	h.lyricsTestEntry(ada)

	first := h.stageStateOf(host, "")
	if first.Lyrics == nil {
		t.Fatal("first read has no lyrics")
	}
	since := "?since=" + first.LyricsRevision + "&play=" + first.PlayID
	if again := h.stageStateOf(host, since); again.Lyrics != nil {
		t.Fatalf("unchanged lyrics resent: %+v", again.Lyrics)
	}
	// Same lyric revision, another attempt: the previous song's lines must not
	// be assumed to belong to this one.
	other := h.stageStateOf(host, "?since="+first.LyricsRevision+"&play=0")
	if other.Lyrics == nil || other.Lyrics.Status != lyrics.LookingUp {
		t.Fatalf("other attempt got no lyrics: %+v", other.Lyrics)
	}
	// Without both parameters the snapshot is complete.
	if unknown := h.stageStateOf(host, "?since="+first.LyricsRevision); unknown.Lyrics == nil {
		t.Fatal("a read without the attempt id omitted the lyrics")
	}
}

// TestAPIStageQRSaves: the host's placement is validated and stored once, then
// visible in the next snapshot.
func TestAPIStageQRSaves(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	ada := h.guest("Ada")
	h.lyricsTestEntry(ada)

	for _, body := range []string{`{"x":10,"y":10,"size":10}`, `{"x":-1,"y":10,"size":150}`, `{"x":10}`, `not json`} {
		res, data := h.apiDo(host, "POST", "/stage/qr", body)
		if res.StatusCode != http.StatusBadRequest || !json.Valid(data) {
			t.Fatalf("bad qr %s: %d %s", body, res.StatusCode, data)
		}
	}
	res, data := h.apiDo(host, "POST", "/stage/qr", `{"x":40,"y":50,"size":180}`)
	if res.StatusCode != http.StatusNoContent || len(data) != 0 {
		t.Fatalf("save qr: %d %s", res.StatusCode, data)
	}
	state := h.stageStateOf(host, "")
	if state.QRX != 40 || state.QRY != 50 || state.QRSize != 180 {
		t.Fatalf("saved qr: %+v", state)
	}
}
