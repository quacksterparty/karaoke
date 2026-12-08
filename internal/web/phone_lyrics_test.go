package web

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"quackster/internal/lyrics"
	"quackster/internal/web/api"
)

// TestAPILyricsPasteNamesTheEntry covers the paste write through the JSON
// contract: the requester fixes their own waiting song, another guest is
// refused, the host may paste for anybody, and a song that moved on is a typed
// conflict instead of a write to whatever is current.
func TestAPILyricsPasteNamesTheEntry(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ada, bob := h.guest("Ada"), h.guest("Bob")
	host := h.host()

	_, data := h.apiDo(ada, "POST", "/room/requests", `{"track_id":"f1"}`)
	current := decode[api.AddResponse](t, data)
	_, data = h.apiDo(ada, "POST", "/room/requests", `{"track_id":"f4"}`)
	waiting := decode[api.AddResponse](t, data)
	play := `{"entry_id":"` + waiting.EntryID + `","text":"hold on\nstay alive\n"}`
	p := h.party()
	if err := h.engine.Resume(t.Context(), p.ID); err != nil {
		t.Fatal(err)
	}

	// The named waiting entry changes, not the current song.
	res, body := h.apiDo(ada, "POST", "/lyrics/paste", play)
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("paste: %d %s", res.StatusCode, body)
	}
	if len(body) != 0 {
		t.Fatalf("204 carried a body: %s", body)
	}
	state := h.roomState(ada)
	if row := rowByEntryID(t, state, waiting.EntryID); row.Lyrics != "plain" || !row.CanPaste {
		t.Fatalf("own pasted row: %+v", row)
	}
	if row := rowByEntryID(t, state, current.EntryID); row.Lyrics == "plain" {
		t.Fatalf("the wrong entry was pasted: %+v", row)
	}
	if state.Now == nil || state.Now.Lyrics.Status == lyrics.PlainOnly {
		t.Fatalf("the playing song gained the queued paste: %+v", state.Now)
	}

	// The lyric badge is public; the paste affordance is not.
	bobState := h.roomState(bob)
	if row := rowByEntryID(t, bobState, waiting.EntryID); row.Lyrics != "plain" || row.CanPaste {
		t.Fatalf("another guest's row: %+v", row)
	}
	res, body = h.apiDo(bob, "POST", "/lyrics/paste", play)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("another guest pasted: %d %s", res.StatusCode, body)
	}
	if got := decode[api.ErrorBody](t, body); got.Code != "not_your_entry" {
		t.Fatalf("code: %q", got.Code)
	}

	// The host may paste for a guest's song.
	res, body = h.apiDo(host, "POST", "/lyrics/paste", `{"entry_id":"`+waiting.EntryID+`","text":"one\ntwo"}`)
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("host paste: %d %s", res.StatusCode, body)
	}

	// Unknown, malformed and invalid pastes are distinct refusals.
	for _, call := range []struct {
		name, body string
		status     int
		code       string
	}{
		{"unknown entry", `{"entry_id":"9999","text":"one\ntwo"}`, http.StatusConflict, "entry_gone"},
		{"malformed entry", `{"entry_id":"x","text":"one\ntwo"}`, http.StatusBadRequest, "bad_request"},
		{"empty text", `{"entry_id":"` + waiting.EntryID + `","text":"  \n\t"}`, http.StatusBadRequest, "invalid_lyrics"},
		{"too many lines", `{"entry_id":"` + waiting.EntryID + `","text":"` + strings.Repeat("x\\n", 501) + `"}`, http.StatusBadRequest, "invalid_lyrics"},
		{"unknown field", `{"entry_id":"` + waiting.EntryID + `","text":"x","entry":1}`, http.StatusBadRequest, "bad_request"},
	} {
		res, body := h.apiDo(ada, "POST", "/lyrics/paste", call.body)
		if res.StatusCode != call.status {
			t.Fatalf("%s: %d %s", call.name, res.StatusCode, body)
		}
		if got := decode[api.ErrorBody](t, body); got.Code != call.code {
			t.Fatalf("%s code: %q", call.name, got.Code)
		}
	}

	// A request the host dropped while the dialog was open never writes.
	entryID, err := strconv.ParseInt(waiting.EntryID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.Remove(t.Context(), p.ID, entryID, 0, true); err != nil {
		t.Fatal(err)
	}
	if res, body := h.apiDo(ada, "POST", "/lyrics/paste", play); res.StatusCode != http.StatusConflict {
		t.Fatalf("paste for a removed entry: %d %s", res.StatusCode, body)
	}

	// Without any place in the party nothing is written.
	res, body = h.apiDo(h.client(), "POST", "/lyrics/paste", play)
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("stranger paste: %d %s", res.StatusCode, body)
	}
	if got := decode[api.ErrorBody](t, body); got.Code != "unauthenticated" {
		t.Fatalf("code: %q", got.Code)
	}
}

// TestAPILyricLineNeedsTheShownAttempt: the manual cursor moves for the
// requester or host, only with plain lines and the attempt on screen, and
// another guest changes nothing.
func TestAPILyricLineNeedsTheShownAttempt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	ada, bob := h.guest("Ada"), h.guest("Bob")
	entry := h.lyricsTestEntry(ada)
	p := h.party()
	playID := strconv.FormatInt(h.partyPlayID(t), 10)
	body := func(dir int) string {
		return `{"play_id":"` + playID + `","direction":` + strconv.Itoa(dir) + `}`
	}

	// A timed song has no manual lines to step.
	if ok, err := h.store.AttachLyrics(t.Context(), p.ID, entry.ID, lyrics.Timed, `{"status":"timed","lines":[]}`, ""); err != nil || !ok {
		t.Fatalf("attach timed: %v %v", ok, err)
	}
	res, data := h.apiDo(ada, "POST", "/lyrics/line", body(1))
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("timed line step: %d %s", res.StatusCode, data)
	}
	if got := decode[api.ErrorBody](t, data); got.Code != "not_manual" {
		t.Fatalf("code: %q", got.Code)
	}

	// The requester's paste makes the lines manual and the shown attempt moves.
	h.pastePlain(t, ada, entry.ID, "one\ntwo\nthree")
	res, data = h.apiDo(ada, "POST", "/lyrics/line", body(1))
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("next line: %d %s", res.StatusCode, data)
	}
	if len(data) != 0 {
		t.Fatalf("204 carried a body: %s", data)
	}
	if line := h.lyricLine(); line != 1 {
		t.Fatalf("cursor = %d, want 1", line)
	}

	// Another guest reads along but cannot drive, and the refusal writes nothing.
	res, data = h.apiDo(bob, "POST", "/lyrics/line", body(1))
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("other guest stepped the line: %d %s", res.StatusCode, data)
	}
	if line := h.lyricLine(); line != 1 {
		t.Fatalf("refusal moved the cursor to %d", line)
	}

	// The host may drive any song.
	res, data = h.apiDo(host, "POST", "/lyrics/line", body(-1))
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("host previous line: %d %s", res.StatusCode, data)
	}
	if line := h.lyricLine(); line != 0 {
		t.Fatalf("cursor after previous = %d", line)
	}

	// An attempt from another song is a conflict and does not step this one.
	stale := `{"play_id":"` + strconv.FormatInt(h.partyPlayID(t)+99, 10) + `","direction":1}`
	res, data = h.apiDo(ada, "POST", "/lyrics/line", stale)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("stale attempt: %d %s", res.StatusCode, data)
	}
	if got := decode[api.ErrorBody](t, data); got.Code != "stale_attempt" {
		t.Fatalf("code: %q", got.Code)
	}
	if line := h.lyricLine(); line != 0 {
		t.Fatalf("stale attempt moved the cursor to %d", line)
	}

	for _, bad := range []string{
		`{"play_id":"` + playID + `","direction":2}`,
		`{"play_id":"0","direction":1}`,
		`{"play_id":"x","direction":1}`,
		`{"direction":1}`,
		`{"play_id":"` + playID + `"}`,
	} {
		if res, data := h.apiDo(ada, "POST", "/lyrics/line", bad); res.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", bad, res.StatusCode, data)
		}
	}
	if res, data := h.apiDo(h.client(), "POST", "/lyrics/line", body(1)); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("stranger line: %d %s", res.StatusCode, data)
	}
}

// TestAPILyricLineAfterTheLastSong: a line press still in flight when the
// last song leaves is a stale attempt, not a lost place or an ownership denial.
func TestAPILyricLineAfterTheLastSong(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	ada := h.guest("Ada")
	entry := h.lyricsTestEntry(ada)
	h.pastePlain(t, ada, entry.ID, "one\ntwo\nthree")
	stale := strconv.FormatInt(h.partyPlayID(t), 10)
	body := `{"play_id":"` + stale + `","direction":1}`

	p := h.party()
	if err := h.engine.Skip(t.Context(), p.ID, h.partyPlayID(t)); err != nil {
		t.Fatalf("skip: %v", err)
	}
	if now := h.roomState(ada).Now; now != nil {
		t.Fatalf("the queue did not empty: %+v", now)
	}

	// The host's pending Next line lands after the song is gone.
	res, data := h.apiDo(host, "POST", "/lyrics/line", body)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("host line after the last song: %d %s", res.StatusCode, data)
	}
	if got := decode[api.ErrorBody](t, data); got.Code != "stale_attempt" {
		t.Fatalf("code: %q", got.Code)
	}

	// A requester's own stale press is answered the same way, and writes nothing.
	if res, data := h.apiDo(ada, "POST", "/lyrics/line", body); res.StatusCode != http.StatusConflict {
		t.Fatalf("requester line after the last song: %d %s", res.StatusCode, data)
	}
	if line := h.lyricLine(); line != 0 {
		t.Fatalf("refusal moved the cursor to %d", line)
	}
}

// TestAPIManualLinesFromProvider: a provider's plain lyrics have no pasted text
// row, and they still project and step through the same API as a paste.
func TestAPIManualLinesFromProvider(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ada := h.guest("Ada")
	entry := h.lyricsTestEntry(ada)
	p := h.party()
	payload := `{"status":"plain_only","plain":"one\ntwo\nthree"}`
	if ok, err := h.store.AttachLyrics(t.Context(), p.ID, entry.ID, lyrics.PlainOnly, payload, "provider"); err != nil || !ok {
		t.Fatalf("attach plain: %v %v", ok, err)
	}

	now := *h.roomState(ada).Now
	if now.Lyrics.Status != lyrics.PlainOnly || len(now.Lyrics.Plain) != 3 || now.Lyrics.Credit != "provider" {
		t.Fatalf("provider plain lyrics: %+v", now.Lyrics)
	}
	playID := strconv.FormatInt(h.partyPlayID(t), 10)
	if res, data := h.apiDo(ada, "POST", "/lyrics/line", `{"play_id":"`+playID+`","direction":1}`); res.StatusCode != http.StatusNoContent {
		t.Fatalf("step provider plain: %d %s", res.StatusCode, data)
	}
	if got := h.roomState(ada).Now.Lyrics; got.Cursor != 1 {
		t.Fatalf("cursor: %+v", got)
	}
}

// TestAPINowPlayingLookingUp is the fresh song: a running lookup is its own
// state, not an empty manual song and not a prompt to paste.
func TestAPINowPlayingLookingUp(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ada := h.guest("Ada")
	h.lyricsTestEntry(ada)

	got := h.roomState(ada).Now.Lyrics
	if got.Status != lyrics.LookingUp || !got.CanEdit {
		t.Fatalf("looking up: %+v", got)
	}
	if len(got.Lines) != 0 || len(got.Plain) != 0 {
		t.Fatalf("running lookup carried lines: %+v", got)
	}
}

// TestAPINowPlayingLyricMode attaches one finished lookup per test and checks
// the mode the phone receives. A lookup may only land once, so each mode gets
// its own party.
func TestAPINowPlayingLyricMode(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{lyrics.Instrumental, lyrics.NotFound, lyrics.LookupFailed} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			ada := h.guest("Ada")
			entry := h.lyricsTestEntry(ada)
			p := h.party()
			if ok, err := h.store.AttachLyrics(t.Context(), p.ID, entry.ID, mode, "", ""); err != nil || !ok {
				t.Fatalf("attach %s: %v %v", mode, ok, err)
			}
			got := h.roomState(ada).Now.Lyrics
			if got.Status != mode {
				t.Fatalf("status %q shown as %q", mode, got.Status)
			}
			if len(got.Lines) != 0 || len(got.Plain) != 0 {
				t.Fatalf("%s carried lines: %+v", mode, got)
			}
		})
	}
}

// TestAPINowPlayingLyrics projects the same current attempt to both roles: the
// mode, lines and credit are public, the edit capability is not, and a later
// attempt carries its own song's lyrics rather than the previous one's.
func TestAPINowPlayingLyrics(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	ada, bob := h.guest("Ada"), h.guest("Bob")
	entry := h.lyricsTestEntry(ada)
	p := h.party()

	timed := `{"status":"timed","lines":[{"start":8,"end":13,"text":"first timed line"},{"start":13,"end":16,"text":"second timed line"}],"credit":"lrclib"}`
	if ok, err := h.store.AttachLyrics(t.Context(), p.ID, entry.ID, lyrics.Timed, timed, "lrclib"); err != nil || !ok {
		t.Fatalf("attach timed: %v %v", ok, err)
	}

	now := *h.roomState(ada).Now
	if now.Lyrics.Status != lyrics.Timed || !now.Lyrics.CanEdit {
		t.Fatalf("requester lyrics: %+v", now.Lyrics)
	}
	if len(now.Lyrics.Lines) != 2 || now.Lyrics.Lines[0].Start != 8 || now.Lyrics.Lines[0].Text != "first timed line" {
		t.Fatalf("timed lines: %+v", now.Lyrics.Lines)
	}
	if now.Lyrics.Plain == nil || len(now.Lyrics.Plain) != 0 {
		t.Fatalf("timed song reported manual lines: %+v", now.Lyrics.Plain)
	}
	if now.Lyrics.Credit != "lrclib" {
		t.Fatalf("credit: %q", now.Lyrics.Credit)
	}

	// Another guest reads the same public lyrics without the controls.
	bobNow := h.roomState(bob).Now
	if bobNow == nil || bobNow.Lyrics.Status != lyrics.Timed || bobNow.Lyrics.CanEdit {
		t.Fatalf("other guest lyrics: %+v", bobNow)
	}
	if len(bobNow.Lyrics.Lines) != 2 {
		t.Fatalf("other guest lost the public lines: %+v", bobNow.Lyrics)
	}
	if hostNow := h.hostState(host).Now; hostNow == nil || !hostNow.Lyrics.CanEdit {
		t.Fatalf("host lyrics: %+v", hostNow)
	}

	// A paste replaces the attempt's mode with manual lines, and the host's
	// advance is visible to every phone at the same cursor.
	h.pastePlain(t, ada, entry.ID, "one\ntwo\nthree")
	playID := strconv.FormatInt(h.partyPlayID(t), 10)
	res, data := h.apiDo(host, "POST", "/lyrics/line", `{"play_id":"`+playID+`","direction":1}`)
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("advance: %d %s", res.StatusCode, data)
	}
	for _, c := range []*http.Client{ada, bob, host} {
		got := h.roomOrHostNow(t, c).Lyrics
		if got.Status != lyrics.PlainOnly || got.Cursor != 1 || len(got.Plain) != 3 {
			t.Fatalf("manual lyrics: %+v", got)
		}
		if got.Lines == nil || len(got.Lines) != 0 {
			t.Fatalf("manual song reported timed lines: %+v", got.Lines)
		}
	}

	// A later attempt shows its own song's lyrics and rights, not the one that
	// just played.
	if _, body := h.apiDo(bob, "POST", "/room/requests", `{"track_id":"f5"}`); len(body) == 0 {
		t.Fatal("second request failed")
	}
	if err := h.engine.Skip(t.Context(), p.ID, h.partyPlayID(t)); err != nil {
		t.Fatalf("skip: %v", err)
	}
	second, err := h.store.CurrentEntry(t.Context(), p.ID)
	if err != nil || second == nil || second.Title != "Take On Me" {
		t.Fatalf("next entry: %+v %v", second, err)
	}
	if ok, err := h.store.AttachLyrics(t.Context(), p.ID, second.ID, lyrics.NotFound, `{"status":"not_found"}`, ""); err != nil || !ok {
		t.Fatalf("attach next: %v %v", ok, err)
	}
	moved := h.roomState(ada)
	if moved.Now == nil || moved.Now.Title != "Take On Me" || moved.Now.PlayID == now.PlayID {
		t.Fatalf("attempt did not move: %+v", moved.Now)
	}
	if moved.Now.Lyrics.Status != lyrics.NotFound || moved.Now.Lyrics.CanEdit {
		t.Fatalf("new attempt leaked the old song's lyrics or rights: %+v", moved.Now.Lyrics)
	}
	if movedNow := h.roomState(bob).Now; movedNow == nil || !movedNow.Lyrics.CanEdit {
		t.Fatalf("bob's own attempt: %+v", movedNow)
	}
}

// TestAPILyricsNeedAParty keeps a signed-in host without a party distinct from
// a stranger: one may start a party, the other may not be here at all.
func TestAPILyricsNeedAParty(t *testing.T) {
	t.Parallel()
	h := newHarness(t)

	res, data := h.apiDo(h.host(), "POST", "/lyrics/paste", `{"entry_id":"1","text":"x"}`)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("host without a party: %d %s", res.StatusCode, data)
	}
	if got := decode[api.ErrorBody](t, data); got.Code != "no_party" {
		t.Fatalf("code: %q", got.Code)
	}
	if res, data := h.apiDo(h.host(), "POST", "/lyrics/line", `{"play_id":"1","direction":1}`); res.StatusCode != http.StatusConflict {
		t.Fatalf("line without a party: %d %s", res.StatusCode, data)
	}
	res, data = h.apiDo(h.client(), "POST", "/lyrics/line", `{"play_id":"1","direction":1}`)
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("stranger line: %d %s", res.StatusCode, data)
	}
	if got := decode[api.ErrorBody](t, data); got.Code != "unauthenticated" {
		t.Fatalf("code: %q", got.Code)
	}
}

// partyPlayID reads the active attempt straight from the party row.
func (h *harness) partyPlayID(t *testing.T) int64 {
	t.Helper()
	p, err := h.store.Party(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return p.ActivePlay
}

// pastePlain writes plain lines for an entry through the API, as the browser does.
func (h *harness) pastePlain(t *testing.T, c *http.Client, entryID int64, text string) {
	t.Helper()
	body := `{"entry_id":"` + strconv.FormatInt(entryID, 10) + `","text":` + strconv.Quote(text) + `}`
	if res, data := h.apiDo(c, "POST", "/lyrics/paste", body); res.StatusCode != http.StatusNoContent {
		t.Fatalf("paste: %d %s", res.StatusCode, data)
	}
}

// roomOrHostNow reads whichever current-song snapshot this client may see.
func (h *harness) roomOrHostNow(t *testing.T, c *http.Client) api.NowPlaying {
	t.Helper()
	if res, _ := h.apiDo(c, "GET", "/room/state", ""); res.StatusCode == http.StatusOK {
		now := h.roomState(c).Now
		if now == nil {
			t.Fatal("room has no song")
		}
		return *now
	}
	now := h.hostState(c).Now
	if now == nil {
		t.Fatal("console has no song")
	}
	return *now
}
