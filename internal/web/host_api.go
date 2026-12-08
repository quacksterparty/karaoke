package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"quackster/internal/party"
	"quackster/internal/web/api"
)

// Host actions are the console's transitions: one implementation of each, one
// JSON response shape.
var (
	errOutputUnavailable = errors.New("web: output cannot be changed here")
	errInconsistentState = errors.New("web: the room changed while it was read")
)

// hostSnapshotTries bounds the resync of a host read. The playback sample is
// taken after the SQLite window and can be a provider call, so a song change
// inside the window is retried instead of reported under the wrong attempt.
const hostSnapshotTries = 3

// requireHost answers true only for a signed-in host. A guest is a role
// refusal, not a missing session, so the console can tell the two apart.
func (s *Server) requireHost(w http.ResponseWriter, r *http.Request) bool {
	if s.hostSession(r) {
		return true
	}
	if _, _, ok := s.guestSession(r); ok {
		writeAPIError(w, http.StatusForbidden, "forbidden", "Sign in as the host to use the console.")
		return false
	}
	writeAPIError(w, http.StatusUnauthorized, "unauthenticated", "Sign in as the host to use the console.")
	return false
}

func (s *Server) apiHostState(w http.ResponseWriter, r *http.Request) {
	if !s.requireHost(w, r) {
		return
	}
	s.writeHostState(w, r)
}

// writeHostState answers with the snapshot the acting page then shows, so a
// host action refreshes the console without waiting for a push.
func (s *Server) writeHostState(w http.ResponseWriter, r *http.Request) {
	state, err := s.hostState(r.Context())
	switch {
	case errors.Is(err, errInconsistentState):
		writeAPIError(w, http.StatusServiceUnavailable, "inconsistent_state", "The room changed while it was read. Refresh.")
	case err != nil:
		slog.Error("reading the host state failed", "err", err)
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not read the console.")
	default:
		writeJSON(w, http.StatusOK, state)
	}
}

// hostState builds one host snapshot. The queue and the party row come from the
// same read window; the position sample may be a provider call, so it is only
// reported when the attempt did not move inside that window.
func (s *Server) hostState(ctx context.Context) (api.HostState, error) {
	p, err := s.store.Party(ctx)
	if errors.Is(err, party.ErrNoParty) {
		return s.inactiveHostState(ctx), nil
	}
	if err != nil {
		return api.HostState{}, err
	}
	revision := p.Revision
	for try := 0; try < hostSnapshotTries; try++ {
		read, err := s.readRoom(ctx, p.ID, revision)
		if errors.Is(err, party.ErrNoParty) {
			// The party ended, or a new one replaced it inside the read.
			if p, err = s.store.Party(ctx); errors.Is(err, party.ErrNoParty) {
				return s.inactiveHostState(ctx), nil
			} else if err != nil {
				return api.HostState{}, err
			}
			revision = p.Revision
			continue
		}
		if err != nil {
			return api.HostState{}, err
		}
		if read.party.Revision != read.revision {
			// readRoom ran out of retries: the data and the revision are from
			// different windows, so neither is reported.
			revision = read.party.Revision
			continue
		}
		now := s.nowPlaying(ctx, read.current, read.party, lyricViewer{host: true})
		latest, err := s.store.Party(ctx)
		if errors.Is(err, party.ErrNoParty) {
			return s.inactiveHostState(ctx), nil
		}
		if err != nil {
			return api.HostState{}, err
		}
		if latest.ID != read.party.ID || latest.ActivePlay != read.party.ActivePlay {
			// The party or the song changed while the sample was taken: retry,
			// rather than showing an old attempt as current.
			p, revision = latest, latest.Revision
			continue
		}
		return api.HostState{
			Revision:    strconv.FormatInt(read.revision, 10),
			Active:      true,
			State:       read.party.State,
			InviteURL:   s.joinURL(read.party),
			InviteQR:    s.qr(s.joinURL(read.party)),
			Output:      s.outputName(),
			OutputID:    s.outputID(),
			OutputReady: s.outputReady(),
			Now:         now,
			Queue:       hostQueueView(read.queue),
		}, nil
	}
	return api.HostState{}, errInconsistentState
}

// inactiveHostState is the no-party console. The revision is the store's
// counter, which outlives the party, so an ended party still moves forward.
func (s *Server) inactiveHostState(ctx context.Context) api.HostState {
	return api.HostState{
		Revision:    strconv.FormatInt(s.store.Revision(ctx), 10),
		State:       "",
		Output:      s.outputName(),
		OutputID:    s.outputID(),
		OutputReady: s.outputReady(),
		Queue:       []api.QueueEntry{},
	}
}

// outputReady reports whether a song could play: the fake player always can,
// a configured provider only once the host picked a player.
func (s *Server) outputReady() bool {
	name := s.picker().Name
	return name == nil || name() != ""
}

// hostQueueView projects the queue for the console. Removal is a host
// capability decided here, never inferred from a row in the browser; the host
// may also paste lyrics for any row, so the badge and its affordance both come
// from Go.
func hostQueueView(queue []*party.Entry) []api.QueueEntry {
	out := make([]api.QueueEntry, 0, len(queue))
	for _, e := range queue {
		out = append(out, api.QueueEntry{
			EntryID:   strconv.FormatInt(e.ID, 10),
			Guest:     e.GuestName,
			Title:     e.Title,
			Artist:    e.Artist,
			CoverURL:  e.CoverURL,
			State:     e.State,
			Boosted:   e.BoostSeq.Valid && e.State == party.EntryWaiting,
			CanRemove: e.State == party.EntryWaiting,
			Lyrics:    lyricState(e),
			CanPaste:  true,
		})
	}
	return out
}

// apiHostOutputs lists the players on demand. It is separate from the live
// snapshot because a listing may call the provider.
func (s *Server) apiHostOutputs(w http.ResponseWriter, r *http.Request) {
	if !s.requireHost(w, r) {
		return
	}
	choices, err := s.outputChoices(r.Context())
	if err != nil {
		slog.Warn("listing players failed", "err", err)
		writeAPIError(w, http.StatusBadGateway, "outputs_unavailable", "Could not list the room outputs. Try again.")
		return
	}
	writeJSON(w, http.StatusOK, choices)
}

func (s *Server) outputChoices(ctx context.Context) (api.OutputsResponse, error) {
	resp := api.OutputsResponse{CurrentID: s.outputID(), Outputs: []api.OutputChoice{}}
	picker := s.picker()
	if picker.List == nil {
		return resp, nil
	}
	opts, err := picker.List(ctx)
	if err != nil {
		return api.OutputsResponse{}, err
	}
	for _, o := range opts {
		resp.Outputs = append(resp.Outputs, api.OutputChoice{
			ID:       o.ID,
			Label:    outputLabel(o, opts),
			Selected: o.ID == resp.CurrentID,
		})
	}
	return resp, nil
}

// outputLabel names a player, with a short id when another player shares the
// name: two browser tabs of the same web player are otherwise identical rows.
func outputLabel(o OutputOption, opts []OutputOption) string {
	for _, other := range opts {
		if other.ID != o.ID && other.Name == o.Name {
			return o.Name + " · " + o.ID[:min(6, len(o.ID))]
		}
	}
	return o.Name
}

func (s *Server) apiHostOutput(w http.ResponseWriter, r *http.Request) {
	if !s.requireHost(w, r) {
		return
	}
	var req api.OutputSelectRequest
	if err := decodeJSON(w, r, &req); err != nil || req.OutputID == "" {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "Send a JSON body with output_id.")
		return
	}
	if _, err := s.chooseOutput(r.Context(), req.OutputID); err != nil {
		if errors.Is(err, errOutputUnavailable) {
			writeAPIError(w, http.StatusBadRequest, "outputs_unavailable", "Output cannot be changed here.")
			return
		}
		slog.Warn("output select failed", "player", req.OutputID, "err", err)
		writeAPIError(w, http.StatusConflict, "output_unavailable", "Could not use that output. Pick another.")
		return
	}
	s.writeHostState(w, r)
}

func (s *Server) apiHostStart(w http.ResponseWriter, r *http.Request) {
	if !s.requireHost(w, r) {
		return
	}
	if !s.outputReady() {
		writeAPIError(w, http.StatusConflict, "no_output", "Pick the room output first.")
		return
	}
	if _, err := s.store.EnsureParty(r.Context()); err != nil {
		slog.Error("starting a party failed", "err", err)
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not start the party.")
		return
	}
	s.writeHostState(w, r)
}

func (s *Server) apiHostPlay(w http.ResponseWriter, r *http.Request) {
	s.apiHostAction(w, r, func(ctx context.Context, p *party.Party) error {
		return s.playParty(ctx, p)
	})
}

func (s *Server) apiHostPause(w http.ResponseWriter, r *http.Request) {
	s.apiHostAction(w, r, func(ctx context.Context, p *party.Party) error {
		return s.pauseParty(ctx, p)
	})
}

func (s *Server) apiHostEnd(w http.ResponseWriter, r *http.Request) {
	s.apiHostAction(w, r, func(ctx context.Context, p *party.Party) error {
		return s.endParty(ctx, p)
	})
}

func (s *Server) apiHostSkip(w http.ResponseWriter, r *http.Request) {
	if !s.requireHost(w, r) {
		return
	}
	var req api.SkipRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "Send a JSON body with play_id.")
		return
	}
	playID, err := strconv.ParseInt(req.PlayID, 10, 64)
	if err != nil || playID <= 0 {
		// The console must name the attempt it showed; guessing would skip the
		// next song when the operator's view is stale.
		writeAPIError(w, http.StatusBadRequest, "bad_request", "Send the playback attempt you are looking at.")
		return
	}
	s.apiHostAction(w, r, func(ctx context.Context, p *party.Party) error {
		return s.skipAttempt(ctx, p, playID)
	})
}

// apiHostAction runs one host mutation and answers with the fresh snapshot.
func (s *Server) apiHostAction(w http.ResponseWriter, r *http.Request, fn func(context.Context, *party.Party) error) {
	if !s.requireHost(w, r) {
		return
	}
	p, err := s.store.Party(r.Context())
	if errors.Is(err, party.ErrNoParty) {
		writeAPIError(w, http.StatusConflict, "no_party", "Start a party first.")
		return
	}
	if err != nil {
		slog.Error("party lookup failed", "err", err)
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not read the party.")
		return
	}
	if err := fn(r.Context(), p); err != nil {
		writeHostActionError(w, p, err)
		return
	}
	s.writeHostState(w, r)
}

func writeHostActionError(w http.ResponseWriter, p *party.Party, err error) {
	slog.Warn("host action failed", "party_id", p.ID, "err", err)
	switch {
	case errors.Is(err, party.ErrStale):
		writeAPIError(w, http.StatusConflict, "stale_attempt", "That song already changed. Check the current song, then press Skip again.")
	case errors.Is(err, party.ErrNotRunning):
		writeAPIError(w, http.StatusConflict, "not_running", "Nothing is playing right now.")
	case errors.Is(err, party.ErrNoParty):
		writeAPIError(w, http.StatusConflict, "no_party", "That party ended. Start a new one.")
	case errors.Is(err, party.ErrNoOutput):
		writeAPIError(w, http.StatusConflict, "no_output", "Pick the room output first.")
	case errors.Is(err, party.ErrNotWaiting):
		writeAPIError(w, http.StatusConflict, "not_waiting", "That song is not waiting in the queue any more.")
	default:
		writeAPIError(w, http.StatusInternalServerError, "internal", "That action did not complete. Check the room and try again.")
	}
}

func (s *Server) apiHostRemove(w http.ResponseWriter, r *http.Request) {
	if !s.requireHost(w, r) {
		return
	}
	entryID, err := strconv.ParseInt(r.PathValue("entryId"), 10, 64)
	if err != nil || entryID <= 0 {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "Send a numeric entry id.")
		return
	}
	s.apiHostAction(w, r, func(ctx context.Context, p *party.Party) error {
		return s.removeEntry(ctx, p, entryID)
	})
}

// --- console actions ---

func (s *Server) chooseOutput(ctx context.Context, playerID string) (string, error) {
	picker := s.picker()
	if picker.Select == nil {
		return "", errOutputUnavailable
	}
	if p := s.partyOrNil(ctx); p != nil && p.CurrentEntry.Valid {
		slog.Info("host is moving the output mid-party", "party_id", p.ID, "player", playerID)
	}
	name, err := picker.Select(ctx, playerID)
	if err != nil {
		return "", err
	}
	if err := s.store.SaveOutput(ctx, playerID, name); err != nil {
		return "", err
	}
	return name, nil
}

func (s *Server) playParty(ctx context.Context, p *party.Party) error {
	return s.engine.Resume(ctx, p.ID)
}

func (s *Server) pauseParty(ctx context.Context, p *party.Party) error {
	return s.engine.Pause(ctx, p.ID)
}

// skipAttempt closes exactly the attempt the operator named. Zero never
// reaches here from the JSON API: it would skip whatever is current.
func (s *Server) skipAttempt(ctx context.Context, p *party.Party, playID int64) error {
	return s.engine.Skip(ctx, p.ID, playID)
}

func (s *Server) endParty(ctx context.Context, p *party.Party) error {
	return s.engine.End(ctx, p.ID)
}

func (s *Server) removeEntry(ctx context.Context, p *party.Party, entryID int64) error {
	return s.store.Remove(ctx, p.ID, entryID, 0, true)
}
