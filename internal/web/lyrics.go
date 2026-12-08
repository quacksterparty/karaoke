package web

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"quackster/internal/lyrics"
	"quackster/internal/party"
)

// StageState is the internal stage read. The API formats it as api.StageState,
// where revisions and the attempt id travel as decimal strings.
type StageState struct {
	Revision       int64
	PlayID         int64
	State          string
	Playing        bool
	Position       float64
	SampledAt      int64
	Output         string
	QR             string
	QRX            int
	QRY            int
	QRSize         int
	Idle           *IdleState
	Track          *TrackState
	LyricsRevision int64
	Lyrics         *lyrics.Payload
	Manual         bool
	Cursor         int
	CursorRevision int64
	Queue          []QueueState
}

type IdleState struct {
	JoinURL string
	QR      string
}

type TrackState struct {
	Title      string
	Artist     string
	Requester  string
	DurationMs int64
	CoverURL   string
}

type QueueState struct {
	Name     string
	Title    string
	Artist   string
	CoverURL string
	Boosted  bool
	Current  bool
	Position int
}

// stageRead is the one read behind /api/v1/stage/state. Lyrics are always read,
// and the caller decides whether its reader already has them.
func (s *Server) stageRead(ctx context.Context) (StageState, error) {
	p := s.partyOrNil(ctx)
	if p == nil {
		// The counter survives the party row: a stage that was showing the last
		// song still has an older revision and drops back to idle.
		return StageState{Revision: s.store.Revision(ctx), State: party.StateIdle, Output: s.outputName()}, nil
	}
	// Six short reads per 500 ms poll. One room, one SQLite connection: the
	// queue is the only list, and batching would not pay for the extra code.
	queue, err := s.store.Queue(ctx, p.ID)
	if err != nil {
		return StageState{}, err
	}
	cur, err := s.store.CurrentEntry(ctx, p.ID)
	if err != nil {
		return StageState{}, err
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
		return state, nil
	}

	state.Track = &TrackState{
		Title: cur.Title, Artist: cur.Artist, Requester: cur.GuestName,
		DurationMs: cur.DurationMs, CoverURL: cur.CoverURL,
	}
	if snap, ok := s.engine.Target().Snapshot(ctx, party.Attempt{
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
	state.QRX = s.intSetting(ctx, "qr_x")
	state.QRY = s.intSetting(ctx, "qr_y")
	state.QRSize = s.intSetting(ctx, "qr_size")

	state.LyricsRevision = cur.LyricRev
	// The party row already carries the cursor, so the poll needs no extra read.
	state.Cursor = int(p.LyricLine)
	state.CursorRevision = p.CursorRev
	payload := entryLyrics(cur)
	state.Manual = payload.Status == lyrics.PlainOnly
	state.Lyrics = &payload
	return state, nil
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

// lyricState names what the queue shows about a song's lyrics: synced when the
// stage has timings, plain when only text exists, missing when the requester can
// still paste them, and blank while the lookup runs or the song is instrumental.
func lyricState(e *party.Entry) string {
	switch entryLyrics(e).Status {
	case lyrics.Timed:
		return "synced"
	case lyrics.PlainOnly:
		return "plain"
	case lyrics.NotFound, lyrics.LookupFailed:
		return "missing"
	}
	return ""
}

// intSetting reads a numeric stage setting; -1 means the host has not set it.
func (s *Server) intSetting(ctx context.Context, key string) int {
	n, err := strconv.Atoi(s.store.Setting(ctx, key, "-1"))
	if err != nil {
		return -1
	}
	return n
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
