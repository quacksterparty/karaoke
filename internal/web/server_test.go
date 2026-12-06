package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"quackster/internal/lyrics"

	"quackster/internal/catalog"
	"quackster/internal/party"
)

const testOrigin = "http://localhost:8080"

type harness struct {
	t      *testing.T
	store  *party.Store
	engine *party.Engine
	ws     *Server
	srv    *httptest.Server
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	return newHarnessWith(t, nil)
}

func newHarnessWith(t *testing.T, mutate func(*Config)) *harness {
	t.Helper()
	store, err := party.Open(filepath.Join(t.TempDir(), "web.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	engine := party.NewEngine(store, party.NewFakeTarget())
	cfg := Config{PublicURL: testOrigin, HostSecret: "s3cret"}
	if mutate != nil {
		mutate(&cfg)
	}
	ws, err := New(cfg, store, engine, catalog.NewFake(), StaticFS())
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(ws.Handler())
	t.Cleanup(srv.Close)
	return &harness{t: t, store: store, engine: engine, ws: ws, srv: srv}
}

func (h *harness) client() *http.Client {
	jar, err := cookiejar.New(nil)
	if err != nil {
		h.t.Fatal(err)
	}
	return &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (h *harness) get(c *http.Client, path string) (*http.Response, string) {
	h.t.Helper()
	res, err := c.Get(h.srv.URL + path)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res, string(body)
}

func (h *harness) post(c *http.Client, path string, form url.Values) (*http.Response, string) {
	h.t.Helper()
	req, err := http.NewRequest("POST", h.srv.URL+path, strings.NewReader(form.Encode()))
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", testOrigin)
	res, err := c.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res, string(body)
}

func (h *harness) host() *http.Client {
	h.t.Helper()
	c := h.client()
	res, _ := h.post(c, "/host/login", url.Values{"secret": {"s3cret"}})
	if res.StatusCode != http.StatusSeeOther {
		h.t.Fatalf("host login: %d", res.StatusCode)
	}
	return c
}

func (h *harness) party() *party.Party {
	h.t.Helper()
	p, err := h.store.EnsureParty(context.Background())
	if err != nil {
		h.t.Fatal(err)
	}
	return p
}

func (h *harness) guest(name string) *http.Client {
	h.t.Helper()
	p := h.party()
	c := h.client()
	res, _ := h.post(c, "/join/"+p.Invite, url.Values{"name": {name}})
	if res.StatusCode != http.StatusSeeOther {
		h.t.Fatalf("join %s: %d", name, res.StatusCode)
	}
	return c
}

func TestStrangerGetsNoPartyData(t *testing.T) {
	h := newHarness(t)
	h.guest("Ada")
	stranger := h.client()

	if res, _ := h.get(stranger, "/room"); res.StatusCode != http.StatusForbidden {
		t.Fatalf("room without cookie: %d", res.StatusCode)
	}
	if res, _ := h.get(stranger, "/room/queue"); res.StatusCode != http.StatusForbidden {
		t.Fatalf("queue without cookie: %d", res.StatusCode)
	}
	if res, _ := h.get(stranger, "/stage"); res.StatusCode != http.StatusForbidden {
		t.Fatalf("stage without host: %d", res.StatusCode)
	}
	if res, _ := h.post(stranger, "/host/start-party", nil); res.StatusCode != http.StatusForbidden {
		t.Fatalf("start-party without host: %d", res.StatusCode)
	}
	if res, _ := h.get(stranger, "/join/nope"); res.StatusCode != http.StatusNotFound {
		t.Fatalf("bad invite: %d", res.StatusCode)
	}
	// Forged guest cookie must not work.
	forged := h.client()
	req, _ := http.NewRequest("GET", h.srv.URL+"/room", nil)
	req.AddCookie(&http.Cookie{Name: guestCookie, Value: "deadbeef"})
	res, err := forged.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("forged cookie: %d", res.StatusCode)
	}
}

func TestReferrerPolicyKeepsOrigin(t *testing.T) {
	h := newHarness(t)
	res, _ := h.get(h.client(), "/host")
	if got := res.Header.Get("Referrer-Policy"); got != "same-origin" {
		t.Fatalf("Referrer-Policy = %q; no-referrer makes browsers send Origin: null on form posts", got)
	}
	if got := res.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
}

func TestOriginIsRequired(t *testing.T) {
	h := newHarness(t)
	p := h.party()
	c := h.client()
	req, _ := http.NewRequest("POST", h.srv.URL+"/join/"+p.Invite, strings.NewReader("name=Ada"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("missing origin: %d", res.StatusCode)
	}
}

func TestHostLoginAndSecret(t *testing.T) {
	h := newHarness(t)
	c := h.client()
	if res, _ := h.post(c, "/host/login", url.Values{"secret": {"wrong"}}); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong secret: %d", res.StatusCode)
	}
	host := h.host()
	res, body := h.get(host, "/host")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Start a party") {
		t.Fatalf("host home: %d %s", res.StatusCode, body)
	}
	if res, _ := h.post(host, "/host/start-party", nil); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("start party: %d", res.StatusCode)
	}
	_, body = h.get(host, "/host")
	if !strings.Contains(body, "/join/") {
		t.Fatal("host dashboard has no invite")
	}
}

func TestGuestQueueFlow(t *testing.T) {
	h := newHarness(t)
	ada := h.guest("Ada")
	bob := h.guest("Bob")

	res, body := h.get(ada, "/room")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Ada") {
		t.Fatalf("room: %d", res.StatusCode)
	}
	if res, body := h.get(ada, "/room/search?q=abba"); res.StatusCode != http.StatusOK || !strings.Contains(body, "Dancing Queen") {
		t.Fatalf("search: %d %s", res.StatusCode, body)
	}
	if res, _ := h.post(ada, "/room/requests", url.Values{"track": {"nope"}}); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown track: %d", res.StatusCode)
	}
	if res, body := h.post(ada, "/room/requests", url.Values{"track": {"f1"}}); res.StatusCode != http.StatusOK || !strings.Contains(body, "Added Dancing Queen to the queue.") {
		t.Fatalf("request: %d", res.StatusCode)
	}
	if res, body := h.post(ada, "/room/requests", url.Values{"track": {"f1"}}); res.StatusCode != http.StatusConflict || !strings.Contains(body, "already in the queue") {
		t.Fatalf("duplicate: %d %s", res.StatusCode, body)
	}
	if res, _ := h.post(bob, "/room/requests", url.Values{"track": {"f2"}}); res.StatusCode != http.StatusOK {
		t.Fatalf("bob request: %d", res.StatusCode)
	}

	// Ada boosts her song; Bob cannot boost it and Ada cannot boost twice.
	p := h.party()
	q, _ := h.store.Queue(context.Background(), p.ID)
	var adaEntry, bobEntry int64
	for _, e := range q {
		switch e.Title {
		case "Dancing Queen":
			adaEntry = e.ID
		case "Bohemian Rhapsody":
			bobEntry = e.ID
		}
	}
	if res, _ := h.post(bob, boostPath(adaEntry), nil); res.StatusCode != http.StatusConflict {
		t.Fatalf("foreign boost: %d", res.StatusCode)
	}
	if res, body := h.post(ada, boostPath(adaEntry), nil); res.StatusCode != http.StatusOK || !strings.Contains(body, "Boosted Dancing Queen") {
		t.Fatalf("boost: %d %s", res.StatusCode, body)
	}
	if res, _ := h.post(ada, boostPath(adaEntry), nil); res.StatusCode != http.StatusConflict {
		t.Fatalf("second boost: %d", res.StatusCode)
	}
	if res, _ := h.post(ada, boostPath(bobEntry), nil); res.StatusCode != http.StatusConflict {
		t.Fatalf("boost other's entry: %d", res.StatusCode)
	}
}

func TestGuestNameEscaped(t *testing.T) {
	h := newHarness(t)
	ada := h.guest("<script>x</script>")
	_, body := h.get(ada, "/room")
	if strings.Contains(body, "<script>x</script>") {
		t.Fatal("guest name rendered unescaped")
	}
	if !strings.Contains(body, "&lt;script&gt;") {
		t.Fatal("guest name missing from room page")
	}
}

func TestHostControlsAndEndParty(t *testing.T) {
	h := newHarness(t)
	host := h.host()
	h.post(host, "/host/start-party", nil)
	ada := h.guest("Ada")
	h.post(ada, "/room/requests", url.Values{"track": {"f1"}})
	h.post(ada, "/room/requests", url.Values{"track": {"f2"}})

	if res, _ := h.post(ada, "/host/play", nil); res.StatusCode != http.StatusForbidden {
		t.Fatalf("guest on host endpoint: %d", res.StatusCode)
	}
	if res, _ := h.post(host, "/host/play", nil); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("play: %d", res.StatusCode)
	}
	p := h.party()
	cur, err := h.store.CurrentEntry(context.Background(), p.ID)
	if err != nil || cur == nil || cur.Title != "Dancing Queen" {
		t.Fatalf("current = %+v, %v", cur, err)
	}
	if res, _ := h.post(host, "/host/pause", nil); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("pause: %d", res.StatusCode)
	}
	if res, _ := h.post(host, "/host/skip", nil); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("skip: %d", res.StatusCode)
	}
	p, _ = h.store.Party(context.Background())
	if p.State != party.StatePaused {
		t.Fatalf("skip while paused started playback: %s", p.State)
	}
	cur, _ = h.store.CurrentEntry(context.Background(), p.ID)
	if cur == nil || cur.Title != "Bohemian Rhapsody" {
		t.Fatalf("current after skip = %+v", cur)
	}

	// Remove the remaining waiting entry.
	p, _ = h.store.Party(context.Background())
	h.post(ada, "/room/requests", url.Values{"track": {"f3"}})
	q, _ := h.store.Queue(context.Background(), p.ID)
	removeID := q[len(q)-1].ID
	if res, _ := h.post(host, removePath(removeID), nil); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("remove: %d", res.StatusCode)
	}
	q, _ = h.store.Queue(context.Background(), p.ID)
	for _, e := range q {
		if e.ID == removeID {
			t.Fatal("removed entry still queued")
		}
	}

	if res, _ := h.post(host, "/host/end-party", nil); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("end party: %d", res.StatusCode)
	}
	if res, _ := h.get(ada, "/room"); res.StatusCode != http.StatusForbidden {
		t.Fatalf("room after end: %d", res.StatusCode)
	}
	if res, _ := h.get(ada, "/join/"+p.Invite); res.StatusCode != http.StatusNotFound {
		t.Fatalf("invite after end: %d", res.StatusCode)
	}
}

func TestHostOutputPicker(t *testing.T) {
	picked := ""
	h := newHarness(t)
	h.ws.SetOutputPicker(OutputPicker{
		Name: func() string { return "Web (Firefox on Linux)" },
		List: func(context.Context) ([]OutputOption, error) {
			return []OutputOption{
				{ID: "p1", Name: "Web (Firefox on Linux)"},
				{ID: "p2", Name: "Kitchen"},
				{ID: "p3", Name: "Broken"},
			}, nil
		},
		Select: func(_ context.Context, id string) (string, error) {
			if id != "p2" {
				return "", errors.New("unusable output")
			}
			picked = id
			return "Kitchen", nil
		},
	})
	host := h.host()
	if res, body := h.get(host, "/host"); res.StatusCode != http.StatusOK || !strings.Contains(body, "Kitchen") {
		t.Fatalf("host home should list outputs: %d", res.StatusCode)
	}
	if res, body := h.post(host, "/host/output", url.Values{"player": {"p3"}}); res.StatusCode != http.StatusConflict || !strings.Contains(body, "Could not use") {
		t.Fatalf("unusable output: %d %s", res.StatusCode, body)
	}
	if res, _ := h.post(host, "/host/output", url.Values{"player": {"p2"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("select output: %d", res.StatusCode)
	}
	if picked != "p2" {
		t.Fatalf("selection not applied: %q", picked)
	}
	if id, name, ok := h.store.Output(context.Background()); !ok || id != "p2" || name != "Kitchen" {
		t.Fatalf("stored output = %q %q %v", id, name, ok)
	}

	// Selecting is refused once a party exists, and guests cannot do it at all.
	if res, _ := h.post(host, "/host/start-party", nil); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("start party: %d", res.StatusCode)
	}
	if res, body := h.post(host, "/host/output", url.Values{"player": {"p2"}}); res.StatusCode != http.StatusConflict || !strings.Contains(body, "End the party") {
		t.Fatalf("output change mid-party: %d %s", res.StatusCode, body)
	}
	ada := h.guest("Ada")
	if res, _ := h.post(ada, "/host/output", url.Values{"player": {"p2"}}); res.StatusCode != http.StatusForbidden {
		t.Fatalf("guest selected an output: %d", res.StatusCode)
	}
}

func TestStageQRGeometry(t *testing.T) {
	h := newHarness(t)
	host := h.host()
	ada := h.guest("Ada")
	h.lyricsTestEntry(ada)

	// Playback keeps an invite QR on screen; placement is unset until the host
	// drags it on the stage.
	res, body := h.get(host, "/stage/state")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "\"qr\":\"data:image/png") {
		t.Fatalf("playing stage has no QR: %s", body)
	}
	if !strings.Contains(body, "\"qr_size\":-1") || !strings.Contains(body, "\"qr_x\":-1") {
		t.Fatalf("default QR geometry missing: %s", body)
	}
	if res, _ := h.post(ada, "/stage/qr", url.Values{"x": {"10"}, "y": {"10"}, "size": {"150"}}); res.StatusCode != http.StatusForbidden {
		t.Fatalf("guest moved the QR: %d", res.StatusCode)
	}
	if res, _ := h.post(host, "/stage/qr", url.Values{"x": {"10"}, "y": {"10"}, "size": {"10"}}); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("tiny QR accepted: %d", res.StatusCode)
	}
	if res, _ := h.post(host, "/stage/qr", url.Values{"x": {"40"}, "y": {"50"}, "size": {"180"}}); res.StatusCode != http.StatusNoContent {
		t.Fatalf("save QR geometry: %d", res.StatusCode)
	}
	_, body = h.get(host, "/stage/state")
	if !strings.Contains(body, "\"qr_size\":180") || !strings.Contains(body, "\"qr_x\":40") || !strings.Contains(body, "\"qr_y\":50") {
		t.Fatalf("QR geometry not applied: %s", body)
	}
	if got := h.store.Setting(context.Background(), "qr_size", "-1"); got != "180" {
		t.Fatalf("persisted QR size = %q", got)
	}
}

func TestStageRendersForHost(t *testing.T) {
	h := newHarness(t)
	host := h.host()
	h.post(host, "/host/start-party", nil)
	ada := h.guest("Ada")
	h.post(ada, "/room/requests", url.Values{"track": {"f1"}})

	res, body := h.get(host, "/stage")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "/stage/state") {
		t.Fatalf("stage shell: %d", res.StatusCode)
	}
	_, body = h.get(host, "/stage/state")
	if !strings.Contains(body, "join_url") || !strings.Contains(body, "/join/") {
		t.Fatalf("idle stage state missing invite: %s", body)
	}
	h.post(host, "/host/play", nil)
	_, body = h.get(host, "/stage/state")
	if !strings.Contains(body, "Dancing Queen") || !strings.Contains(body, "Ada") {
		t.Fatalf("playing stage missing track/requester: %s", body)
	}
}

func (h *harness) lyricsTestEntry(c *http.Client) *party.Entry {
	h.t.Helper()
	p := h.party()
	if res, body := h.post(c, "/room/requests", url.Values{"track": {"f3"}}); res.StatusCode != http.StatusOK {
		h.t.Fatalf("request for lyrics test: %d %s", res.StatusCode, body)
	}
	host := h.host()
	h.post(host, "/host/play", nil)
	cur, err := h.store.CurrentEntry(context.Background(), p.ID)
	if err != nil || cur == nil {
		h.t.Fatalf("current entry: %v %v", cur, err)
	}
	return cur
}

func TestStageStateAndSince(t *testing.T) {
	h := newHarness(t)
	host := h.host()
	ada := h.guest("Ada")
	entry := h.lyricsTestEntry(ada)

	if res, body := h.get(h.client(), "/stage/state"); res.StatusCode != http.StatusForbidden {
		t.Fatalf("stage state without host: %d %s", res.StatusCode, body)
	}
	res, body := h.get(host, "/stage/state")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("stage state: %d", res.StatusCode)
	}
	var state stageState
	if err := json.Unmarshal([]byte(body), &state); err != nil {
		t.Fatalf("state json: %v", err)
	}
	if state.PlayID != 1 || state.Track == nil || state.Track.Title != "Total Eclipse of the Heart" {
		t.Fatalf("state = %+v", state)
	}
	if state.Lyrics == nil || state.Lyrics.Status != lyrics.LookingUp {
		t.Fatalf("lyrics = %+v, want looking_up", state.Lyrics)
	}
	if state.LyricsRevision != entry.LyricRev {
		t.Fatalf("lyrics revision = %d, entry %d", state.LyricsRevision, entry.LyricRev)
	}

	// With a matching since, the unchanged lyrics are not resent.
	_, body = h.get(host, fmt.Sprintf("/stage/state?since=%d", state.LyricsRevision))
	var again stageState
	if err := json.Unmarshal([]byte(body), &again); err != nil {
		t.Fatal(err)
	}
	if again.Lyrics != nil {
		t.Fatal("lyrics resent despite unchanged revision")
	}
}

func TestProviderPlainLyricsAreManual(t *testing.T) {
	h := newHarness(t)
	host := h.host()
	ada := h.guest("Ada")
	entry := h.lyricsTestEntry(ada)
	p := h.party()

	payload := `{"status":"plain_only","plain":"one\ntwo\nthree"}`
	if ok, err := h.store.AttachLyrics(context.Background(), p.ID, entry.ID, lyrics.PlainOnly, payload, ""); err != nil || !ok {
		t.Fatalf("attach plain: %v %v", ok, err)
	}
	// A provider's plain lyrics have no lyric_text row; they still advance.
	if res, body := h.post(ada, "/room/lyrics/line", url.Values{"play": {"1"}, "dir": {"1"}}); res.StatusCode != http.StatusNoContent {
		t.Fatalf("advance provider plain lyrics: %d %s", res.StatusCode, body)
	}
	if line, _, _ := h.store.PartyLyricState(context.Background(), p.ID); line != 1 {
		t.Fatalf("cursor = %d, want 1", line)
	}
	_, body := h.get(host, "/stage/state")
	if !strings.Contains(body, "\"plain\":\"one\\ntwo\\nthree\"") || !strings.Contains(body, "\"cursor\":1") {
		t.Fatalf("stage state missing plain lines/cursor: %s", body)
	}
}

func TestManualLyricsControl(t *testing.T) {
	h := newHarness(t)
	host := h.host()
	ada := h.guest("Ada")
	bob := h.guest("Bob")
	entry := h.lyricsTestEntry(ada)
	p := h.party()

	// A finished lookup must not beat a paste that arrives first.
	if ok, err := h.store.AttachLyrics(context.Background(), p.ID, entry.ID, lyrics.Timed, `{"status":"timed","lines":[]}`, ""); err != nil || !ok {
		t.Fatalf("attach timed: %v %v", ok, err)
	}
	text := "line one\nline two\nline three"
	if res, _ := h.post(ada, "/room/lyrics/paste", url.Values{"text": {text}}); res.StatusCode != http.StatusNoContent {
		t.Fatalf("paste: %d", res.StatusCode)
	}
	if res, _ := h.post(bob, "/room/lyrics/paste", url.Values{"text": {"hijack"}}); res.StatusCode != http.StatusForbidden {
		t.Fatalf("other guest pasted lyrics: %d", res.StatusCode)
	}
	if ok, _ := h.store.AttachLyrics(context.Background(), p.ID, entry.ID, lyrics.Timed, `{"status":"timed","lines":[]}`, ""); ok {
		t.Fatal("a lookup overwrote pasted lyrics")
	}

	// Next/Previous are keyed to the attempt; a stale attempt id does nothing.
	if res, _ := h.post(ada, "/room/lyrics/line", url.Values{"play": {"1"}, "dir": {"1"}}); res.StatusCode != http.StatusNoContent {
		t.Fatalf("next line: %d", res.StatusCode)
	}
	if line, _, _ := h.store.PartyLyricState(context.Background(), p.ID); line != 1 {
		t.Fatalf("cursor = %d, want 1", line)
	}
	if res, _ := h.post(ada, "/room/lyrics/line", url.Values{"play": {"99"}, "dir": {"1"}}); res.StatusCode != http.StatusConflict {
		t.Fatalf("stale attempt: %d", res.StatusCode)
	}
	if line, _, _ := h.store.PartyLyricState(context.Background(), p.ID); line != 1 {
		t.Fatalf("stale attempt moved the cursor to %d", line)
	}
	if res, _ := h.post(host, "/room/lyrics/line", url.Values{"play": {"1"}, "dir": {"-1"}}); res.StatusCode != http.StatusNoContent {
		t.Fatalf("host previous line: %d", res.StatusCode)
	}
	if line, _, _ := h.store.PartyLyricState(context.Background(), p.ID); line != 0 {
		t.Fatalf("cursor after previous = %d", line)
	}
	if res, _ := h.post(bob, "/room/lyrics/line", url.Values{"play": {"1"}, "dir": {"1"}}); res.StatusCode != http.StatusForbidden {
		t.Fatalf("other guest moved the line: %d", res.StatusCode)
	}

	if res, body := h.post(ada, "/room/lyrics/paste", url.Values{"text": {strings.Repeat("x", 40<<10)}}); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("oversized paste: %d %s", res.StatusCode, body)
	}

	// A new attempt resets the cursor even though the paste stays with the entry.
	h.post(host, "/host/skip", nil)
	if line, _, _ := h.store.PartyLyricState(context.Background(), p.ID); line != 0 {
		t.Fatalf("cursor not reset: %d", line)
	}
}

// TestHostSkipNamesTheAttempt keeps a skip that races a natural end from
// consuming the next song: the page sends the attempt it is looking at.
func TestHostSkipNamesTheAttempt(t *testing.T) {
	h := newHarness(t)
	host := h.host()
	h.post(host, "/host/start-party", nil)
	ada := h.guest("Ada")
	h.post(ada, "/room/requests", url.Values{"track": {"f1"}})
	h.post(ada, "/room/requests", url.Values{"track": {"f2"}})
	if res, _ := h.post(host, "/host/play", nil); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("play: %d", res.StatusCode)
	}
	p := h.party()
	current := fmt.Sprintf("%d", p.ActivePlay)

	// The controls are inside the refreshed fragment, so a phone that has been
	// open across a song change still sends the current attempt.
	if res, body := h.get(host, "/host/live"); res.StatusCode != http.StatusOK || !strings.Contains(body, `name="play" value="`+current+`"`) {
		t.Fatalf("host live has no attempt in the skip form: %s", body)
	}

	if res, _ := h.post(host, "/host/skip", url.Values{"play": {current}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("skip: %d", res.StatusCode)
	}
	cur, err := h.store.CurrentEntry(context.Background(), p.ID)
	if err != nil || cur == nil || cur.Title != "Bohemian Rhapsody" {
		t.Fatalf("current after skip = %+v %v", cur, err)
	}

	// A second tap carrying the attempt that just ended is stale: the song the
	// host was looking at is gone, so the new one is not consumed as well.
	if res, body := h.post(host, "/host/skip", url.Values{"play": {current}}); res.StatusCode != http.StatusConflict || !strings.Contains(body, "already changed") {
		t.Fatalf("stale skip: %d %s", res.StatusCode, body)
	}
	cur, _ = h.store.CurrentEntry(context.Background(), p.ID)
	if cur == nil || cur.Title != "Bohemian Rhapsody" {
		t.Fatalf("stale skip moved the queue: %+v", cur)
	}
}
