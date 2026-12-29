package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"quackster/internal/lyrics"
	"quackster/internal/party"
	"quackster/internal/web/api"
)

// The stage read: one snapshot, formatted for the JSON contract. The stage
// snapshot's revisions and attempt id travel as decimal strings here, so the
// browser never rounds them.

// The invite QR must stay reachable: the corner handle may not shrink it below
// this, and a placement past any plausible screen is a stale or forged value.
const (
	qrMinSize      = 60
	qrMaxSize      = 600
	qrFarOffScreen = 10000
)

var errBadQR = errors.New("web: the qr geometry is not on the stage")

// apiStageState answers one poll of the room display. Since and play name what
// the caller already shows: the lyrics of that very attempt are then omitted,
// but a new attempt always receives its own payload even when the lyric revision
// matches, because another song's revision proves nothing about this one.
func (s *Server) apiStageState(w http.ResponseWriter, r *http.Request) {
	if !s.requireHost(w, r) {
		return
	}
	state, err := s.stageRead(r.Context())
	if err != nil {
		slog.Error("reading the stage failed", "err", err)
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not read the stage.")
		return
	}
	since, sinceOK := stageParam(r, "since")
	play, playOK := stageParam(r, "play")
	if sinceOK && playOK && strconv.FormatInt(since, 10) == state.LyricsRevision &&
		strconv.FormatInt(play, 10) == state.PlayID {
		state.Lyrics = nil
	}
	writeJSON(w, http.StatusOK, state)
}

// stageParam reads one numeric stage query parameter; a missing or malformed
// value is simply unknown, and the snapshot is then complete.
func stageParam(r *http.Request, key string) (int64, bool) {
	n, err := strconv.ParseInt(r.URL.Query().Get(key), 10, 64)
	return n, err == nil
}

// apiStageQR saves where the host dragged and how they sized the invite QR.
func (s *Server) apiStageQR(w http.ResponseWriter, r *http.Request) {
	if !s.requireHost(w, r) {
		return
	}
	var req api.StageQRRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "Send a JSON body with x, y and size.")
		return
	}
	if err := s.saveStageQR(r.Context(), req.X, req.Y, req.Size); err != nil {
		if errors.Is(err, errBadQR) {
			writeAPIError(w, http.StatusBadRequest, "bad_geometry", "That place on the stage does not fit the QR.")
			return
		}
		slog.Error("saving the stage qr failed", "err", err)
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not save the QR position.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// saveStageQR is the one rule for the invite placement. Each key is one known
// setting, so nothing derived from the request becomes a setting name.
func (s *Server) saveStageQR(ctx context.Context, x, y, size int) error {
	if x < 0 || y < 0 || x > qrFarOffScreen || y > qrFarOffScreen || size < qrMinSize || size > qrMaxSize {
		return errBadQR
	}
	for key, value := range map[string]int{"qr_x": x, "qr_y": y, "qr_size": size} {
		if err := s.store.SetSetting(ctx, key, strconv.Itoa(value)); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) stageRead(ctx context.Context) (api.StageState, error) {
	room, err := s.store.ReadRoom(ctx, nil)
	if err != nil {
		return api.StageState{}, err
	}
	state := api.StageState{
		Revision:       strconv.FormatInt(room.Revision, 10),
		PlayID:         "0",
		State:          party.StateIdle,
		Output:         s.outputName(),
		LyricsRevision: "0",
		CursorRevision: "0",
		Queue:          make([]api.StageQueue, 0, len(room.Queue)),
	}
	p := room.Party
	if p == nil {
		return state, nil
	}

	state.PlayID = strconv.FormatInt(p.ActivePlay, 10)
	state.State = p.State
	for i, entry := range room.Queue {
		state.Queue = append(state.Queue, api.StageQueue{
			Name:     entry.GuestName,
			Title:    entry.Title,
			Artist:   entry.Artist,
			CoverURL: entry.CoverURL,
			Boosted:  entry.BoostSeq.Valid && entry.State == party.EntryWaiting,
			Current:  entry.State == party.EntryCurrent,
			Position: i,
		})
	}
	join := s.joinURL(p)
	cur := room.Current
	if cur == nil {
		state.Idle = &api.StageIdle{JoinURL: join, QR: s.qr(join)}
		return state, nil
	}

	state.Track = &api.StageTrack{
		Title: cur.Title, Artist: cur.Artist, Requester: cur.GuestName,
		DurationMs: cur.DurationMs, CoverURL: cur.CoverURL,
	}
	state.SampledAt = time.Now().UnixMilli()
	if snap, ok := s.engine.PlaybackSnapshot(ctx, party.Attempt{
		PartyID: p.ID, PlayID: p.ActivePlay, TrackID: cur.TrackID,
		Duration: time.Duration(cur.DurationMs) * time.Millisecond,
	}); ok {
		state.Playing = snap.Playing
		state.Position = snap.Position.Seconds()
	}
	state.QR = s.qr(join)
	state.QRX = s.intSetting(ctx, "qr_x")
	state.QRY = s.intSetting(ctx, "qr_y")
	state.QRSize = s.intSetting(ctx, "qr_size")

	state.LyricsRevision = strconv.FormatInt(cur.LyricRev, 10)
	state.Cursor = int(p.LyricLine)
	state.CursorRevision = strconv.FormatInt(p.CursorRev, 10)
	payload := entryLyrics(cur)
	state.Manual = payload.Status == lyrics.PlainOnly
	state.Lyrics = &payload
	return state, nil
}

// intSetting reads a numeric stage setting; -1 means the host has not set it.
func (s *Server) intSetting(ctx context.Context, key string) int {
	n, err := strconv.Atoi(s.store.Setting(ctx, key, "-1"))
	if err != nil {
		return -1
	}
	return n
}
