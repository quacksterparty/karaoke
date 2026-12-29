package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"quackster/internal/party"
	"quackster/internal/web/api"
)

// writeRoomRefused is the one refusal for a browser without a guest place. An
// ended party deletes its guest sessions, so it lands here too: the room treats
// it as "no party any more" and clears anything it was showing.
func writeRoomRefused(w http.ResponseWriter) {
	writeAPIError(w, http.StatusUnauthorized, "unauthenticated", "Open your party invite link to join the queue.")
}

func (s *Server) apiRoomState(w http.ResponseWriter, r *http.Request) {
	sess, p, ok := s.guestSession(r)
	if !ok {
		writeRoomRefused(w)
		return
	}
	state, err := s.roomState(r.Context(), sess)
	if errors.Is(err, party.ErrNoParty) {
		writeRoomRefused(w)
		return
	}
	if err != nil {
		slog.Error("reading the room failed", "party_id", p.ID, "err", err)
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not read the room.")
		return
	}
	writeJSON(w, http.StatusOK, state)
}

// roomState projects one SQLite revision, then samples playback for its attempt.
func (s *Server) roomState(ctx context.Context, sess *party.Session) (api.RoomState, error) {
	room, err := s.store.ReadRoom(ctx, sess)
	if err != nil {
		return api.RoomState{}, err
	}
	state := api.RoomState{
		Revision:      strconv.FormatInt(room.Revision, 10),
		Name:          room.Guest.Name,
		State:         room.Party.State,
		BoostSpent:    room.Guest.BoostSpent,
		Now:           s.nowPlaying(ctx, room.Current, room.Party, lyricViewer{guestID: room.Guest.ID}),
		Queue:         queueView(room.Queue, room.Guest),
		MissingLyrics: make([]string, 0),
	}
	for _, entry := range room.Queue {
		if entry.GuestID == room.Guest.ID && lyricState(entry) == "missing" {
			state.MissingLyrics = append(state.MissingLyrics, strconv.FormatInt(entry.ID, 10))
		}
	}
	return state, nil
}

// queueView maps rows in the play order Go read them. Capabilities are decided
// here, not in the browser: only the caller's own waiting request can be boosted,
// and only while the guest's one boost is unspent. The lyric badge is public, but
// the paste affordance stays on the caller's own songs.
func queueView(queue []*party.Entry, guest *party.Guest) []api.QueueEntry {
	out := make([]api.QueueEntry, 0, len(queue))
	for _, e := range queue {
		mine := e.GuestID == guest.ID
		out = append(out, api.QueueEntry{
			EntryID:  strconv.FormatInt(e.ID, 10),
			Guest:    e.GuestName,
			Title:    e.Title,
			Artist:   e.Artist,
			CoverURL: e.CoverURL,
			State:    e.State,
			Boosted:  e.BoostSeq.Valid && e.State == party.EntryWaiting,
			Mine:     mine,
			CanBoost: mine && e.State == party.EntryWaiting && !guest.BoostSpent,
			Lyrics:   lyricState(e),
			CanPaste: mine,
		})
	}
	return out
}

// nowPlaying samples the output for the current attempt; PlayID names that
// attempt so an older position sample is never shown against a newer song. The
// lyric view is scoped to the same attempt and to what this viewer may edit.
func (s *Server) nowPlaying(ctx context.Context, cur *party.Entry, p *party.Party, viewer lyricViewer) *api.NowPlaying {
	if cur == nil {
		return nil
	}
	now := &api.NowPlaying{
		PlayID:     strconv.FormatInt(p.ActivePlay, 10),
		EntryID:    strconv.FormatInt(cur.ID, 10),
		Title:      cur.Title,
		Artist:     cur.Artist,
		Album:      cur.Album,
		CoverURL:   cur.CoverURL,
		Requester:  cur.GuestName,
		DurationMs: cur.DurationMs,
		Lyrics:     nowLyrics(cur, int(p.LyricLine), viewer),
	}
	snap, ok := s.engine.PlaybackSnapshot(ctx, party.Attempt{
		PartyID: p.ID, PlayID: p.ActivePlay, TrackID: cur.TrackID,
		Duration: time.Duration(cur.DurationMs) * time.Millisecond,
	})
	if ok {
		now.Playing, now.Position = snap.Playing, snap.Position.Seconds()
	}
	return now
}

func (s *Server) apiRoomBoost(w http.ResponseWriter, r *http.Request) {
	sess, p, ok := s.guestSession(r)
	if !ok {
		writeRoomRefused(w)
		return
	}
	entryID, err := strconv.ParseInt(r.PathValue("entryId"), 10, 64)
	if err != nil || entryID <= 0 {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "Send a numeric entry id.")
		return
	}
	if err := s.store.Boost(r.Context(), p.ID, sess.GuestID, entryID); err != nil {
		switch {
		case errors.Is(err, party.ErrBoostSpent):
			writeAPIError(w, http.StatusConflict, "boost_spent", "You already used your boost this party.")
		case errors.Is(err, party.ErrNotYourEntry):
			writeAPIError(w, http.StatusForbidden, "not_your_entry", "You can only boost your own song.")
		case errors.Is(err, party.ErrNotWaiting):
			writeAPIError(w, http.StatusConflict, "not_waiting", "That song can no longer be boosted.")
		default:
			slog.Error("boost failed", "party_id", p.ID, "entry_id", entryID, "err", err)
			writeAPIError(w, http.StatusInternalServerError, "internal", "Could not boost that song.")
		}
		return
	}
	state, err := s.roomState(r.Context(), sess)
	if errors.Is(err, party.ErrNoParty) {
		writeRoomRefused(w)
		return
	}
	if err != nil {
		slog.Error("reading the room after a boost failed", "party_id", p.ID, "err", err)
		writeAPIError(w, http.StatusInternalServerError, "internal", "That song was boosted, but the room could not be reread.")
		return
	}
	writeJSON(w, http.StatusOK, state)
}
