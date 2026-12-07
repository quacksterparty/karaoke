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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/a-h/templ"
	qrcode "github.com/skip2/go-qrcode"

	"quackster/internal/catalog"
	"quackster/internal/lyrics"
	"quackster/internal/party"
)

type Config struct {
	PublicURL  string
	HostSecret string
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
	cfg     Config
	origin  string
	store   *party.Store
	engine  *party.Engine
	limiter *limiter
	static  fs.FS

	mu  sync.RWMutex
	cat catalog.Catalog
	out OutputPicker

	lyrics LyricsWorker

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
	loopback := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"
	if u.Scheme != "https" && !loopback {
		return nil, fmt.Errorf("PUBLIC_URL %q must be https so session cookies are secure", cfg.PublicURL)
	}
	if cfg.HostSecret == "" {
		return nil, errors.New("HOST_SECRET must be set")
	}
	return &Server{
		cfg:     cfg,
		origin:  u.Scheme + "://" + u.Host,
		store:   store,
		engine:  engine,
		cat:     cat,
		limiter: newLimiter(),
		static:  static,
	}, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /static/", cacheStatic(http.StripPrefix("/static/", http.FileServerFS(s.static))))
	mux.HandleFunc("GET /", s.home)
	mux.HandleFunc("GET /join/{invite}", s.joinPage)
	mux.HandleFunc("POST /join/{invite}", s.joinSubmit)
	mux.HandleFunc("GET /room", s.roomPage)
	mux.HandleFunc("GET /room/queue", s.roomQueue)
	mux.HandleFunc("GET /room/search", s.roomSearch)
	mux.HandleFunc("POST /room/requests", s.roomRequest)
	mux.HandleFunc("POST /room/requests/{id}/boost", s.roomBoost)
	mux.HandleFunc("GET /host", s.hostPage)
	mux.HandleFunc("GET /host/live", s.hostLive)
	mux.HandleFunc("POST /host/login", s.hostLogin)
	mux.HandleFunc("POST /host/start-party", s.hostStartParty)
	mux.HandleFunc("POST /host/play", s.hostAction(s.hostPlay))
	mux.HandleFunc("POST /host/pause", s.hostAction(s.hostPause))
	mux.HandleFunc("POST /host/skip", s.hostAction(s.hostSkip))
	mux.HandleFunc("POST /host/end-party", s.hostAction(s.hostEndParty))
	mux.HandleFunc("POST /host/requests/{id}/remove", s.hostAction(s.hostRemove))
	mux.HandleFunc("POST /host/output", s.hostSelectOutput)
	mux.HandleFunc("POST /stage/qr", s.stageQR)
	mux.HandleFunc("GET /stage", s.stagePage)
	mux.HandleFunc("GET /stage/state", s.stageState)
	mux.HandleFunc("GET /events", s.events)
	mux.HandleFunc("GET /room/now", s.roomNow)
	mux.HandleFunc("POST /room/lyrics/line", s.lyricsLine)
	mux.HandleFunc("POST /room/lyrics/paste", s.lyricsPaste)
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
				http.Error(w, fmt.Sprintf("bad origin: got %q, expected %q — PUBLIC_URL must match the address bar",
					got, s.origin), http.StatusForbidden)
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
		// Secure off loopback: PUBLIC_URL is https there, and a Secure cookie
		// would be dropped by browsers still on http://localhost.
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

// --- join ---

func (s *Server) joinPage(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.PartyByInvite(r.Context(), r.PathValue("invite"))
	if err != nil {
		s.render(w, r, http.StatusNotFound, joinData{Err: "That invite link is not valid. Ask your host for a fresh QR."})
		return
	}
	if _, _, ok := s.guestSession(r); ok {
		http.Redirect(w, r, "/room", http.StatusSeeOther)
		return
	}
	s.render(w, r, http.StatusOK, joinData{Invite: p.Invite})
}

func (s *Server) joinSubmit(w http.ResponseWriter, r *http.Request) {
	if !s.limiter.allow("join:"+s.clientIP(r), 10, time.Minute) {
		http.Error(w, "too many attempts", http.StatusTooManyRequests)
		return
	}
	p, err := s.store.PartyByInvite(r.Context(), r.PathValue("invite"))
	if err != nil {
		s.render(w, r, http.StatusNotFound, joinData{Err: "That invite link is not valid. Ask your host for a fresh QR."})
		return
	}
	if _, _, ok := s.guestSession(r); ok {
		http.Redirect(w, r, "/room", http.StatusSeeOther)
		return
	}
	name := r.FormValue("name")
	g, err := s.store.Join(r.Context(), p.ID, name)
	if errors.Is(err, party.ErrNameTaken) {
		s.render(w, r, http.StatusConflict, joinData{
			Invite: p.Invite, Name: name,
			Err: "That name is taken in this party. Pick another.",
		})
		return
	}
	if errors.Is(err, party.ErrBadName) {
		s.render(w, r, http.StatusBadRequest, joinData{
			Invite: p.Invite, Name: name,
			Err: "Enter a name of 1 to 32 characters.",
		})
		return
	}
	if err != nil {
		// Not the guest's fault: a bad name must not hide a broken store.
		s.fail(w, err)
		return
	}
	tok, err := s.store.NewSession(r.Context(), "guest", p.ID, g.ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.setCookie(w, guestCookie, tok)
	http.Redirect(w, r, "/room", http.StatusSeeOther)
}

// Search shows one page at a time; More asks for one page more.
const (
	searchPage     = 8
	maxSearchShown = 6 * searchPage
)

// --- guest room ---

func (s *Server) roomPage(w http.ResponseWriter, r *http.Request) {
	sess, p, ok := s.guestSession(r)
	if !ok {
		http.Error(w, "Open your party invite link to join the queue.", http.StatusForbidden)
		return
	}
	queue, err := s.store.Queue(r.Context(), p.ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	cur, err := s.store.CurrentEntry(r.Context(), p.ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.render(w, r, http.StatusOK, roomData{
		Player: sess.GuestName,
		Party:  p,
		Queue:  queue,
		Now:    s.now(r.Context(), cur, p, sess),
		Me:     sess.GuestID,
		Spent:  sess.BoostSpent,
	})
}

func (s *Server) roomQueue(w http.ResponseWriter, r *http.Request) {
	sess, p, ok := s.guestSession(r)
	if !ok {
		http.Error(w, "not signed in", http.StatusForbidden)
		return
	}
	queue, err := s.store.Queue(r.Context(), p.ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.render(w, r, http.StatusOK, queueData{Queue: queue, Me: sess.GuestID, Spent: sess.BoostSpent, OOB: true})
}

func (s *Server) roomSearch(w http.ResponseWriter, r *http.Request) {
	if !s.limiter.allow("search:"+s.clientIP(r), 60, time.Minute) {
		http.Error(w, "slow down", http.StatusTooManyRequests)
		return
	}
	if _, _, ok := s.guestSession(r); !ok {
		http.Error(w, "not signed in", http.StatusForbidden)
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	// Providers want a bounded query; cut on a rune boundary so a multi-byte
	// name is not sliced into invalid UTF-8.
	if runes := []rune(q); len(runes) > 80 {
		q = string(runes[:80])
	}
	if len(q) < 2 {
		s.render(w, r, http.StatusOK, searchData{Query: q})
		return
	}
	// show is how many results the caller already has; one "More" grows the
	// request by a page. Providers page by limit, so the slice is the same call.
	show, _ := strconv.Atoi(r.URL.Query().Get("show"))
	show = min(max(show, 0), maxSearchShown)
	want := show + searchPage
	results, err := s.catalog().Search(r.Context(), q, want)
	if err != nil {
		slog.Warn("search failed", "query", q, "err", err)
		s.render(w, r, http.StatusOK, searchData{Query: q, Err: "Search is unavailable right now."})
		return
	}
	s.render(w, r, http.StatusOK, searchData{Query: q, Results: results, More: len(results) == want})
}

func (s *Server) roomRequest(w http.ResponseWriter, r *http.Request) {
	if !s.limiter.allow("request:"+s.clientIP(r), 30, time.Minute) {
		http.Error(w, "slow down", http.StatusTooManyRequests)
		return
	}
	sess, p, ok := s.guestSession(r)
	if !ok {
		http.Error(w, "not signed in", http.StatusForbidden)
		return
	}
	track, err := s.catalog().Lookup(r.Context(), r.FormValue("track"))
	if err != nil {
		http.Error(w, "unknown track", http.StatusBadRequest)
		return
	}
	entry, err := s.store.Request(r.Context(), p.ID, sess.GuestID, track)
	if err != nil {
		s.render(w, r, http.StatusConflict, noticeData{Message: requestError(err)})
		return
	}
	if s.lyrics != nil {
		// Never blocks the request: the worker owns the network call.
		s.lyrics.Enqueue(lyrics.Job{PartyID: p.ID, EntryID: entry.ID, Track: lyrics.Track{
			Provider: track.Provider, ID: track.ID, Title: track.Title, Artist: track.Artist,
			Album: track.Album, DurationMs: track.DurationMs,
		}})
	}
	// A song queued while nothing was playing starts by itself; with a song
	// already parked this only nudges the engine, which leaves it alone.
	s.engine.Wake()
	w.Header().Set("HX-Trigger", "queue-updated, song-added")
	s.render(w, r, http.StatusOK, noticeData{OK: true, Message: "Added " + track.Title + " to the queue."})
}

func requestError(err error) string {
	switch {
	case errors.Is(err, party.ErrTooManyWaiting):
		return "You already have 3 songs waiting. Wait for one to play."
	case errors.Is(err, party.ErrDuplicateSong):
		return "That song is already in the queue."
	default:
		return "Could not add that song."
	}
}

func (s *Server) roomBoost(w http.ResponseWriter, r *http.Request) {
	sess, p, ok := s.guestSession(r)
	if !ok {
		http.Error(w, "not signed in", http.StatusForbidden)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := s.store.Boost(r.Context(), p.ID, sess.GuestID, id); err != nil {
		s.render(w, r, http.StatusConflict, noticeData{Message: boostError(err)})
		return
	}
	msg := "Your song moves to the front of the queue."
	if queue, err := s.store.Queue(r.Context(), p.ID); err == nil {
		for _, e := range queue {
			if e.ID == id {
				msg = "Boosted " + e.Title + " to the front of the queue."
			}
		}
	}
	w.Header().Set("HX-Trigger", "queue-updated")
	s.render(w, r, http.StatusOK, noticeData{OK: true, Message: msg})
}

func boostError(err error) string {
	switch {
	case errors.Is(err, party.ErrBoostSpent):
		return "You already used your boost this party."
	case errors.Is(err, party.ErrNotYourEntry):
		return "You can only boost your own song."
	default:
		return "That song can no longer be boosted."
	}
}

// --- host ---

func (s *Server) hostPage(w http.ResponseWriter, r *http.Request) {
	if !s.hostSession(r) {
		s.render(w, r, http.StatusOK, hostLoginData{})
		return
	}
	s.hostDashboard(w, r)
}

func (s *Server) hostHome(r *http.Request, msg string) hostHomeData {
	return hostHomeData{Output: s.outputName(), OutputID: s.outputID(), Outputs: s.hostOutputs(r), Err: msg}
}

// outputID is the player the room is on. The host page marks the selected row
// by id, not name: two players can share a display name.
func (s *Server) outputID() string {
	if current := s.picker().Current; current != nil {
		return current()
	}
	return ""
}

// hostOutputs lists the usable players.
func (s *Server) hostOutputs(r *http.Request) []OutputOption {
	picker := s.picker()
	if picker.List == nil {
		return nil
	}
	opts, err := picker.List(r.Context())
	if err != nil {
		slog.Warn("listing players failed", "err", err)
		return nil
	}
	return opts
}

func (s *Server) hostDashboard(w http.ResponseWriter, r *http.Request) {
	s.renderHostDash(w, r, http.StatusOK, "")
}

// renderHostDash is the one host dashboard renderer: a failed action answers
// 409 with the message in the same page the host was looking at.
func (s *Server) renderHostDash(w http.ResponseWriter, r *http.Request, status int, errMsg string) {
	p := s.partyOrNil(r.Context())
	if p == nil {
		s.render(w, r, http.StatusOK, s.hostHome(r, errMsg))
		return
	}
	queue, err := s.store.Queue(r.Context(), p.ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	cur, err := s.store.CurrentEntry(r.Context(), p.ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.render(w, r, status, hostDashData{
		Party:    p,
		JoinURL:  s.joinURL(p),
		Queue:    queue,
		Now:      s.now(r.Context(), cur, p, nil),
		QR:       s.qr(s.joinURL(p)),
		Output:   s.outputName(),
		OutputID: s.outputID(),
		Outputs:  s.hostOutputs(r),
		Err:      errMsg,
	})
}

// hostLive is the polling fragment for the host page: state, now playing and
// the queue, so a skip from a phone shows up without a manual reload.
func (s *Server) hostLive(w http.ResponseWriter, r *http.Request) {
	if !s.hostSession(r) {
		http.Error(w, "host only", http.StatusForbidden)
		return
	}
	s.render(w, r, http.StatusOK, s.hostLiveData(r))
}

func (s *Server) hostLiveData(r *http.Request) hostLiveData {
	p := s.partyOrNil(r.Context())
	if p == nil {
		return hostLiveData{}
	}
	d := hostLiveData{Party: p}
	if queue, err := s.store.Queue(r.Context(), p.ID); err == nil {
		d.Queue = queue
	}
	if cur, err := s.store.CurrentEntry(r.Context(), p.ID); err == nil {
		d.Now = s.now(r.Context(), cur, p, nil)
		// The host may drive any song's lines (lyricControl allows it), so it
		// gets the same buttons the requester sees.
		d.Now.CanEdit = true
	}
	return d
}

func (s *Server) hostLogin(w http.ResponseWriter, r *http.Request) {
	if !s.limiter.allow("host:"+s.clientIP(r), 5, time.Minute) {
		http.Error(w, "too many attempts", http.StatusTooManyRequests)
		return
	}
	if !party.SecretMatch(r.FormValue("secret"), s.cfg.HostSecret) {
		s.render(w, r, http.StatusUnauthorized, hostLoginData{Err: "Wrong secret."})
		return
	}
	tok, err := s.store.NewSession(r.Context(), "host", 0, 0)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.setCookie(w, hostCookie, tok)
	http.Redirect(w, r, "/host", http.StatusSeeOther)
}

// hostAction wraps host-only mutations: auth, party lookup, then the action.
// A page fragment gets its result as a toast; a plain form keeps the redirect.
func (s *Server) hostAction(fn func(*http.Request, *party.Party) (string, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.hostSession(r) {
			http.Error(w, "host only", http.StatusForbidden)
			return
		}
		p := s.partyOrNil(r.Context())
		if p == nil {
			http.Redirect(w, r, "/host", http.StatusSeeOther)
			return
		}
		done, err := fn(r, p)
		if err != nil {
			slog.Warn("host action failed", "party_id", p.ID, "err", err)
			if isHtmx(r) {
				s.render(w, r, http.StatusConflict, noticeData{Message: actionError(err)})
				return
			}
			s.renderHostDash(w, r, http.StatusConflict, actionError(err))
			return
		}
		if isHtmx(r) {
			s.render(w, r, http.StatusOK, noticeData{OK: true, Message: done})
			return
		}
		http.Redirect(w, r, "/host", http.StatusSeeOther)
	}
}

func isHtmx(r *http.Request) bool { return r.Header.Get("HX-Request") == "true" }

// stageQR saves where the host dragged and how they sized the invite QR.
func (s *Server) stageQR(w http.ResponseWriter, r *http.Request) {
	if !s.hostSession(r) {
		http.Error(w, "host only", http.StatusForbidden)
		return
	}
	x, errX := strconv.Atoi(r.FormValue("x"))
	y, errY := strconv.Atoi(r.FormValue("y"))
	size, errSize := strconv.Atoi(r.FormValue("size"))
	notANumber := errX != nil || errY != nil || errSize != nil
	farOffScreen := x < 0 || y < 0 || x > 10000 || y > 10000
	if notANumber || farOffScreen || size < 60 || size > 600 {
		http.Error(w, "bad qr geometry", http.StatusBadRequest)
		return
	}
	for key, value := range map[string]int{"qr_x": x, "qr_y": y, "qr_size": size} {
		if err := s.store.SetSetting(r.Context(), key, strconv.Itoa(value)); err != nil {
			s.fail(w, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) hostSelectOutput(w http.ResponseWriter, r *http.Request) {
	if !s.hostSession(r) {
		http.Error(w, "host only", http.StatusForbidden)
		return
	}
	if p := s.partyOrNil(r.Context()); p != nil && p.CurrentEntry.Valid {
		slog.Info("host is moving the output mid-party", "party_id", p.ID, "player", r.FormValue("player"))
	}
	picker := s.picker()
	if picker.Select == nil {
		http.Error(w, "output cannot be changed here", http.StatusBadRequest)
		return
	}
	name, err := picker.Select(r.Context(), r.FormValue("player"))
	if err != nil {
		slog.Warn("output select failed", "player", r.FormValue("player"), "err", err)
		s.render(w, r, http.StatusConflict, s.hostHome(r, "Could not use that output. Pick another."))
		return
	}
	if err := s.store.SaveOutput(r.Context(), r.FormValue("player"), name); err != nil {
		s.fail(w, err)
		return
	}
	http.Redirect(w, r, "/host", http.StatusSeeOther)
}

func actionError(err error) string {
	switch {
	case errors.Is(err, party.ErrStale):
		return "That song already changed. Press Skip again."
	case errors.Is(err, party.ErrNotRunning):
		return "Nothing is playing right now."
	case errors.Is(err, party.ErrNoOutput):
		return "Pick the room output on the host page first."
	default:
		return "Playback did not start. Check the target and try again."
	}
}

// hostStartParty is the one host action that runs before a party exists.
func (s *Server) hostStartParty(w http.ResponseWriter, r *http.Request) {
	if !s.hostSession(r) {
		http.Error(w, "host only", http.StatusForbidden)
		return
	}
	// Nothing can play without a room output, and the picker lives on this page.
	if picker := s.picker(); picker.Name != nil && picker.Name() == "" {
		s.render(w, r, http.StatusConflict, s.hostHome(r, "Pick the room output first."))
		return
	}
	if _, err := s.store.EnsureParty(r.Context()); err != nil {
		s.fail(w, err)
		return
	}
	http.Redirect(w, r, "/host", http.StatusSeeOther)
}

func (s *Server) hostPlay(r *http.Request, p *party.Party) (string, error) {
	if err := s.engine.Resume(r.Context(), p.ID); err != nil {
		return "", err
	}
	return "Playing.", nil
}

func (s *Server) hostPause(r *http.Request, p *party.Party) (string, error) {
	if err := s.engine.Pause(r.Context(), p.ID); err != nil {
		return "", err
	}
	return "Paused.", nil
}

func (s *Server) hostSkip(r *http.Request, p *party.Party) (string, error) {
	// The host page sends the attempt it was showing; a missing one means "skip
	// whatever is current" (an old page or a plain form).
	play, _ := strconv.ParseInt(r.FormValue("play"), 10, 64)
	if err := s.engine.Skip(r.Context(), p.ID, play); err != nil {
		return "", err
	}
	return "Skipped.", nil
}

func (s *Server) hostEndParty(r *http.Request, p *party.Party) (string, error) {
	if err := s.engine.End(r.Context(), p.ID); err != nil {
		return "", err
	}
	return "Party ended.", nil
}

func (s *Server) hostRemove(r *http.Request, p *party.Party) (string, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return "", err
	}
	if err := s.store.Remove(r.Context(), p.ID, id, 0, true); err != nil {
		return "", err
	}
	return "Removed from the queue.", nil
}

// --- stage ---

func (s *Server) stagePage(w http.ResponseWriter, r *http.Request) {
	if !s.hostSession(r) {
		http.Error(w, "host only", http.StatusForbidden)
		return
	}
	s.render(w, r, http.StatusOK, stagePageView{})
}

// --- helpers ---

func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, comp templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := comp.Render(r.Context(), w); err != nil {
		slog.Error("render failed", "path", r.URL.Path, "err", err)
	}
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
