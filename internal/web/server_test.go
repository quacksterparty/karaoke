package web

import (
	"io"
	"io/fs"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"go.uber.org/goleak"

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
	store, err := party.Open(filepath.Join(t.TempDir(), "web.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	target := party.NewFakeTarget()
	t.Cleanup(target.Close)
	engine := party.NewEngine(store, target)
	ws, err := New(Config{PublicURL: testOrigin, HostSecret: "s3cret"}, store, engine, catalog.NewFake(), StaticFS())
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, store: store, engine: engine, ws: ws}
	// A built binary always has the shell; the unbuilt case is its own test.
	h.useApp(fixtureApp())
	srv := httptest.NewServer(ws.Handler())
	t.Cleanup(srv.Close)
	h.srv = srv
	return h
}

// fixtureApp is a stand-in build: a Go test needs no npm run.
func fixtureApp() fstest.MapFS {
	return fstest.MapFS{
		"index.html": &fstest.MapFile{
			Data: []byte(`<!doctype html><script type="module" src="/assets/app.js"></script>`),
		},
		"assets/app.js": &fstest.MapFile{Data: []byte("export {};")},
	}
}

func (h *harness) useApp(files fs.FS) {
	h.ws.app = files
	if files == nil {
		h.ws.appFiles = nil
		return
	}
	h.ws.appFiles = http.FileServerFS(files)
}

func (h *harness) client() *http.Client {
	jar, err := cookiejar.New(nil)
	if err != nil {
		h.t.Fatal(err)
	}
	return &http.Client{
		// Use this server's transport so parallel server cleanup cannot close
		// another test's connection through http.DefaultTransport.
		Transport:     h.srv.Client().Transport,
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
	return res, readBody(h.t, res)
}

func readBody(t *testing.T, res *http.Response) string {
	t.Helper()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func (h *harness) host() *http.Client {
	h.t.Helper()
	c := h.client()
	res, data := h.apiDo(c, "POST", "/host/login", `{"secret":"s3cret"}`)
	if res.StatusCode != http.StatusOK {
		h.t.Fatalf("host login: %d %s", res.StatusCode, data)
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
	return h.apiJoin(h.party().Invite, name)
}

// lyricsTestEntry queues one song and starts it, for the lyric and stage reads
// that need a current attempt.
func (h *harness) lyricsTestEntry(c *http.Client) *party.Entry {
	h.t.Helper()
	p := h.party()
	if res, data := h.apiDo(c, "POST", "/room/requests", `{"track_id":"f3"}`); res.StatusCode != http.StatusOK {
		h.t.Fatalf("request for lyrics test: %d %s", res.StatusCode, data)
	}
	host := h.host()
	if res, data := h.apiDo(host, "POST", "/host/play", ""); res.StatusCode != http.StatusOK {
		h.t.Fatalf("play for lyrics test: %d %s", res.StatusCode, data)
	}
	cur, err := h.store.CurrentEntry(h.t.Context(), p.ID)
	if err != nil || cur == nil {
		h.t.Fatalf("current entry: %v %v", cur, err)
	}
	return cur
}

// TestStrangerGetsNoPartyData: the guarded page routes keep their refusal, and
// a forged guest cookie reaches nothing.
func TestStrangerGetsNoPartyData(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.guest("Ada")
	stranger := h.client()

	res, _ := h.get(stranger, "/room")
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("room without cookie: %d", res.StatusCode)
	}
	res, _ = h.get(stranger, "/stage")
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("stage without host: %d", res.StatusCode)
	}
	res, _ = h.get(stranger, "/join/nope")
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("bad invite: %d", res.StatusCode)
	}
	if res, _ := h.get(stranger, "/host"); res.StatusCode != http.StatusOK {
		t.Fatalf("host login screen: %d", res.StatusCode)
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

func TestLANHTTPOptIn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		origin    string
		optIn     bool
		wantError bool
		secure    bool
	}{
		{name: "loopback", origin: "http://127.0.0.1:8080"},
		{name: "LAN requires opt-in", origin: "http://192.168.1.20:8080", wantError: true},
		{name: "private LAN", origin: "http://192.168.1.20:8080", optIn: true},
		{name: "public address refused", origin: "http://1.1.1.1", optIn: true, wantError: true},
		{name: "other schemes refused", origin: "ftp://localhost", optIn: true, wantError: true},
		{name: "HTTPS stays secure", origin: "https://karaoke.example", optIn: true, secure: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, err := New(Config{
				PublicURL:         tc.origin,
				HostSecret:        "dev",
				AllowInsecureHTTP: tc.optIn,
			}, nil, nil, nil, nil)
			if tc.wantError {
				if err == nil {
					t.Fatal("expected an invalid public origin to be rejected")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			handler := server.secure(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				server.setCookie(w, hostCookie, "session")
				w.WriteHeader(http.StatusNoContent)
			}))
			req := httptest.NewRequest(http.MethodPost, tc.origin+"/api/v1/host/login", nil)
			req.Header.Set("Origin", tc.origin)
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			cookies := res.Result().Cookies()
			if res.Code != http.StatusNoContent || len(cookies) != 1 {
				t.Fatalf("same-origin post: status %d, cookies %d", res.Code, len(cookies))
			}
			cookie := cookies[0]
			if cookie.Secure != tc.secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode {
				t.Fatalf("wrong session protections: %v", cookie)
			}

			req.Header.Set("Origin", "http://other.example")
			res = httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != http.StatusForbidden {
				t.Fatalf("cross-origin response = %d, want 403", res.Code)
			}
		})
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
