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

	"go.uber.org/goleak"

	"quackster/internal/lyrics"

	"quackster/internal/catalog"
	"quackster/internal/party"
)

const testOrigin = "http://localhost:8080"

// TestMain fails the package when a test leaves a goroutine behind: every
// harness owns a store, an HTTP server and a fake playback target.
func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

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
	target := party.NewFakeTarget()
	t.Cleanup(target.Close)
	engine := party.NewEngine(store, target)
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
	return h.send(c, path, form, false)
}

// postHX posts like an htmx swap: the handler answers with a fragment, not a
// redirect, so the caller can see the toast.
func (h *harness) postHX(c *http.Client, path string, form url.Values) (*http.Response, string) {
	h.t.Helper()
	return h.send(c, path, form, true)
}

func (h *harness) send(c *http.Client, path string, form url.Values, htmx bool) (*http.Response, string) {
	h.t.Helper()
	req, err := http.NewRequest("POST", h.srv.URL+path, strings.NewReader(form.Encode()))
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", testOrigin)
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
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
	p, err := h.store.EnsureParty(h.t.Context())
	if err != nil {
		h.t.Fatal(err)
	}
	return p
}

// guestID returns the row id of a guest created straight in the store, for
// requests the test makes without a browser session.
func (h *harness) guestID(t *testing.T, name string) int64 {
	t.Helper()
	p := h.party()
	g, err := h.store.Join(t.Context(), p.ID, name)
	if err != nil {
		t.Fatalf("join %s: %v", name, err)
	}
	return g.ID
}

// lyricLine reads the manual cursor straight from the party row.
func (h *harness) lyricLine() int {
	h.t.Helper()
	p, err := h.store.Party(h.t.Context())
	if err != nil {
		h.t.Fatal(err)
	}
	return int(p.LyricLine)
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
	t.Parallel()
	h := newHarness(t)
	h.guest("Ada")
	stranger := h.client()

	res, _ := h.get(stranger, "/room")
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("room without cookie: %d", res.StatusCode)
	}
	res, _ = h.get(stranger, "/room/queue")
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("queue without cookie: %d", res.StatusCode)
	}
	res, _ = h.get(stranger, "/stage")
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("stage without host: %d", res.StatusCode)
	}
	res, _ = h.post(stranger, "/host/start-party", nil)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("start-party without host: %d", res.StatusCode)
	}
	res, _ = h.get(stranger, "/join/nope")
	if res.StatusCode != http.StatusNotFound {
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
	t.Parallel()
	h := newHarness(t)
	res, _ := h.get(h.client(), "/host")
	if got := res.Header.Get("Referrer-Policy"); got != "same-origin" {
		t.Fatalf("Referrer-Policy = %q; no-referrer makes browsers send Origin: null on form posts", got)
	}
	if got := res.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
	if got := res.Header.Get("Content-Security-Policy"); !strings.Contains(got, "script-src 'self'") {
		t.Fatalf("Content-Security-Policy = %q, want a same-origin script policy", got)
	}
	// HSTS over a plain-http origin would pin localhost to https for a year.
	if got := res.Header.Get("Strict-Transport-Security"); got != "" {
		t.Fatalf("Strict-Transport-Security = %q on an http origin", got)
	}
}

func TestJoinRejectsBlankName(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	p := h.party()
	// A blank name is the guest's mistake, so it explains itself instead of
	// failing the page.
	res, body := h.post(h.client(), "/join/"+p.Invite, url.Values{"name": {"   "}})
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "1 to 32 characters") {
		t.Fatalf("blank name: %d %s", res.StatusCode, body)
	}
}

func TestOriginIsRequired(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	h := newHarness(t)
	c := h.client()
	res, _ := h.post(c, "/host/login", url.Values{"secret": {"wrong"}})
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong secret: %d", res.StatusCode)
	}
	host := h.host()
	res, body := h.get(host, "/host")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Start a party") {
		t.Fatalf("host home: %d %s", res.StatusCode, body)
	}
	res, _ = h.post(host, "/host/start-party", nil)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("start party: %d", res.StatusCode)
	}
	_, body = h.get(host, "/host")
	if !strings.Contains(body, "/join/") {
		t.Fatal("host dashboard has no invite")
	}
}

func TestGuestQueueFlow(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ada := h.guest("Ada")
	bob := h.guest("Bob")

	res, body := h.get(ada, "/room")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Ada") {
		t.Fatalf("room: %d", res.StatusCode)
	}
	res, body = h.get(ada, "/room/search?q=abba")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Dancing Queen") {
		t.Fatalf("search: %d %s", res.StatusCode, body)
	}
	res, _ = h.post(ada, "/room/requests", url.Values{"track": {"nope"}})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown track: %d", res.StatusCode)
	}
	res, body = h.post(ada, "/room/requests", url.Values{"track": {"f1"}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Added Dancing Queen to the queue.") {
		t.Fatalf("request: %d", res.StatusCode)
	}
	res, body = h.post(ada, "/room/requests", url.Values{"track": {"f1"}})
	if res.StatusCode != http.StatusConflict || !strings.Contains(body, "already in the queue") {
		t.Fatalf("duplicate: %d %s", res.StatusCode, body)
	}
	res, _ = h.post(bob, "/room/requests", url.Values{"track": {"f2"}})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("bob request: %d", res.StatusCode)
	}

	// Ada boosts her song; Bob cannot boost it and Ada cannot boost twice.
	p := h.party()
	q, _ := h.store.Queue(t.Context(), p.ID)
	var adaEntry, bobEntry int64
	for _, e := range q {
		switch e.Title {
		case "Dancing Queen":
			adaEntry = e.ID
		case "Bohemian Rhapsody":
			bobEntry = e.ID
		}
	}
	res, _ = h.post(bob, boostPath(adaEntry), nil)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("foreign boost: %d", res.StatusCode)
	}
	res, body = h.post(ada, boostPath(adaEntry), nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Boosted Dancing Queen") {
		t.Fatalf("boost: %d %s", res.StatusCode, body)
	}
	res, _ = h.post(ada, boostPath(adaEntry), nil)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("second boost: %d", res.StatusCode)
	}
	res, _ = h.post(ada, boostPath(bobEntry), nil)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("boost other's entry: %d", res.StatusCode)
	}
}

func TestGuestNameEscaped(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	h.post(host, "/host/start-party", nil)
	ada := h.guest("Ada")
	h.post(ada, "/room/requests", url.Values{"track": {"f1"}})
	h.post(ada, "/room/requests", url.Values{"track": {"f2"}})

	res, _ := h.post(ada, "/host/play", nil)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("guest on host endpoint: %d", res.StatusCode)
	}
	res, _ = h.post(host, "/host/play", nil)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("play: %d", res.StatusCode)
	}
	p := h.party()
	cur, err := h.store.CurrentEntry(t.Context(), p.ID)
	if err != nil || cur == nil || cur.Title != "Dancing Queen" {
		t.Fatalf("current = %+v, %v", cur, err)
	}
	res, _ = h.post(host, "/host/pause", nil)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("pause: %d", res.StatusCode)
	}
	res, _ = h.post(host, "/host/skip", nil)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("skip: %d", res.StatusCode)
	}
	p, _ = h.store.Party(t.Context())
	if p.State != party.StatePaused {
		t.Fatalf("skip while paused started playback: %s", p.State)
	}
	cur, _ = h.store.CurrentEntry(t.Context(), p.ID)
	if cur == nil || cur.Title != "Bohemian Rhapsody" {
		t.Fatalf("current after skip = %+v", cur)
	}

	// Remove the remaining waiting entry.
	p, _ = h.store.Party(t.Context())
	h.post(ada, "/room/requests", url.Values{"track": {"f3"}})
	q, _ := h.store.Queue(t.Context(), p.ID)
	removeID := q[len(q)-1].ID
	res, _ = h.post(host, removePath(removeID), nil)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("remove: %d", res.StatusCode)
	}
	q, _ = h.store.Queue(t.Context(), p.ID)
	for _, e := range q {
		if e.ID == removeID {
			t.Fatal("removed entry still queued")
		}
	}

	res, _ = h.post(host, "/host/end-party", nil)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("end party: %d", res.StatusCode)
	}
	res, _ = h.get(ada, "/room")
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("room after end: %d", res.StatusCode)
	}
	res, _ = h.get(ada, "/join/"+p.Invite)
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("invite after end: %d", res.StatusCode)
	}
}

func TestHostOutputPicker(t *testing.T) {
	t.Parallel()
	picked := ""
	h := newHarness(t)
	current := "p1"
	h.ws.SetOutputPicker(OutputPicker{
		Name:    func() string { return "Web (Firefox on Linux)" },
		Current: func() string { return current },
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
			current = id
			return "Kitchen", nil
		},
	})
	host := h.host()
	res, body := h.get(host, "/host")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Kitchen") {
		t.Fatalf("host home should list outputs: %d", res.StatusCode)
	}
	res, body = h.post(host, "/host/output", url.Values{"player": {"p3"}})
	if res.StatusCode != http.StatusConflict || !strings.Contains(body, "Could not use") {
		t.Fatalf("unusable output: %d %s", res.StatusCode, body)
	}
	res, _ = h.post(host, "/host/output", url.Values{"player": {"p2"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("select output: %d", res.StatusCode)
	}
	if picked != "p2" {
		t.Fatalf("selection not applied: %q", picked)
	}
	if id, name, ok := h.store.Output(t.Context()); !ok || id != "p2" || name != "Kitchen" {
		t.Fatalf("stored output = %q %q %v", id, name, ok)
	}

	// A party with nothing playing may still change output, and so may one with
	// a song current: the engine restarts that song on the new player.
	res, _ = h.post(host, "/host/start-party", nil)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("start party: %d", res.StatusCode)
	}
	res, body = h.post(host, "/host/output", url.Values{"player": {"p2"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("output change before playback: %d %s", res.StatusCode, body)
	}
	ada := h.guest("Ada")
	h.lyricsTestEntry(ada)
	res, body = h.post(host, "/host/output", url.Values{"player": {"p2"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("output change mid-party: %d %s", res.StatusCode, body)
	}
	if id, _, ok := h.store.Output(t.Context()); !ok || id != "p2" {
		t.Fatalf("stored output after the mid-party change = %q %v", id, ok)
	}
	res, _ = h.post(ada, "/host/output", url.Values{"player": {"p2"}})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("guest selected an output: %d", res.StatusCode)
	}
}

// Two Music Assistant players can share a display name, so marking the selected
// row by name lit up both of them and left no button to pick either.
func TestOutputPickerMarksOneSelectedPlayer(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.ws.SetOutputPicker(OutputPicker{
		Name:    func() string { return "Web (Firefox on Linux)" },
		Current: func() string { return "POzTG2W1-Y9O7" },
		List: func(context.Context) ([]OutputOption, error) {
			return []OutputOption{
				{ID: "POzTG2W1-Y9O7", Name: "Web (Firefox on Linux)"},
				{ID: "g41pMxng7hlK", Name: "Web (Firefox on Linux)"},
				{ID: "apead98b5b4b6e", Name: "Bett"},
			}, nil
		},
	})
	_, body := h.get(h.host(), "/host")
	if n := strings.Count(body, ">selected<"); n != 1 {
		t.Fatalf("selected players = %d, want 1", n)
	}
	if !strings.Contains(body, "Web (Firefox on Linux) · POzTG2") ||
		!strings.Contains(body, "Web (Firefox on Linux) · g41pMx") {
		t.Fatalf("same-named players are not tellable apart: %s", body)
	}
	if strings.Contains(body, "Bett · ") {
		t.Fatal("a unique name should not carry an id")
	}
}

func TestStageQRGeometry(t *testing.T) {
	t.Parallel()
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
	res, _ = h.post(ada, "/stage/qr", url.Values{"x": {"10"}, "y": {"10"}, "size": {"150"}})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("guest moved the QR: %d", res.StatusCode)
	}
	res, _ = h.post(host, "/stage/qr", url.Values{"x": {"10"}, "y": {"10"}, "size": {"10"}})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("tiny QR accepted: %d", res.StatusCode)
	}
	res, _ = h.post(host, "/stage/qr", url.Values{"x": {"40"}, "y": {"50"}, "size": {"180"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("save QR geometry: %d", res.StatusCode)
	}
	_, body = h.get(host, "/stage/state")
	qr := []string{`"qr_size":180`, `"qr_x":40`, `"qr_y":50`}
	for _, want := range qr {
		if !strings.Contains(body, want) {
			t.Fatalf("stage state qr settings missing %s: %s", want, body)
		}
	}
	if got := h.store.Setting(t.Context(), "qr_size", "-1"); got != "180" {
		t.Fatalf("persisted QR size = %q", got)
	}
}

func TestStageRendersForHost(t *testing.T) {
	t.Parallel()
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
	cur, err := h.store.CurrentEntry(h.t.Context(), p.ID)
	if err != nil || cur == nil {
		h.t.Fatalf("current entry: %v %v", cur, err)
	}
	return cur
}

func TestStageStateAndSince(t *testing.T) {
	t.Parallel()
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
	var state StageState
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
	var again StageState
	if err := json.Unmarshal([]byte(body), &again); err != nil {
		t.Fatal(err)
	}
	if again.Lyrics != nil {
		t.Fatal("lyrics resent despite unchanged revision")
	}
}

func TestProviderPlainLyricsAreManual(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	ada := h.guest("Ada")
	entry := h.lyricsTestEntry(ada)
	p := h.party()

	payload := `{"status":"plain_only","plain":"one\ntwo\nthree"}`
	if ok, err := h.store.AttachLyrics(t.Context(), p.ID, entry.ID, lyrics.PlainOnly, payload, ""); err != nil || !ok {
		t.Fatalf("attach plain: %v %v", ok, err)
	}
	// A provider's plain lyrics have no lyric_text row; they still advance.
	res, body := h.post(ada, "/room/lyrics/line", url.Values{"play": {"1"}, "dir": {"1"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("advance provider plain lyrics: %d %s", res.StatusCode, body)
	}
	if line := h.lyricLine(); line != 1 {
		t.Fatalf("cursor = %d, want 1", line)
	}
	_, stage := h.get(host, "/stage/state")
	if !strings.Contains(stage, `"plain":"one\ntwo\nthree"`) || !strings.Contains(stage, `"cursor":1`) {
		t.Fatalf("stage state missing plain lines/cursor: %s", stage)
	}
}

func TestRoomShowsLyrics(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ada := h.guest("Ada")
	bob := h.guest("Bob")
	entry := h.lyricsTestEntry(ada)
	p := h.party()

	// A timed song reaches the phone with its start times and the playback
	// anchor the ticker follows, not a prompt to paste lyrics.
	timed := `{"status":"timed","lines":[{"start":8,"end":13,"text":"first timed line"},{"start":13,"end":16,"text":"second timed line"}]}`
	if ok, err := h.store.AttachLyrics(t.Context(), p.ID, entry.ID, lyrics.Timed, timed, "lrclib"); err != nil || !ok {
		t.Fatalf("attach timed: %v %v", ok, err)
	}
	_, body := h.get(ada, "/room/now")
	for _, want := range []string{`data-mode="timed"`, `data-start="8.00"`, "first timed line", "lrclib", "data-lyrics-toggle"} {
		if !strings.Contains(body, want) {
			t.Fatalf("timed room lyrics missing %s: %s", want, body)
		}
	}
	if strings.Contains(body, "Paste them") {
		t.Fatalf("timed song still asks for pasted lyrics: %s", body)
	}

	// Plain lyrics are readable in full, and the requester drives the cursor.
	res, body := h.post(ada, "/room/lyrics/paste", url.Values{"text": {"one\ntwo\nthree"}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Lyrics saved for") {
		t.Fatalf("paste: %d %s", res.StatusCode, body)
	}
	_, body = h.get(ada, "/room/now")
	for _, want := range []string{`class="lyric-line active">one<`, ">two<", ">three<", "Next line"} {
		if !strings.Contains(body, want) {
			t.Fatalf("plain room lyrics missing %s: %s", want, body)
		}
	}
	// Another guest reads along but cannot move the room's cursor.
	_, body = h.get(bob, "/room/now")
	if !strings.Contains(body, ">two<") || strings.Contains(body, "Next line") {
		t.Fatalf("other guest's room lyrics: %s", body)
	}
}

func TestManualLyricsControl(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	ada := h.guest("Ada")
	bob := h.guest("Bob")
	entry := h.lyricsTestEntry(ada)
	p := h.party()

	// A finished lookup must not beat a paste that arrives first.
	ok, err := h.store.AttachLyrics(t.Context(), p.ID, entry.ID, lyrics.Timed, `{"status":"timed","lines":[]}`, "")
	if err != nil || !ok {
		t.Fatalf("attach timed: %v %v", ok, err)
	}
	text := "line one\nline two\nline three"
	res, body := h.post(ada, "/room/lyrics/paste", url.Values{"text": {text}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Lyrics saved for") {
		t.Fatalf("paste: %d %s", res.StatusCode, body)
	}
	res, _ = h.post(bob, "/room/lyrics/paste", url.Values{"text": {"hijack"}})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("other guest pasted lyrics: %d", res.StatusCode)
	}
	if ok, _ := h.store.AttachLyrics(t.Context(), p.ID, entry.ID, lyrics.Timed, `{"status":"timed","lines":[]}`, ""); ok {
		t.Fatal("a lookup overwrote pasted lyrics")
	}

	// Next/Previous are keyed to the attempt; a stale attempt id does nothing.
	res, _ = h.post(ada, "/room/lyrics/line", url.Values{"play": {"1"}, "dir": {"1"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("next line: %d", res.StatusCode)
	}
	if line := h.lyricLine(); line != 1 {
		t.Fatalf("cursor = %d, want 1", line)
	}
	res, _ = h.post(ada, "/room/lyrics/line", url.Values{"play": {"99"}, "dir": {"1"}})
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("stale attempt: %d", res.StatusCode)
	}
	if line := h.lyricLine(); line != 1 {
		t.Fatalf("stale attempt moved the cursor to %d", line)
	}
	res, _ = h.post(host, "/room/lyrics/line", url.Values{"play": {"1"}, "dir": {"-1"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("host previous line: %d", res.StatusCode)
	}
	if line := h.lyricLine(); line != 0 {
		t.Fatalf("cursor after previous = %d", line)
	}
	res, _ = h.post(bob, "/room/lyrics/line", url.Values{"play": {"1"}, "dir": {"1"}})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("other guest moved the line: %d", res.StatusCode)
	}

	res, body = h.post(ada, "/room/lyrics/paste", url.Values{"text": {strings.Repeat("x", 40<<10)}})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("oversized paste: %d %s", res.StatusCode, body)
	}

	// A new attempt resets the cursor even though the paste stays with the entry.
	h.post(host, "/host/skip", nil)
	if line := h.lyricLine(); line != 0 {
		t.Fatalf("cursor not reset: %d", line)
	}
}

// TestHostSkipNamesTheAttempt keeps a skip that races a natural end from
// consuming the next song: the page sends the attempt it is looking at.
// manyTracks is a catalogue with enough rows to page through; the fake has
// twelve, which is under one page plus a bit.
type manyTracks struct{}

func (manyTracks) Search(_ context.Context, _ string, limit int) ([]catalog.Track, error) {
	out := make([]catalog.Track, 0, limit)
	for i := range min(limit, 20) {
		out = append(out, catalog.Track{
			Provider: "fake", ID: fmt.Sprintf("t%d", i),
			Title: fmt.Sprintf("Track %d", i), Artist: "Band", DurationMs: 180_000,
		})
	}
	return out, nil
}

func (manyTracks) Lookup(context.Context, string) (catalog.Track, error) {
	return catalog.Track{}, catalog.ErrNotFound
}

func TestSearchPagesAndMore(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ada := h.guest("Ada")
	h.ws.SetCatalog(manyTracks{})

	// One page at a time, with More only while the catalogue can fill another.
	res, body := h.get(ada, "/room/search?q=track")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("search: %d", res.StatusCode)
	}
	if got := strings.Count(body, ">Add<"); got != 8 {
		t.Fatalf("first page has %d rows, want 8", got)
	}
	if !strings.Contains(body, "hx-get=\"/room/search?q=track&amp;show=8\"") {
		t.Fatalf("first page has no working More button: %s", body)
	}

	res, body = h.get(ada, "/room/search?q=track&show=8")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("second page: %d", res.StatusCode)
	}
	if got := strings.Count(body, ">Add<"); got != 16 {
		t.Fatalf("second page has %d rows, want 16", got)
	}

	_, body = h.get(ada, "/room/search?q=track&show=16")
	if got := strings.Count(body, ">Add<"); got != 20 {
		t.Fatalf("last page has %d rows, want 20", got)
	}
	if strings.Contains(body, ">More<") {
		t.Fatalf("More is offered after the catalogue ran out: %s", body)
	}
}

func TestQueueCoversAndToasts(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	ada := h.guest("Ada")
	p := h.party()

	// A cover only appears when the catalogue gave one; the fake has none.
	withCover := catalog.Track{Provider: "fake", ID: "cover-1", Title: "Cover Me", Artist: "Ada",
		DurationMs: 120_000, CoverURL: "https://tidal.com/browse/image/1.jpg"}
	if _, err := h.store.Request(t.Context(), p.ID, h.guestID(t, "Zoe"), withCover); err != nil {
		t.Fatal(err)
	}
	res, body := h.get(ada, "/room/queue")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("queue: %d", res.StatusCode)
	}
	if !strings.Contains(body, `class="thumb" src="https://tidal.com/browse/image/1.jpg"`) {
		t.Fatalf("queue row has no cover: %s", body)
	}

	// Adding a song answers with a toast, not inline text.
	res, body = h.postHX(ada, "/room/requests", url.Values{"track": {"f1"}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `class="toast toast-ok"`) {
		t.Fatalf("add feedback is not a toast: %d %s", res.StatusCode, body)
	}

	// Removing as the host is also a toast now; a plain form still redirects.
	queue, err := h.store.Queue(t.Context(), p.ID)
	if err != nil || len(queue) == 0 {
		t.Fatalf("queue = %v %v", queue, err)
	}
	remove := removePath(queue[0].ID)
	res, body = h.postHX(host, remove, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Removed from the queue.") {
		t.Fatalf("remove feedback is not a toast: %d %s", res.StatusCode, body)
	}
	res, _ = h.post(host, removePath(queue[1].ID), nil)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("plain remove should still redirect: %d", res.StatusCode)
	}
}

// TestLyricsForQueuedSong covers pasting lyrics before a song plays: the queue
// says which songs have none, and the requester fixes one without waiting for
// the song that is playing.
func TestLyricsForQueuedSong(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	ada := h.guest("Ada")
	bob := h.guest("Bob")
	entry := h.lyricsTestEntry(ada)
	p := h.party()
	if res, body := h.post(ada, "/room/requests", url.Values{"track": {"f4"}}); res.StatusCode != http.StatusOK {
		t.Fatalf("second request: %d %s", res.StatusCode, body)
	}
	queue, err := h.store.Queue(t.Context(), p.ID)
	if err != nil || len(queue) != 2 {
		t.Fatalf("queue = %v %v", queue, err)
	}
	waiting := queue[1]
	if waiting.State != party.EntryWaiting || waiting.Title != "I Will Survive" {
		t.Fatalf("second entry = %+v", waiting)
	}

	// With no lyrics the queue offers the paste button for the requester only.
	if ok, err := h.store.AttachLyrics(t.Context(), p.ID, waiting.ID, lyrics.NotFound, `{"status":"not_found"}`, ""); err != nil || !ok {
		t.Fatalf("attach not_found: %v %v", ok, err)
	}
	_, body := h.get(ada, "/room/queue")
	want := fmt.Sprintf(`data-entry="%d"`, waiting.ID)
	if !strings.Contains(body, want) || !strings.Contains(body, "lyric-badge missing") {
		t.Fatalf("queue has no paste button for the queued song: %s", body)
	}
	_, body = h.get(bob, "/room/queue")
	if strings.Contains(body, want) {
		t.Fatalf("another guest was offered the paste button: %s", body)
	}

	// The requester is told, persistently, that one of their songs has no
	// lyrics; the nag names the songs so a dismissal can be remembered.
	_, body = h.get(ada, "/room/queue")
	if !strings.Contains(body, `data-lyrics-nag="`+fmt.Sprint(waiting.ID)+`"`) ||
		!strings.Contains(body, "No lyrics yet for 1 of your songs") {
		t.Fatalf("queue has no missing-lyrics nag: %s", body)
	}
	_, body = h.get(bob, "/room/queue")
	if strings.Contains(body, "data-lyrics-nag") {
		t.Fatalf("another guest got the nag for a song that is not theirs: %s", body)
	}

	// Pasting for the queued song does not rewind the line of the song playing.
	plain := `{"status":"plain_only","plain":"one\ntwo"}`
	if ok, err := h.store.AttachLyrics(t.Context(), p.ID, entry.ID, lyrics.PlainOnly, plain, ""); err != nil || !ok {
		t.Fatalf("attach plain: %v %v", ok, err)
	}
	if res, _ := h.post(ada, "/room/lyrics/line", url.Values{"play": {"1"}, "dir": {"1"}}); res.StatusCode != http.StatusNoContent {
		t.Fatalf("next line: %d", res.StatusCode)
	}
	res, _ := h.post(bob, "/room/lyrics/paste", url.Values{"entry": {fmt.Sprint(waiting.ID)}, "text": {"hijack"}})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("another guest pasted for a queued song: %d", res.StatusCode)
	}
	res, body = h.post(ada, "/room/lyrics/paste", url.Values{"entry": {fmt.Sprint(waiting.ID)}, "text": {"hold on\nstay alive"}})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("paste for a queued song: %d %s", res.StatusCode, body)
	}
	if line := h.lyricLine(); line != 1 {
		t.Fatalf("queued paste moved the playing cursor to %d", line)
	}
	_, body = h.get(ada, "/room/queue")
	if !strings.Contains(body, "lyric-badge plain") || strings.Contains(body, "lyric-badge missing") {
		t.Fatalf("queued song does not show plain lyrics: %s", body)
	}
	if strings.Contains(body, "data-lyrics-nag") {
		t.Fatalf("nag survived the paste: %s", body)
	}

	// The host may paste for anybody's song; a bad entry id is not a song.
	res, _ = h.post(host, "/room/lyrics/paste", url.Values{"entry": {"9999"}, "text": {"x\ny"}})
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("paste for an unknown entry: %d", res.StatusCode)
	}
	if res, body := h.post(host, "/room/lyrics/paste", url.Values{"entry": {fmt.Sprint(waiting.ID)}, "text": {"one\ntwo"}}); res.StatusCode != http.StatusOK {
		t.Fatalf("host paste for a queued song: %d %s", res.StatusCode, body)
	}
}

func TestStartPartyNeedsAnOutput(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	// MA is configured but no player is chosen yet: the host picks one here.
	h.ws.SetOutputPicker(OutputPicker{
		Name: func() string { return "" },
		List: func(context.Context) ([]OutputOption, error) {
			return []OutputOption{{ID: "p1", Name: "Kitchen"}}, nil
		},
	})
	host := h.host()
	res, body := h.get(host, "/host")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "none selected") {
		t.Fatalf("host home should say no output is selected: %d %s", res.StatusCode, body)
	}
	res, body = h.post(host, "/host/start-party", nil)
	if res.StatusCode != http.StatusConflict || !strings.Contains(body, "Pick the room output") {
		t.Fatalf("start party without an output: %d %s", res.StatusCode, body)
	}
	if _, err := h.store.Party(t.Context()); !errors.Is(err, party.ErrNoParty) {
		t.Fatalf("party was created without an output: %v", err)
	}
}

func TestHostSkipNamesTheAttempt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	host := h.host()
	h.post(host, "/host/start-party", nil)
	ada := h.guest("Ada")
	h.post(ada, "/room/requests", url.Values{"track": {"f1"}})
	h.post(ada, "/room/requests", url.Values{"track": {"f2"}})
	res, _ := h.post(host, "/host/play", nil)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("play: %d", res.StatusCode)
	}
	p := h.party()
	current := fmt.Sprintf("%d", p.ActivePlay)

	// The controls are inside the refreshed fragment, so a phone that has been
	// open across a song change still sends the current attempt.
	res, body := h.get(host, "/host/live")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `name="play" value="`+current+`"`) {
		t.Fatalf("host live has no attempt in the skip form: %s", body)
	}

	res, _ = h.post(host, "/host/skip", url.Values{"play": {current}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("skip: %d", res.StatusCode)
	}
	cur, err := h.store.CurrentEntry(t.Context(), p.ID)
	if err != nil || cur == nil || cur.Title != "Bohemian Rhapsody" {
		t.Fatalf("current after skip = %+v %v", cur, err)
	}

	// A second tap carrying the attempt that just ended is stale: the song the
	// host was looking at is gone, so the new one is not consumed as well.
	res, body = h.post(host, "/host/skip", url.Values{"play": {current}})
	if res.StatusCode != http.StatusConflict || !strings.Contains(body, "already changed") {
		t.Fatalf("stale skip: %d %s", res.StatusCode, body)
	}
	cur, _ = h.store.CurrentEntry(t.Context(), p.ID)
	if cur == nil || cur.Title != "Bohemian Rhapsody" {
		t.Fatalf("stale skip moved the queue: %+v", cur)
	}
}
