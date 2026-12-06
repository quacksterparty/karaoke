package web

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"log"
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

	// OutputName and the two hooks are nil in fake mode, which hides the picker.
	OutputName   func() string
	Outputs      func(ctx context.Context) ([]OutputOption, error)
	SelectOutput func(ctx context.Context, playerID string) (string, error)
}

// OutputOption is one selectable playback target.
type OutputOption struct {
	ID   string
	Name string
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

	lyrics LyricsWorker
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
		if !strings.HasPrefix(r.URL.Path, "/static/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead:
		default:
			// Fail closed: a missing Origin is rejected, not treated as same-origin.
			if got := r.Header.Get("Origin"); got != s.origin {
				log.Printf("rejected %s: origin %q, expected %q (set PUBLIC_URL to the URL you open)",
					r.Method, got, s.origin)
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
		next.ServeHTTP(&statusWriter{ResponseWriter: w}, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	wrote bool
}

func (s *statusWriter) WriteHeader(code int) {
	if !s.wrote && code == http.StatusOK {
		s.Header().Set("Cache-Control", "no-cache")
	}
	s.wrote = true
	s.ResponseWriter.WriteHeader(code)
}

const guestCookie = "qk_guest"
const hostCookie = "qk_host"

func (s *Server) setCookie(w http.ResponseWriter, name, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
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
	if s.hostSession(r) {
		http.Redirect(w, r, "/host", http.StatusSeeOther)
		return
	}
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

func (s *Server) qr(url string) string {
	png, err := qrcode.Encode(url, qrcode.Medium, 560)
	if err != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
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
		s.render(w, r, http.StatusConflict, joinData{Invite: p.Invite, Name: name, Err: "That name is taken in this party. Pick another."})
		return
	}
	if err != nil {
		s.render(w, r, http.StatusBadRequest, joinData{Invite: p.Invite, Name: name, Err: "Enter a name of 1 to 32 characters."})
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
	line, _, _ := s.store.PartyLyricState(r.Context(), p.ID)
	s.render(w, r, http.StatusOK, roomData{
		Player:  sess.GuestName,
		Party:   p,
		Queue:   queue,
		Current: cur,
		Me:      sess.GuestID,
		Spent:   sess.BoostSpent,
		PlayID:  p.ActivePlay,
		Cursor:  line,
		Lines:   linesOf(cur),
		Status:  statusOf(cur),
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
	s.render(w, r, http.StatusOK, queueData{Queue: queue, Me: sess.GuestID, Spent: sess.BoostSpent})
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
	if len(q) > 80 {
		q = q[:80]
	}
	if len(q) < 2 {
		s.render(w, r, http.StatusOK, searchData{Query: q})
		return
	}
	results, err := s.catalog().Search(r.Context(), q, 20)
	if err != nil {
		log.Printf("search failed: %v", err)
		s.render(w, r, http.StatusOK, searchData{Query: q, Err: "Search is unavailable right now."})
		return
	}
	s.render(w, r, http.StatusOK, searchData{Query: q, Results: results})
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
	w.Header().Set("HX-Trigger", "queue-updated")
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
	d := hostHomeData{Output: s.outputName(), Err: msg}
	if s.cfg.Outputs != nil {
		opts, err := s.cfg.Outputs(r.Context())
		if err != nil {
			d.Err = "Could not list players: " + err.Error()
		}
		d.Outputs = opts
	}
	return d
}

func (s *Server) hostDashboard(w http.ResponseWriter, r *http.Request) {
	p := s.partyOrNil(r.Context())
	if p == nil {
		s.render(w, r, http.StatusOK, s.hostHome(r, ""))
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
	line, _, _ := s.store.PartyLyricState(r.Context(), p.ID)
	s.render(w, r, http.StatusOK, hostDashData{
		Party:   p,
		JoinURL: s.joinURL(p),
		Queue:   queue,
		Current: cur,
		QR:      s.qr(s.joinURL(p)),
		Output:  s.outputName(),
		PlayID:  p.ActivePlay,
		Cursor:  line,
		Lines:   linesOf(cur),
		Status:  statusOf(cur),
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
	d := hostLiveData{Party: p, PlayID: p.ActivePlay}
	if queue, err := s.store.Queue(r.Context(), p.ID); err == nil {
		d.Queue = queue
	}
	if cur, err := s.store.CurrentEntry(r.Context(), p.ID); err == nil {
		d.Current = cur
		d.Lines = linesOf(cur)
		d.Status = statusOf(cur)
	}
	d.Cursor, _, _ = s.store.PartyLyricState(r.Context(), p.ID)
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
func (s *Server) hostAction(fn func(context.Context, *party.Party, http.ResponseWriter, *http.Request) error) http.HandlerFunc {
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
		if err := fn(r.Context(), p, w, r); err != nil {
			log.Printf("host action: %v", err)
			s.hostDashboardWithError(w, r, actionError(err))
			return
		}
		http.Redirect(w, r, "/host", http.StatusSeeOther)
	}
}

func (s *Server) hostDashboardWithError(w http.ResponseWriter, r *http.Request, msg string) {
	p := s.partyOrNil(r.Context())
	if p == nil {
		s.render(w, r, http.StatusOK, hostHomeData{})
		return
	}
	queue, _ := s.store.Queue(r.Context(), p.ID)
	cur, _ := s.store.CurrentEntry(r.Context(), p.ID)
	line, _, _ := s.store.PartyLyricState(r.Context(), p.ID)
	s.render(w, r, http.StatusConflict, hostDashData{
		Party: p, JoinURL: s.joinURL(p), Queue: queue, Current: cur, QR: s.qr(s.joinURL(p)), Err: msg,
		Output: s.outputName(), PlayID: p.ActivePlay, Cursor: line, Lines: linesOf(cur), Status: statusOf(cur),
	})
}

// stageQR saves where the host dragged and how they sized the invite QR.
func (s *Server) stageQR(w http.ResponseWriter, r *http.Request) {
	if !s.hostSession(r) {
		http.Error(w, "host only", http.StatusForbidden)
		return
	}
	x, errX := strconv.Atoi(r.FormValue("x"))
	y, errY := strconv.Atoi(r.FormValue("y"))
	size, errSize := strconv.Atoi(r.FormValue("size"))
	if errX != nil || errY != nil || errSize != nil || x < 0 || y < 0 || x > 10000 || y > 10000 || size < 60 || size > 600 {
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
	if s.partyOrNil(r.Context()) != nil {
		s.render(w, r, http.StatusConflict, s.hostHome(r, "End the party before changing the output."))
		return
	}
	if s.cfg.SelectOutput == nil {
		http.Error(w, "output cannot be changed here", http.StatusBadRequest)
		return
	}
	name, err := s.cfg.SelectOutput(r.Context(), r.FormValue("player"))
	if err != nil {
		log.Printf("select output: %v", err)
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
	if _, err := s.store.EnsureParty(r.Context()); err != nil {
		s.fail(w, err)
		return
	}
	http.Redirect(w, r, "/host", http.StatusSeeOther)
}

func (s *Server) hostPlay(ctx context.Context, p *party.Party, _ http.ResponseWriter, _ *http.Request) error {
	return s.engine.Resume(ctx, p.ID)
}

func (s *Server) hostPause(ctx context.Context, p *party.Party, _ http.ResponseWriter, _ *http.Request) error {
	return s.engine.Pause(ctx, p.ID)
}

func (s *Server) hostSkip(ctx context.Context, p *party.Party, _ http.ResponseWriter, r *http.Request) error {
	// The host page sends the attempt it was showing; a missing one means "skip
	// whatever is current" (an old page or a plain form).
	play, _ := strconv.ParseInt(r.FormValue("play"), 10, 64)
	return s.engine.Skip(ctx, p.ID, play)
}

func (s *Server) hostEndParty(ctx context.Context, p *party.Party, _ http.ResponseWriter, _ *http.Request) error {
	return s.engine.End(ctx, p.ID)
}

func (s *Server) hostRemove(ctx context.Context, p *party.Party, _ http.ResponseWriter, r *http.Request) error {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return err
	}
	return s.store.Remove(ctx, p.ID, id, 0, true)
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
		log.Printf("render: %v", err)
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
	if s.cfg.OutputName != nil {
		if name := s.cfg.OutputName(); name != "" {
			return name
		}
	}
	return "fake player (development)"
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	log.Printf("error: %v", err)
	http.Error(w, "something went wrong", http.StatusInternalServerError)
}

type limiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
}

func newLimiter() *limiter { return &limiter{hits: map[string][]time.Time{}} }

// allow keeps a sliding window of at most n events per key per window.
func (l *limiter) allow(key string, n int, window time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	cut := now.Add(-window)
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
