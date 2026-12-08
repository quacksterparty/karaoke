package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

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
	if sinceOK && playOK && since == state.LyricsRevision && play == state.PlayID {
		state.Lyrics = nil
	}
	writeJSON(w, http.StatusOK, stageView(state))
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

// stageView formats one stage read for the JSON contract. The Go numbers are
// exact, so formatting them is lossless; the browser only ever parses these
// decimal strings.
func stageView(v StageState) api.StageState {
	out := api.StageState{
		Revision:       strconv.FormatInt(v.Revision, 10),
		PlayID:         strconv.FormatInt(v.PlayID, 10),
		State:          v.State,
		Playing:        v.Playing,
		Position:       v.Position,
		SampledAt:      v.SampledAt,
		Output:         v.Output,
		QR:             v.QR,
		QRX:            v.QRX,
		QRY:            v.QRY,
		QRSize:         v.QRSize,
		LyricsRevision: strconv.FormatInt(v.LyricsRevision, 10),
		Lyrics:         v.Lyrics,
		Manual:         v.Manual,
		Cursor:         v.Cursor,
		CursorRevision: strconv.FormatInt(v.CursorRevision, 10),
		Queue:          make([]api.StageQueue, 0, len(v.Queue)),
	}
	if v.Idle != nil {
		out.Idle = &api.StageIdle{JoinURL: v.Idle.JoinURL, QR: v.Idle.QR}
	}
	if v.Track != nil {
		out.Track = &api.StageTrack{
			Title: v.Track.Title, Artist: v.Track.Artist, Requester: v.Track.Requester,
			DurationMs: v.Track.DurationMs, CoverURL: v.Track.CoverURL,
		}
	}
	for _, row := range v.Queue {
		out.Queue = append(out.Queue, api.StageQueue{
			Name: row.Name, Title: row.Title, Artist: row.Artist, CoverURL: row.CoverURL,
			Boosted: row.Boosted, Current: row.Current, Position: row.Position,
		})
	}
	return out
}
