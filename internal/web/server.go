// Package web serves the host console, the guest room and the lyric stage over
// HTTP. Handlers read and mutate the party through party.Store and never own
// playback state themselves.
package web

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"quackster/internal/catalog"
	"quackster/internal/lyrics"
	"quackster/internal/party"
)

type Config struct {
	PublicURL         string
	HostSecret        string
	AllowInsecureHTTP bool
}

// OutputOption is one selectable playback target.
type OutputOption struct {
	ID   string
	Name string
}

// OutputPicker is the host-side choice of playback target: the current name and
// player id, the usable players, and the switch. Zero means the fake player is
// in use, which hides the picker.
type OutputPicker struct {
	Name    func() string
	Current func() string
	List    func(ctx context.Context) ([]OutputOption, error)
	Select  func(ctx context.Context, playerID string) (string, error)
}

// SetOutputPicker wires the player list and the switch between party outputs.
func (s *Server) SetOutputPicker(p OutputPicker) {
	s.mu.Lock()
	s.out = p
	s.mu.Unlock()
}

func (s *Server) picker() OutputPicker {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.out
}

type Server struct {
	cfg      Config
	origin   string
	store    *party.Store
	engine   *party.Engine
	limiter  *limiter
	static   fs.FS
	app      fs.FS
	appFiles http.Handler
	mu       sync.RWMutex
	cat      catalog.Catalog
	out      OutputPicker
	lyrics   LyricsWorker

	// qrData is the invite QR for qrURL. The stage polls every 500 ms and only a
	// new party changes the invite, so the PNG is encoded once per party.
	qrMu   sync.Mutex
	qrURL  string
	qrData string
}

// LyricsWorker looks up lyrics off the request path.
type LyricsWorker interface {
	Enqueue(job lyrics.Job)
}

// SetLyrics wires the lookup worker. Without it, songs stay "looking up".
func (s *Server) SetLyrics(w LyricsWorker) {
	s.lyrics = w
}

func New(cfg Config, store *party.Store, engine *party.Engine, cat catalog.Catalog, static fs.FS) (*Server, error) {
	u, err := url.Parse(cfg.PublicURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("PUBLIC_URL must be an absolute URL, got %q", cfg.PublicURL)
	}
	if u.Path != "" && u.Path != "/" {
		return nil, errors.New("PUBLIC_URL must not have a path")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("PUBLIC_URL must use http or https")
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	loopback := host == "localhost" || ip.IsLoopback()
	if cfg.HostSecret == "" {
		return nil, errors.New("HOST_SECRET must be set")
	}
	if u.Scheme == "http" && !loopback {
		if !cfg.AllowInsecureHTTP || !ip.IsPrivate() {
			return nil, errors.New("PUBLIC_URL requires https; ALLOW_INSECURE_HTTP=1 permits a private LAN IP")
		}
		slog.Warn("serving cleartext LAN HTTP: host password and session cookies are not encrypted",
			"public_url", cfg.PublicURL)
	}
	srv := &Server{
		cfg:     cfg,
		origin:  u.Scheme + "://" + u.Host,
		store:   store,
		engine:  engine,
		cat:     cat,
		limiter: newLimiter(),
		static:  static,
	}
	if app, ok := appFS(); ok {
		srv.app = app
		srv.appFiles = http.FileServerFS(app)
	}
	return srv, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /static/", cacheStatic(http.StripPrefix("/static/", http.FileServerFS(s.static))))
	// Exact root only: an unknown path is a 404, not a redirect or a shell.
	mux.HandleFunc("GET /{$}", s.home)
	s.apiRoutes(mux)
	s.shellRoutes(mux)
	return s.secure(mux)
}

// secure applies the request-level checks every handler relies on: origin
// validation for unsafe methods and no-store caching of party data.
func (s *Server) secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// same-origin, not no-referrer: Chrome serialises Origin as "null" on
		// form posts when the referrer policy suppresses the referrer, which
		// would break the origin check below.
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// Everything is same-origin except the TIDAL cover art and the inline
		// QR data URL. No page uses inline styles today, but the stage sets
		// element.style from script, so styles stay permissive.
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; "+
				"img-src 'self' data: https://tidal.com https://*.tidal.com; "+
				"connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		if strings.HasPrefix(s.origin, "https://") {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		}
		// Only an existing hashed asset may override the default no-store.
		if !strings.HasPrefix(r.URL.Path, "/static/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead:
		default:
			// Fail closed: a missing Origin is rejected, not treated as same-origin.
			if got := r.Header.Get("Origin"); got != s.origin {
				slog.Warn("rejected cross-origin mutation; set PUBLIC_URL to the URL you open",
					"method", r.Method, "origin", got, "expected", s.origin)
				msg := fmt.Sprintf("bad origin: got %q, expected %q — PUBLIC_URL must match the address bar",
					got, s.origin)
				if strings.HasPrefix(r.URL.Path, apiPrefix) {
					writeAPIError(w, http.StatusForbidden, "bad_origin", msg)
					return
				}
				http.Error(w, msg, http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// cacheStatic makes assets revalidate instead of trusting an hour-old copy:
// ES modules import each other by plain relative path, so a version query on
// the entry script does not reach nested imports.
func cacheStatic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		next.ServeHTTP(w, r)
	})
}

const guestCookie = "qk_guest"
const hostCookie = "qk_host"

func (s *Server) setCookie(w http.ResponseWriter, name, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		// Keep HTTPS cookies secure even if the LAN HTTP opt-in is set.
		Secure:   strings.HasPrefix(s.origin, "https://"),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) hostSession(r *http.Request) bool {
	c, err := r.Cookie(hostCookie)
	if err != nil {
		return false
	}
	sess, ok := s.store.LookupSession(r.Context(), c.Value)
	return ok && sess.Kind == "host"
}

// guestSession returns the guest only when it belongs to the current party.
func (s *Server) guestSession(r *http.Request) (*party.Session, *party.Party, bool) {
	c, err := r.Cookie(guestCookie)
	if err != nil {
		return nil, nil, false
	}
	sess, ok := s.store.LookupSession(r.Context(), c.Value)
	if !ok || sess.Kind != "guest" {
		return nil, nil, false
	}
	p, err := s.store.Party(r.Context())
	if err != nil || p.ID != sess.PartyID {
		return nil, nil, false
	}
	return sess, p, true
}

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.guestSession(r); ok {
		http.Redirect(w, r, "/room", http.StatusSeeOther)
		return
	}
	// No party data for strangers: only the host page is reachable.
	http.Redirect(w, r, "/host", http.StatusSeeOther)
}

func (s *Server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) joinURL(p *party.Party) string {
	return s.origin + "/join/" + p.Invite
}

// qr renders the invite as a data URL. The stage polls every 500 ms, so the
// PNG is encoded once per invite instead of once per poll.
func (s *Server) qr(rawURL string) string {
	s.qrMu.Lock()
	defer s.qrMu.Unlock()
	if s.qrURL == rawURL {
		return s.qrData
	}
	s.qrURL, s.qrData = rawURL, ""
	png, err := qrcode.Encode(rawURL, qrcode.Medium, 560)
	if err != nil {
		slog.Error("invite qr encode failed", "err", err)
		return ""
	}
	s.qrData = "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	return s.qrData
}

func (s *Server) partyOrNil(ctx context.Context) *party.Party {
	p, err := s.store.Party(ctx)
	if err != nil {
		return nil
	}
	return p
}

// outputID is the player the room is on. The host page marks the selected row
// by id, not name: two players can share a display name.
func (s *Server) outputID() string {
	if current := s.picker().Current; current != nil {
		return current()
	}
	return ""
}

// SetCatalog swaps the search backend after the host picks another output.
func (s *Server) SetCatalog(c catalog.Catalog) {
	s.mu.Lock()
	s.cat = c
	s.mu.Unlock()
}

func (s *Server) catalog() catalog.Catalog {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cat
}

func (s *Server) outputName() string {
	if name := s.picker().Name; name != nil {
		if n := name(); n != "" {
			return n
		}
		// Music Assistant is configured but no player was chosen yet.
		return "none selected"
	}
	return "fake player (development)"
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	slog.Error("request failed", "err", err)
	http.Error(w, "something went wrong", http.StatusInternalServerError)
}

type limiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
}

// limiterKeys bounds the limiter's map; past it, expired keys are pruned.
const limiterKeys = 1024

func newLimiter() *limiter { return &limiter{hits: map[string][]time.Time{}} }

// allow keeps a sliding window of at most n events per key per window.
func (l *limiter) allow(key string, n int, window time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	cut := now.Add(-window)
	// One room, but every client IP seen would otherwise keep an entry for the
	// life of the process. Prune the keys whose window has emptied.
	if len(l.hits) > limiterKeys {
		for k, hits := range l.hits {
			if k != key && (len(hits) == 0 || !hits[len(hits)-1].After(cut)) {
				delete(l.hits, k)
			}
		}
	}
	kept := l.hits[key][:0]
	for _, t := range l.hits[key] {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= n {
		l.hits[key] = kept
		return false
	}
	l.hits[key] = append(kept, now)
	return true
}
