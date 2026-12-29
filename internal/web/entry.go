package web

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"quackster/internal/party"
	"quackster/internal/web/api"
)

// entryRefusal is a refusal the invite and host-login forms share: one status,
// code and message, so the legacy HTML and the JSON API cannot drift apart.
type entryRefusal struct {
	Status  int
	Code    string
	Message string
}

// joinResult is a completed join. Token is set only for a new guest session; a
// guest that already joined this party keeps its place and its name.
type joinResult struct {
	Session *party.Session
	Token   string
}

// joinsPerMinute is per address, and a whole party can share one: guests behind
// a reverse proxy or one home router look like a single client. It only stops a
// flood; a 128-bit invite needs no guard against guessing.
const joinsPerMinute = 100

// joinGuest is the one join path behind /join/{invite} and
// /api/v1/invites/{invite}/join: same budget, invite lookup, reuse and name
// rules. The caller sets the cookie and picks its own success shape.
func (s *Server) joinGuest(r *http.Request, invite, name string) (joinResult, *entryRefusal, error) {
	if !s.limiter.allow("join:"+s.clientIP(r), joinsPerMinute, time.Minute) {
		return joinResult{}, &entryRefusal{
			http.StatusTooManyRequests, "rate_limited", "Too many attempts. Wait a minute and try again.",
		}, nil
	}
	p, err := s.store.PartyByInvite(r.Context(), invite)
	if errors.Is(err, party.ErrNoParty) {
		return joinResult{}, &entryRefusal{
			http.StatusNotFound, "invalid_invite", "That invite link is not valid. Ask your host for a fresh QR.",
		}, nil
	}
	if err != nil {
		return joinResult{}, nil, err
	}
	if sess, _, ok := s.guestSession(r); ok && sess.PartyID == p.ID {
		return joinResult{Session: sess}, nil, nil
	}
	g, err := s.store.Join(r.Context(), p.ID, name)
	switch {
	case errors.Is(err, party.ErrNameTaken):
		return joinResult{}, &entryRefusal{
			http.StatusConflict, "name_taken", "That name is taken in this party. Pick another.",
		}, nil
	case errors.Is(err, party.ErrBadName):
		return joinResult{}, &entryRefusal{
			http.StatusBadRequest, "bad_name", "Enter a name of 1 to 32 characters.",
		}, nil
	case err != nil:
		return joinResult{}, nil, err
	}
	tok, err := s.store.NewSession(r.Context(), "guest", p.ID, g.ID)
	if err != nil {
		return joinResult{}, nil, err
	}
	return joinResult{
		Session: &party.Session{Kind: "guest", PartyID: p.ID, GuestID: g.ID, GuestName: g.Name},
		Token:   tok,
	}, nil, nil
}

// loginHost is the one host login behind /host/login and
// /api/v1/host/login. It returns a session token, or a refusal the caller
// renders in its own format.
func (s *Server) loginHost(r *http.Request, secret string) (string, *entryRefusal, error) {
	if !s.limiter.allow("host:"+s.clientIP(r), 5, time.Minute) {
		return "", &entryRefusal{
			http.StatusTooManyRequests, "rate_limited", "Too many attempts. Wait a minute and try again.",
		}, nil
	}
	if !party.SecretMatch(secret, s.cfg.HostSecret) {
		return "", &entryRefusal{http.StatusUnauthorized, "bad_secret", "Wrong secret."}, nil
	}
	tok, err := s.store.NewSession(r.Context(), "host", 0, 0)
	if err != nil {
		return "", nil, err
	}
	return tok, nil, nil
}

// sessionView is who this browser is: the two cookie kinds are checked
// separately, so one browser can hold both, and a stranger gets only false.
func (s *Server) sessionView(r *http.Request) api.SessionResponse {
	view := api.SessionResponse{Host: s.hostSession(r)}
	if sess, _, ok := s.guestSession(r); ok {
		view.Guest, view.Name = true, sess.GuestName
	}
	return view
}

func (s *Server) apiSession(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.sessionView(r))
}

func (s *Server) apiInvite(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.PartyByInvite(r.Context(), r.PathValue("invite"))
	if errors.Is(err, party.ErrNoParty) {
		writeAPIError(w, http.StatusNotFound, "invalid_invite", "That invite link is not valid. Ask your host for a fresh QR.")
		return
	}
	if err != nil {
		slog.Error("invite lookup failed", "err", err)
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not check that invite.")
		return
	}
	resp := api.InviteResponse{}
	if sess, _, ok := s.guestSession(r); ok && sess.PartyID == p.ID {
		resp.Joined, resp.Name = true, sess.GuestName
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) apiJoin(w http.ResponseWriter, r *http.Request) {
	var req api.JoinRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "Send a JSON body with name.")
		return
	}
	res, refusal, err := s.joinGuest(r, r.PathValue("invite"), req.Name)
	if err != nil {
		slog.Error("join failed", "err", err)
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not join that party.")
		return
	}
	if refusal != nil {
		writeAPIError(w, refusal.Status, refusal.Code, refusal.Message)
		return
	}
	if res.Token != "" {
		s.setCookie(w, guestCookie, res.Token)
	}
	view := s.sessionView(r)
	view.Guest, view.Name = true, res.Session.GuestName
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) apiHostLogin(w http.ResponseWriter, r *http.Request) {
	var req api.HostLoginRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "Send a JSON body with secret.")
		return
	}
	tok, refusal, err := s.loginHost(r, req.Secret)
	if err != nil {
		slog.Error("host login failed", "err", err)
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not sign you in.")
		return
	}
	if refusal != nil {
		writeAPIError(w, refusal.Status, refusal.Code, refusal.Message)
		return
	}
	s.setCookie(w, hostCookie, tok)
	view := s.sessionView(r)
	view.Host = true
	writeJSON(w, http.StatusOK, view)
}
