package web

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"quackster/internal/lyrics"
	"quackster/internal/party"
)

// StageState is the JSON contract the stage renderer polls. Lyrics are resent
// only when their revision changed since the renderer's last poll.
//
// Exported so tygo can generate the matching TypeScript in
// static/stage-types.ts; keep the json tags and that file in step via 'just gen'.
type StageState struct {
	Revision       int64           `json:"revision"`
	PlayID         int64           `json:"play_id"`
	State          string          `json:"state"`
	Playing        bool            `json:"playing"`
	Position       float64         `json:"position"`
	SampledAt      int64           `json:"sampled_at"`
	Output         string          `json:"output"`
	QR             string          `json:"qr,omitempty"`
	QRX            int             `json:"qr_x"`
	QRY            int             `json:"qr_y"`
	QRSize         int             `json:"qr_size"`
	Idle           *IdleState      `json:"idle,omitempty"`
	Track          *TrackState     `json:"track,omitempty"`
	LyricsRevision int64           `json:"lyrics_revision"`
	Lyrics         *lyrics.Payload `json:"lyrics,omitempty"`
	Manual         bool            `json:"manual"`
	Cursor         int             `json:"cursor"`
	CursorRevision int64           `json:"cursor_revision"`
	Queue          []QueueState    `json:"queue"`
}

type IdleState struct {
	JoinURL string `json:"join_url"`
	QR      string `json:"qr"`
}

type TrackState struct {
	Title      string `json:"title"`
	Artist     string `json:"artist"`
	Requester  string `json:"requester"`
	DurationMs int64  `json:"duration_ms"`
	CoverURL   string `json:"cover_url,omitempty"`
}

type QueueState struct {
	Name     string `json:"name"`
	Title    string `json:"title"`
	Artist   string `json:"artist"`
	CoverURL string `json:"cover_url,omitempty"`
	Boosted  bool   `json:"boosted"`
	Current  bool   `json:"current"`
	Position int    `json:"position"`
}

func (s *Server) stageState(w http.ResponseWriter, r *http.Request) {
	if !s.hostSession(r) {
		http.Error(w, "host only", http.StatusForbidden)
		return
	}
	p := s.partyOrNil(r.Context())
	if p == nil {
		// The counter survives the party row: a stage that was showing the last
		// song still has an older revision and drops back to idle.
		s.writeJSON(w, StageState{Revision: s.store.Revision(r.Context()), State: party.StateIdle, Output: s.outputName()})
		return
	}
	// Six short reads per 500 ms poll. One room, one SQLite connection: the
	// queue is the only list, and batching would not pay for the extra code.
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
	since := int64(-1) // a caller without `since` always gets the lyrics once
	if raw := r.URL.Query().Get("since"); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
			since = n
		}
	}

	state := StageState{
		Revision: p.Revision,
		PlayID:   p.ActivePlay,
		State:    p.State,
		Output:   s.outputName(),
		Queue:    make([]QueueState, 0, len(queue)),
	}
	for i, e := range queue {
		state.Queue = append(state.Queue, QueueState{
			Name:     e.GuestName,
			Title:    e.Title,
			Artist:   e.Artist,
			CoverURL: e.CoverURL,
			Boosted:  e.BoostSeq.Valid && e.State == party.EntryWaiting,
			Current:  e.State == party.EntryCurrent,
			Position: i,
		})
	}
	if cur == nil {
		join := s.joinURL(p)
		state.Idle = &IdleState{JoinURL: join, QR: s.qr(join)}
		s.writeJSON(w, state)
		return
	}

	state.Track = &TrackState{
		Title: cur.Title, Artist: cur.Artist, Requester: cur.GuestName,
		DurationMs: cur.DurationMs, CoverURL: cur.CoverURL,
	}
	if snap, ok := s.engine.Target().Snapshot(r.Context(), party.Attempt{
		PartyID: p.ID, PlayID: p.ActivePlay, TrackID: cur.TrackID,
		Duration: time.Duration(cur.DurationMs) * time.Millisecond,
	}); ok {
		state.Playing = snap.Playing
		state.Position = snap.Position.Seconds()
	}
	state.SampledAt = time.Now().UnixMilli()
	// The invite QR stays on screen during playback so latecomers can join.
	// The host drags and resizes it on the stage itself; -1 means "not set".
	join := s.joinURL(p)
	state.QR = s.qr(join)
	state.QRX = s.intSetting(r, "qr_x")
	state.QRY = s.intSetting(r, "qr_y")
	state.QRSize = s.intSetting(r, "qr_size")

	state.LyricsRevision = cur.LyricRev
	// The party row already carries the cursor, so the poll needs no extra read.
	state.Cursor = int(p.LyricLine)
	state.CursorRevision = p.CursorRev
	payload := entryLyrics(cur)
	state.Manual = payload.Status == lyrics.PlainOnly
	if since != cur.LyricRev {
		state.Lyrics = &payload
	}
	s.writeJSON(w, state)
}

func entryLyrics(e *party.Entry) lyrics.Payload {
	if e.LyricText != "" {
		return lyrics.Payload{Status: lyrics.PlainOnly, Plain: e.LyricText}
	}
	if e.LyricJSON != "" {
		var p lyrics.Payload
		if err := json.Unmarshal([]byte(e.LyricJSON), &p); err == nil {
			if p.Credit == "" {
				p.Credit = e.LyricCredit
			}
			return p
		}
	}
	status := e.LyricStatus
	if status == "" {
		status = lyrics.LookingUp
	}
	return lyrics.Payload{Status: status}
}

// intSetting reads a numeric stage setting; -1 means the host has not set it.
func (s *Server) intSetting(r *http.Request, key string) int {
	n, err := strconv.Atoi(s.store.Setting(r.Context(), key, "-1"))
	if err != nil {
		return -1
	}
	return n
}

func (s *Server) writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Warn("stage state encode failed", "err", err)
	}
}

// lyricAccess is the current entry plus who is asking, resolved once for the
// two lyric-mutation handlers.
type lyricAccess struct {
	cur  *party.Entry
	sess *party.Session
	p    *party.Party
	host bool
}

// lyricControl resolves the current entry when the caller may edit its lyrics:
// the requester or the host.
func (s *Server) lyricControl(r *http.Request) (lyricAccess, bool) {
	host := s.hostSession(r)
	sess, p, guestOK := s.guestSession(r)
	if !host && !guestOK {
		return lyricAccess{}, false
	}
	if p == nil {
		p = s.partyOrNil(r.Context())
	}
	if p == nil {
		return lyricAccess{}, false
	}
	cur, err := s.store.CurrentEntry(r.Context(), p.ID)
	if err != nil || cur == nil {
		return lyricAccess{}, false
	}
	if !host && sess.GuestID != cur.GuestID {
		return lyricAccess{}, false
	}
	return lyricAccess{cur: cur, sess: sess, p: p, host: host}, true
}

func (s *Server) lyricsLine(w http.ResponseWriter, r *http.Request) {
	acc, ok := s.lyricControl(r)
	if !ok {
		http.Error(w, "only the requester or host can change lines", http.StatusForbidden)
		return
	}
	play, err := strconv.ParseInt(r.FormValue("play"), 10, 64)
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	dir, err := strconv.Atoi(r.FormValue("dir"))
	if err != nil || (dir != 1 && dir != -1) {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	// Plain lyrics may come from a provider or a paste; both advance by line.
	lines := linesOf(acc.cur)
	if len(lines) == 0 {
		http.Error(w, "this song has no manual lines", http.StatusConflict)
		return
	}
	if _, _, err := s.store.MoveLyricLine(r.Context(), acc.p.ID, play, dir, len(lines)); err != nil {
		http.Error(w, "the song changed; try again", http.StatusConflict)
		return
	}
	w.Header().Set("HX-Trigger", "queue-updated")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) lyricsPaste(w http.ResponseWriter, r *http.Request) {
	host := s.hostSession(r)
	sess, p, guestOK := s.guestSession(r)
	if !host && !guestOK {
		http.Error(w, "only the requester or host can add lyrics", http.StatusForbidden)
		return
	}
	if p == nil {
		p = s.partyOrNil(r.Context())
	}
	if p == nil {
		http.Error(w, "only the requester or host can add lyrics", http.StatusForbidden)
		return
	}
	// An entry id names a song still in the queue; the now cards send none and
	// mean whatever is playing.
	entry, err := s.lyricTarget(r, p.ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	if entry == nil || (entry.State != party.EntryWaiting && entry.State != party.EntryCurrent) {
		s.render(w, r, http.StatusConflict, noticeData{Message: "That song already moved on."})
		return
	}
	if !host && sess.GuestID != entry.GuestID {
		http.Error(w, "only the requester or host can add lyrics", http.StatusForbidden)
		return
	}
	lines, valid := lyrics.SplitPaste(r.FormValue("text"))
	if !valid {
		s.render(w, r, http.StatusBadRequest, noticeData{Message: "Paste lyrics of up to 500 lines and 32 KiB."})
		return
	}
	if err := s.store.PasteLyrics(r.Context(), p.ID, entry.ID, strings.Join(lines, "\n"), len(lines)); err != nil {
		s.render(w, r, http.StatusConflict, noticeData{Message: "That song already moved on."})
		return
	}
	w.Header().Set("HX-Trigger", "queue-updated, lyrics-saved")
	s.render(w, r, http.StatusOK, noticeData{OK: true, Message: "Lyrics saved for " + entry.Title + "."})
}

// lyricTarget is the entry a paste addresses: the one the form named, or the
// current one when it named none.
func (s *Server) lyricTarget(r *http.Request, partyID int64) (*party.Entry, error) {
	if id, err := strconv.ParseInt(r.FormValue("entry"), 10, 64); err == nil && id > 0 {
		return s.store.Entry(r.Context(), partyID, id)
	}
	return s.store.CurrentEntry(r.Context(), partyID)
}

func (s *Server) roomNow(w http.ResponseWriter, r *http.Request) {
	sess, p, ok := s.guestSession(r)
	if !ok {
		http.Error(w, "not signed in", http.StatusForbidden)
		return
	}
	cur, err := s.store.CurrentEntry(r.Context(), p.ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.render(w, r, http.StatusOK, s.now(r.Context(), cur, p, sess))
}

// now is the one constructor for the now-playing view, so the room page, its
// fragment and the host dashboard cannot drift on status or edit rights. The
// position it carries is the anchor the room's lyric ticker extrapolates from
// until the next render.
func (s *Server) now(ctx context.Context, cur *party.Entry, p *party.Party, sess *party.Session) nowData {
	var payload lyrics.Payload
	if cur != nil {
		payload = entryLyrics(cur)
	}
	guestID := int64(0)
	if sess != nil {
		guestID = sess.GuestID
	}
	d := nowData{
		Current: cur,
		PlayID:  p.ActivePlay,
		Player:  guestID,
		Cursor:  int(p.LyricLine),
		Lines:   linesOf(cur),
		Timed:   payload.Lines,
		Status:  payload.Status,
		Credit:  payload.Credit,
		CanEdit: cur != nil && guestID != 0 && cur.GuestID == guestID,
	}
	if cur != nil {
		if snap, ok := s.engine.Target().Snapshot(ctx, party.Attempt{
			PartyID: p.ID, PlayID: p.ActivePlay, TrackID: cur.TrackID,
			Duration: time.Duration(cur.DurationMs) * time.Millisecond,
		}); ok {
			d.Playing = snap.Playing
			d.Position = snap.Position.Seconds()
		}
	}
	return d
}

// linesOf returns a plain-lyric entry's lines for the manual cursor. Pasted text
// was validated when it was stored, so reading it back must not re-apply the
// paste caps: the stage splits the same text, and the line counts must match.
func linesOf(e *party.Entry) []string {
	if e == nil {
		return nil
	}
	payload := entryLyrics(e)
	if payload.Status != lyrics.PlainOnly {
		return nil
	}
	var lines []string
	for _, line := range strings.Split(payload.Plain, "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return lines
}
