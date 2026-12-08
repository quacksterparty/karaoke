package web

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"quackster/internal/lyrics"
	"quackster/internal/party"
	"quackster/internal/web/api"
)

// Phone lyrics are one feature on two surfaces: the guest room and the host
// console. The legacy /room forms and /api/v1 share the writes below, so the
// ownership check, the paste limits and the stale-attempt rule exist once.

var (
	errLyricForbidden = errors.New("web: only the requester or host can change lyrics")
	errLyricGone      = errors.New("web: that song is no longer in the queue")
	errLyricText      = errors.New("web: pasted lyrics are outside the limits")
	errLyricNotManual = errors.New("web: that song has no manual lines")
	errLyricStale     = errors.New("web: that playback attempt moved on")
	errLyricDirection = errors.New("web: direction must be 1 or -1")
)

// lyricViewer is who is looking at a song, for the capabilities Go decides.
type lyricViewer struct {
	host    bool
	guestID int64
}

// mayEdit reports whether this viewer may paste or drive a song's lines.
func (v lyricViewer) mayEdit(e *party.Entry) bool {
	if e == nil {
		return false
	}
	return v.host || (v.guestID != 0 && e.GuestID == v.guestID)
}

// nowLyrics projects one attempt's lyrics for a phone. Timed and manual modes
// keep their own shape, and the cursor is only reported for manual lines.
func nowLyrics(e *party.Entry, cursor int, v lyricViewer) api.NowLyrics {
	payload := entryLyrics(e)
	view := api.NowLyrics{
		Status:  payload.Status,
		Lines:   make([]api.LyricLine, 0),
		Plain:   make([]string, 0),
		Credit:  payload.Credit,
		CanEdit: v.mayEdit(e),
	}
	switch payload.Status {
	case lyrics.Timed:
		for _, line := range payload.Lines {
			view.Lines = append(view.Lines, api.LyricLine{Start: line.Start, Text: line.Text})
		}
	case lyrics.PlainOnly:
		view.Plain = append(view.Plain, linesOf(e)...)
		view.Cursor = cursor
	}
	return view
}

// lyricActor is who is changing lyrics: the host, or a guest of the current
// party. Resolved once so both surfaces refuse the same caller the same way.
type lyricActor struct {
	sess *party.Session
	p    *party.Party
	host bool
}

func (s *Server) lyricActor(r *http.Request) (lyricActor, bool) {
	host := s.hostSession(r)
	sess, p, guestOK := s.guestSession(r)
	if !host && !guestOK {
		return lyricActor{}, false
	}
	if p == nil {
		p = s.partyOrNil(r.Context())
	}
	if p == nil {
		return lyricActor{}, false
	}
	return lyricActor{sess: sess, p: p, host: host}, true
}

func (a lyricActor) viewer() lyricViewer {
	guestID := int64(0)
	if a.sess != nil {
		guestID = a.sess.GuestID
	}
	return lyricViewer{host: a.host, guestID: guestID}
}

// pasteLyrics stores text for the named entry, or the current one when no entry
// is named. It is the only paste path: ownership, state and the paste limits
// are checked here for the legacy form and /api/v1 alike.
func (s *Server) pasteLyrics(ctx context.Context, a lyricActor, entryID int64, text string) (*party.Entry, error) {
	var (
		entry *party.Entry
		err   error
	)
	if entryID <= 0 {
		entry, err = s.store.CurrentEntry(ctx, a.p.ID)
	} else {
		entry, err = s.store.Entry(ctx, a.p.ID, entryID)
	}
	if err != nil {
		return nil, err
	}
	if entry == nil || (entry.State != party.EntryWaiting && entry.State != party.EntryCurrent) {
		return nil, errLyricGone
	}
	if !a.viewer().mayEdit(entry) {
		return nil, errLyricForbidden
	}
	lines, valid := lyrics.SplitPaste(text)
	if !valid {
		return nil, errLyricText
	}
	err = s.store.PasteLyrics(ctx, a.p.ID, entry.ID, strings.Join(lines, "\n"), len(lines))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errLyricGone
	}
	if err != nil {
		return nil, err
	}
	return entry, nil
}

// stepLyricLine moves the manual cursor of the attempt the caller named. A
// stale attempt id changes nothing, and a timed song has no manual lines.
func (s *Server) stepLyricLine(ctx context.Context, a lyricActor, playID int64, dir int) error {
	if dir != 1 && dir != -1 {
		return errLyricDirection
	}
	cur, err := s.store.CurrentEntry(ctx, a.p.ID)
	if err != nil {
		return err
	}
	if cur == nil {
		// The song left while this press was in flight. That is a stale attempt,
		// not a caller who lost the right to edit it.
		return errLyricStale
	}
	if !a.viewer().mayEdit(cur) {
		return errLyricForbidden
	}
	count := len(linesOf(cur))
	if count == 0 {
		return errLyricNotManual
	}
	if _, _, err := s.store.MoveLyricLine(ctx, a.p.ID, playID, dir, count); err != nil {
		switch {
		case errors.Is(err, party.ErrStale):
			return errLyricStale
		case errors.Is(err, party.ErrNotManualLyrics):
			return errLyricNotManual
		}
		return err
	}
	return nil
}

// apiLyricsPaste saves pasted lines for exactly the named entry. Go refuses an
// entry this caller may not edit, and a song that already moved on.
func (s *Server) apiLyricsPaste(w http.ResponseWriter, r *http.Request) {
	a, ok := s.lyricActor(r)
	if !ok {
		s.writeNoLyricActor(w, r)
		return
	}
	var req api.PasteLyricsRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "Send a JSON body with entry_id and text.")
		return
	}
	entryID, valid := parseDecimalID(req.EntryID)
	if !valid {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "Send the numeric entry id the lyrics are for.")
		return
	}
	if _, err := s.pasteLyrics(r.Context(), a, entryID, req.Text); err != nil {
		writeLyricError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// apiLyricsLine moves the manual line of the attempt the caller is looking at.
// The attempt is required: a stale one never steps the next song's lines.
func (s *Server) apiLyricsLine(w http.ResponseWriter, r *http.Request) {
	a, ok := s.lyricActor(r)
	if !ok {
		s.writeNoLyricActor(w, r)
		return
	}
	var req api.LyricLineRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "Send a JSON body with play_id and direction.")
		return
	}
	playID, valid := parseDecimalID(req.PlayID)
	if !valid || playID == 0 || (req.Direction != 1 && req.Direction != -1) {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "Send the playback attempt you are looking at and direction 1 or -1.")
		return
	}
	if err := s.stepLyricLine(r.Context(), a, playID, req.Direction); err != nil {
		writeLyricError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// writeNoLyricActor tells a signed-in host with no party apart from a caller
// with no place in the party at all.
func (s *Server) writeNoLyricActor(w http.ResponseWriter, r *http.Request) {
	if s.hostSession(r) {
		writeAPIError(w, http.StatusConflict, "no_party", "Start a party first.")
		return
	}
	writeAPIError(w, http.StatusUnauthorized, "unauthenticated", "Open your party invite link to add or change lyrics.")
}

// writeLyricError maps the shared lyric refusals onto stable API errors. A
// conflict means this view is behind, never that the write was retried.
func writeLyricError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errLyricForbidden):
		writeAPIError(w, http.StatusForbidden, "not_your_entry", "Only the requester or the host can change this song's lyrics.")
	case errors.Is(err, errLyricGone):
		writeAPIError(w, http.StatusConflict, "entry_gone", "That song already moved on.")
	case errors.Is(err, errLyricText):
		writeAPIError(w, http.StatusBadRequest, "invalid_lyrics", "Paste lyrics of up to 500 lines and 32 KiB.")
	case errors.Is(err, errLyricNotManual):
		writeAPIError(w, http.StatusConflict, "not_manual", "This song has no manual lines to step through.")
	case errors.Is(err, errLyricStale):
		writeAPIError(w, http.StatusConflict, "stale_attempt", "That song already changed. Check the current song, then try again.")
	case errors.Is(err, errLyricDirection):
		writeAPIError(w, http.StatusBadRequest, "bad_request", "Send direction 1 or -1.")
	default:
		slog.Error("lyric write failed", "err", err)
		writeAPIError(w, http.StatusInternalServerError, "internal", "That lyric change did not complete. Check the song and try again.")
	}
}

// parseDecimalID parses a positive opaque id from its decimal-string wire form.
func parseDecimalID(raw string) (int64, bool) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}
