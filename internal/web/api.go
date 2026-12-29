package web

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"quackster/internal/catalog"
	"quackster/internal/lyrics"
	"quackster/internal/party"
	"quackster/internal/web/api"
)

// apiPrefix is the one versioned family browser calls use.
const apiPrefix = "/api/v1"

// Search shows one page at a time; More asks for one page more.
const (
	searchPage     = 8
	maxSearchShown = 6 * searchPage
)

func (s *Server) apiRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+apiPrefix+"/session", s.apiSession)
	mux.HandleFunc("GET "+apiPrefix+"/invites/{invite}", s.apiInvite)
	mux.HandleFunc("POST "+apiPrefix+"/invites/{invite}/join", s.apiJoin)
	mux.HandleFunc("POST "+apiPrefix+"/host/login", s.apiHostLogin)
	mux.HandleFunc("GET "+apiPrefix+"/room/search", s.apiSearch)
	mux.HandleFunc("GET "+apiPrefix+"/room/state", s.apiRoomState)
	mux.HandleFunc("POST "+apiPrefix+"/room/requests", s.apiAddRequest)
	mux.HandleFunc("POST "+apiPrefix+"/room/requests/{entryId}/boost", s.apiRoomBoost)
	mux.HandleFunc("GET "+apiPrefix+"/host/state", s.apiHostState)
	mux.HandleFunc("GET "+apiPrefix+"/host/outputs", s.apiHostOutputs)
	mux.HandleFunc("POST "+apiPrefix+"/host/party", s.apiHostStart)
	mux.HandleFunc("POST "+apiPrefix+"/host/output", s.apiHostOutput)
	mux.HandleFunc("POST "+apiPrefix+"/host/play", s.apiHostPlay)
	mux.HandleFunc("POST "+apiPrefix+"/host/pause", s.apiHostPause)
	mux.HandleFunc("POST "+apiPrefix+"/host/skip", s.apiHostSkip)
	mux.HandleFunc("POST "+apiPrefix+"/host/end", s.apiHostEnd)
	mux.HandleFunc("DELETE "+apiPrefix+"/host/requests/{entryId}", s.apiHostRemove)
	mux.HandleFunc("POST "+apiPrefix+"/lyrics/paste", s.apiLyricsPaste)
	mux.HandleFunc("POST "+apiPrefix+"/lyrics/line", s.apiLyricsLine)
	mux.HandleFunc("GET "+apiPrefix+"/stage/state", s.apiStageState)
	mux.HandleFunc("POST "+apiPrefix+"/stage/qr", s.apiStageQR)
	mux.HandleFunc("GET "+catalog.CoverPath+"{id}", s.apiCover)
	mux.HandleFunc("GET "+apiPrefix+"/events", s.events)
	mux.HandleFunc(apiPrefix+"/", apiNotFound)
}

func apiNotFound(w http.ResponseWriter, _ *http.Request) {
	writeAPIError(w, http.StatusNotFound, "not_found", "No such API route.")
}

// decodeJSON reads one small JSON body and refuses unknown fields, so a
// renamed field fails here instead of being silently dropped.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return errors.New("not a JSON request")
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

// searchParams is the search contract both surfaces share: a trimmed query cut
// to what providers accept, and how many hits the caller already shows.
func searchParams(r *http.Request) (q string, show int) {
	q = strings.TrimSpace(r.URL.Query().Get("q"))
	// Providers want a bounded query; cut on a rune boundary so a multi-byte
	// name is not sliced into invalid UTF-8.
	if runes := []rune(q); len(runes) > 80 {
		q = string(runes[:80])
	}
	show, _ = strconv.Atoi(r.URL.Query().Get("show"))
	return q, min(max(show, 0), maxSearchShown)
}

func (s *Server) apiSearch(w http.ResponseWriter, r *http.Request) {
	sess, _, ok := s.guestSession(r)
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthenticated", "Open your party invite link to join the queue.")
		return
	}
	// Per guest, not per address: a party often shares one address.
	if !s.limiter.allow("search:"+strconv.FormatInt(sess.GuestID, 10), 60, time.Minute) {
		writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "Slow down a moment, then search again.")
		return
	}
	q, show := searchParams(r)
	resp := api.SearchResponse{Query: q, Results: []api.SearchResult{}}
	if len(q) < 2 {
		writeJSON(w, http.StatusOK, resp)
		return
	}
	// show is how many hits the caller already has; one More grows the request
	// by a page. Providers page by limit, so the slice is the same call.
	want := show + searchPage
	tracks, err := s.catalog().Search(r.Context(), q, want)
	if err != nil {
		slog.Warn("search failed", "query", q, "err", err)
		writeAPIError(w, http.StatusBadGateway, "search_unavailable", "Search is unavailable right now.")
		return
	}
	for _, t := range tracks {
		resp.Results = append(resp.Results, searchResult(t))
	}
	// A full page means another may exist, but never past the reachable ceiling.
	// The page is cumulative, so the next cursor is how many hits it holds.
	if len(tracks) == want && want < maxSearchShown {
		resp.NextShow = len(tracks)
	}
	writeJSON(w, http.StatusOK, resp)
}

func searchResult(t catalog.Track) api.SearchResult {
	return api.SearchResult{
		Provider:   t.Provider,
		TrackID:    t.ID,
		Title:      t.Title,
		Artist:     t.Artist,
		Album:      t.Album,
		DurationMs: t.DurationMs,
		CoverURL:   t.CoverURL,
	}
}

// apiCover passes one cover through, for guests of this party and the host.
func (s *Server) apiCover(w http.ResponseWriter, r *http.Request) {
	if _, _, guest := s.guestSession(r); !guest && !s.hostSession(r) {
		writeAPIError(w, http.StatusUnauthorized, "unauthenticated", "Open your party invite link to join the queue.")
		return
	}
	src, ok := s.catalog().(catalog.CoverSource)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "not_found", "No such cover.")
		return
	}
	cover, err := src.Cover(r.Context(), r.PathValue("id"))
	if errors.Is(err, catalog.ErrNotFound) {
		writeAPIError(w, http.StatusNotFound, "not_found", "No such cover.")
		return
	}
	if err != nil {
		if r.Context().Err() == nil {
			slog.Warn("cover failed", "err", err)
		}
		writeAPIError(w, http.StatusBadGateway, "cover_unavailable", "That cover is unavailable right now.")
		return
	}
	w.Header().Set("Content-Type", cover.ContentType)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	_, _ = w.Write(cover.Data)
}

func (s *Server) apiAddRequest(w http.ResponseWriter, r *http.Request) {
	sess, p, ok := s.guestSession(r)
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthenticated", "Open your party invite link to join the queue.")
		return
	}
	if !s.limiter.allow("request:"+strconv.FormatInt(sess.GuestID, 10), 30, time.Minute) {
		writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "Slow down a moment, then add a song.")
		return
	}
	var req api.AddRequest
	if err := decodeJSON(w, r, &req); err != nil || req.TrackID == "" {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "Send a JSON body with track_id.")
		return
	}
	track, err := s.catalog().Lookup(r.Context(), req.TrackID)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "unknown_track", "That song is not in the catalog any more.")
		return
	}
	entry, err := s.store.Request(r.Context(), p.ID, sess.GuestID, track)
	switch {
	case errors.Is(err, party.ErrTooManyWaiting):
		writeAPIError(w, http.StatusConflict, "too_many_waiting", "You already have 3 songs waiting. Wait for one to play.")
	case errors.Is(err, party.ErrDuplicateSong):
		writeAPIError(w, http.StatusConflict, "duplicate_song", "That song is already in the queue.")
	case err != nil:
		slog.Error("adding a request failed", "party_id", p.ID, "err", err)
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not add that song.")
	default:
		s.queued(r.Context(), p, entry, track)
		writeJSON(w, http.StatusOK, api.AddResponse{EntryID: strconv.FormatInt(entry.ID, 10), Title: track.Title})
	}
}

// queued is everything that follows a committed queue row, on every surface: the
// lyric lookup starts and an idle player is woken. A song queued while nothing
// was playing starts by itself; with a song already parked this only nudges the
// engine, which leaves it alone.
func (s *Server) queued(ctx context.Context, p *party.Party, e *party.Entry, t catalog.Track) {
	if s.lyrics != nil {
		// Never blocks the request: the worker owns the network call.
		s.lyrics.Enqueue(lyrics.Job{PartyID: p.ID, EntryID: e.ID, Track: lyrics.Track{
			Provider: t.Provider, ID: t.ID, Title: t.Title, Artist: t.Artist,
			Album: t.Album, DurationMs: t.DurationMs,
		}})
	}
	s.engine.Wake()
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		slog.Error("writing json failed", "status", status, "err", err)
	}
}

func writeAPIError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, api.ErrorBody{Code: code, Message: message})
}
