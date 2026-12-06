package web

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"quackster/internal/lyrics"
	"quackster/internal/party"
)

// stageState is the JSON contract the stage renderer polls. Lyrics are resent
// only when their revision changed since the renderer's last poll.
type stageState struct {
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
	Idle           *idleState      `json:"idle,omitempty"`
	Track          *trackState     `json:"track,omitempty"`
	LyricsRevision int64           `json:"lyrics_revision"`
	Lyrics         *lyrics.Payload `json:"lyrics,omitempty"`
	Manual         bool            `json:"manual"`
	Cursor         int             `json:"cursor"`
	CursorRevision int64           `json:"cursor_revision"`
	Queue          []queueState    `json:"queue"`
}

type idleState struct {
	JoinURL string `json:"join_url"`
	QR      string `json:"qr"`
}

type trackState struct {
	Title      string `json:"title"`
	Artist     string `json:"artist"`
	Requester  string `json:"requester"`
	DurationMs int64  `json:"duration_ms"`
	CoverURL   string `json:"cover_url,omitempty"`
}

type queueState struct {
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
		s.writeJSON(w, stageState{Revision: s.store.Revision(r.Context()), State: party.StateIdle, Output: s.outputName()})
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
	since := int64(-1) // a caller without `since` always gets the lyrics once
	if raw := r.URL.Query().Get("since"); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
			since = n
		}
	}

	state := stageState{
		Revision: p.Revision,
		PlayID:   p.ActivePlay,
		State:    p.State,
		Output:   s.outputName(),
		Queue:    make([]queueState, 0, len(queue)),
	}
	for i, e := range queue {
		state.Queue = append(state.Queue, queueState{
			Name:     e.GuestName,
			Title:    e.Title,
			Artist:   e.Artist,
			CoverURL: e.CoverURL,
			Boosted:  e.BoostSeq.Valid && e.State == "waiting",
			Current:  e.State == "current",
			Position: i,
		})
	}
	if cur == nil {
		join := s.joinURL(p)
		state.Idle = &idleState{JoinURL: join, QR: s.qr(join)}
		s.writeJSON(w, state)
		return
	}

	state.Track = &trackState{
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
	state.QRX = intSetting(r, s, "qr_x")
	state.QRY = intSetting(r, s, "qr_y")
	state.QRSize = intSetting(r, s, "qr_size")

	state.LyricsRevision = cur.LyricRev
	state.Cursor, state.CursorRevision, _ = s.store.PartyLyricState(r.Context(), p.ID)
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
func intSetting(r *http.Request, s *Server, key string) int {
	n, err := strconv.Atoi(s.store.Setting(r.Context(), key, "-1"))
	if err != nil {
		return -1
	}
	return n
}

func (s *Server) writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("encode: %v", err)
	}
}

// lyricControl returns the current entry when the caller may edit its lyrics.
func (s *Server) lyricControl(r *http.Request) (*party.Entry, *party.Session, *party.Party, bool) {
	cur, host, sess, p, ok := s.currentEntryFor(r)
	if !ok {
		return nil, nil, nil, false
	}
	if host || (sess != nil && sess.GuestID == cur.GuestID) {
		return cur, sess, p, true
	}
	return nil, nil, nil, false
}

func (s *Server) currentEntryFor(r *http.Request) (*party.Entry, bool, *party.Session, *party.Party, bool) {
	host := s.hostSession(r)
	sess, p, guestOK := s.guestSession(r)
	if !host && !guestOK {
		return nil, false, nil, nil, false
	}
	if p == nil {
		p = s.partyOrNil(r.Context())
	}
	if p == nil {
		return nil, host, sess, nil, false
	}
	cur, err := s.store.CurrentEntry(r.Context(), p.ID)
	if err != nil || cur == nil {
		return nil, host, sess, p, false
	}
	return cur, host, sess, p, true
}

func (s *Server) lyricsLine(w http.ResponseWriter, r *http.Request) {
	cur, _, p, ok := s.lyricControl(r)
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
	lines := linesOf(cur)
	if len(lines) == 0 {
		http.Error(w, "this song has no manual lines", http.StatusConflict)
		return
	}
	if _, _, err := s.store.MoveLyricLine(r.Context(), p.ID, play, dir, len(lines)); err != nil {
		status := http.StatusConflict
		if errors.Is(err, party.ErrStale) {
			status = http.StatusConflict
		}
		http.Error(w, "the song changed; try again", status)
		return
	}
	w.Header().Set("HX-Trigger", "queue-updated")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) lyricsPaste(w http.ResponseWriter, r *http.Request) {
	cur, _, p, ok := s.lyricControl(r)
	if !ok {
		http.Error(w, "only the requester or host can add lyrics", http.StatusForbidden)
		return
	}
	lines, valid := lyrics.SplitPaste(r.FormValue("text"))
	if !valid {
		s.render(w, r, http.StatusBadRequest, noticeData{Message: "Paste lyrics of up to 500 lines and 32 KiB."})
		return
	}
	text := ""
	for i, l := range lines {
		if i > 0 {
			text += "\n"
		}
		text += l
	}
	if err := s.store.PasteLyrics(r.Context(), p.ID, cur.ID, text, len(lines)); err != nil {
		s.render(w, r, http.StatusConflict, noticeData{Message: "That song already moved on."})
		return
	}
	w.Header().Set("HX-Trigger", "queue-updated")
	w.WriteHeader(http.StatusNoContent)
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
	line, _, _ := s.store.PartyLyricState(r.Context(), p.ID)
	s.render(w, r, http.StatusOK, s.now(cur, p, sess, line))
}

func (s *Server) now(cur *party.Entry, p *party.Party, sess *party.Session, line int) nowData {
	var payload lyrics.Payload
	if cur != nil {
		payload = entryLyrics(cur)
	}
	guestID := int64(0)
	if sess != nil {
		guestID = sess.GuestID
	}
	return nowData{
		Current: cur,
		PlayID:  p.ActivePlay,
		Player:  guestID,
		Cursor:  line,
		Lines:   linesOf(cur),
		Status:  payload.Status,
		CanEdit: cur != nil && guestID != 0 && cur.GuestID == guestID,
	}
}

func statusOf(e *party.Entry) string {
	if e == nil {
		return ""
	}
	return entryLyrics(e).Status
}

func linesOf(e *party.Entry) []string {
	if e == nil {
		return nil
	}
	payload := entryLyrics(e)
	if payload.Status != lyrics.PlainOnly {
		return nil
	}
	lines, ok := lyrics.SplitPaste(payload.Plain)
	if !ok {
		return nil
	}
	return lines
}
