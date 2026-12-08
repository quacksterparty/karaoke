package web

import (
	"embed"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"strings"

	"quackster/internal/party"
)

// assetsPrefix holds Vite's content-hashed build output; the shell links it.
const assetsPrefix = "/assets/"

// appStatic is the Vite build output. A fresh checkout holds only .gitkeep
// (vite's emptyOutDir would delete it), so 'just build' fills this in before the
// Go build embeds it.
//
//go:embed all:appstatic
var appEmbed embed.FS

// appFS returns the built app and whether it was built at all.
func appFS() (fs.FS, bool) {
	sub, err := fs.Sub(appEmbed, "appstatic")
	if err != nil {
		panic(err)
	}
	_, err = fs.Stat(sub, "index.html")
	return sub, err == nil
}

// shellRoutes serves the one Svelte app at the canonical page routes. A guard
// keeps its old status (404 for a bad invite, 403 without the role) but answers
// with the shell, so the app can explain it. The shell is never authorization:
// the API decides what the browser may do.
func (s *Server) shellRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /join/{invite}", s.serveJoinShell)
	mux.HandleFunc("GET /room", s.serveRoomShell)
	mux.HandleFunc("GET /host", s.serveAppShell)
	mux.HandleFunc("GET /stage", s.serveStageShell)
	mux.HandleFunc("GET "+assetsPrefix, s.serveAsset)
}

func (s *Server) serveJoinShell(w http.ResponseWriter, r *http.Request) {
	_, err := s.store.PartyByInvite(r.Context(), r.PathValue("invite"))
	switch {
	case errors.Is(err, party.ErrNoParty):
		s.writeShell(w, http.StatusNotFound)
	case err != nil:
		s.fail(w, err)
	default:
		if _, _, ok := s.guestSession(r); ok {
			http.Redirect(w, r, "/room", http.StatusSeeOther)
			return
		}
		s.writeShell(w, http.StatusOK)
	}
}

func (s *Server) serveRoomShell(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.guestSession(r); !ok {
		s.writeShell(w, http.StatusForbidden)
		return
	}
	s.writeShell(w, http.StatusOK)
}

func (s *Server) serveStageShell(w http.ResponseWriter, r *http.Request) {
	if !s.hostSession(r) {
		s.writeShell(w, http.StatusForbidden)
		return
	}
	s.writeShell(w, http.StatusOK)
}

func (s *Server) serveAppShell(w http.ResponseWriter, _ *http.Request) {
	s.writeShell(w, http.StatusOK)
}

// writeShell answers with the built index.html under a guard's status.
func (s *Server) writeShell(w http.ResponseWriter, status int) {
	if s.app == nil {
		s.refuseApp(w)
		return
	}
	shell, err := fs.ReadFile(s.app, "index.html")
	if err != nil {
		s.refuseApp(w)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(shell)
}

// serveAsset answers a hashed asset. Unknown names are a 404 from the file
// server, not an SPA fallback.
func (s *Server) serveAsset(w http.ResponseWriter, r *http.Request) {
	if s.appFiles == nil {
		s.refuseApp(w)
		return
	}
	info, err := fs.Stat(s.app, strings.TrimPrefix(r.URL.Path, "/"))
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	// Hashed names change with their content, so they never go stale.
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	s.appFiles.ServeHTTP(w, r)
}

func (s *Server) refuseApp(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = io.WriteString(w, `<!doctype html><title>Quackster not built</title>`+
		`<p>The Svelte app was not built into this binary. Run <code>just build</code>.</p>`)
}
