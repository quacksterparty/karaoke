package party

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

var ErrNoAttempt = errors.New("no playback attempt")

// errInterrupted ends a start that a newer command replaced.
var errInterrupted = errors.New("start interrupted by a newer command")

// Engine owns playback transitions: one attempt at a time, identified by the
// party's active play ID.
type Engine struct {
	store *Store

	// op is held for a whole transition. A start can take many seconds, and two
	// at once would leave the player on one song and the party on another.
	op sync.Mutex

	mu          sync.Mutex
	target      Target
	starting    playKey
	cancelStart context.CancelCauseFunc
	interrupted playKey
	swapped     chan struct{}
	wake        chan struct{}
}

type playKey struct{ party, play int64 }

// interrupt makes a command that replaces the current song take effect now
// instead of after its start. It names the attempt, so it cannot cancel a later
// one, and it also covers an attempt that is committed but not yet starting.
func (e *Engine) interrupt(p *Party) {
	key := playKey{p.ID, p.ActivePlay}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.interrupted = key
	if e.cancelStart != nil && e.starting == key {
		e.cancelStart(errInterrupted)
	}
}

// start runs Target.Play so that interrupt can end it.
func (e *Engine) start(ctx context.Context, a Attempt) error {
	key := playKey{a.PartyID, a.PlayID}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	e.mu.Lock()
	target := e.target
	e.starting, e.cancelStart = key, cancel
	if e.interrupted == key {
		cancel(errInterrupted)
	}
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.cancelStart = nil
		e.mu.Unlock()
	}()

	if errors.Is(context.Cause(ctx), errInterrupted) {
		return errInterrupted
	}
	if err := target.Play(ctx, a); err != nil {
		if errors.Is(context.Cause(ctx), errInterrupted) {
			return errInterrupted
		}
		return err
	}
	return nil
}

func NewEngine(store *Store, target Target) *Engine {
	return &Engine{
		store:   store,
		target:  target,
		swapped: make(chan struct{}, 1),
		wake:    make(chan struct{}, 1),
	}
}

// Target exposes the fixed playback destination for sampling.
func (e *Engine) Target() Target {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.target
}

// PlaybackSnapshot is for display only. Playback commands still check the target directly.
func (e *Engine) PlaybackSnapshot(ctx context.Context, attempt Attempt) (Snapshot, bool) {
	target := e.Target()
	if cached, ok := target.(interface {
		PlaybackSnapshot(Attempt) (Snapshot, bool)
	}); ok {
		return cached.PlaybackSnapshot(attempt)
	}
	return target.Snapshot(ctx, attempt)
}

// SetTarget swaps the output and wakes Run so it listens to the new target's
// events instead of the old one. It moves no audio: SwitchOutput is the
// host-facing switch that also carries the current song over.
func (e *Engine) SetTarget(t Target) {
	e.mu.Lock()
	e.target = t
	e.mu.Unlock()
	select {
	case e.swapped <- struct{}{}:
	default:
	}
}

// SwitchOutput moves the room to another output mid-party. The old player
// stops and a running song restarts from the top on the new one; a paused
// party stays paused and keeps its current request for the host to start.
func (e *Engine) SwitchOutput(ctx context.Context, t Target) error {
	if p, err := e.store.Party(ctx); err == nil {
		e.interrupt(p)
	}
	e.op.Lock()
	defer e.op.Unlock()
	p, err := e.store.Party(ctx)
	if errors.Is(err, ErrNoParty) {
		p = nil
	} else if err != nil {
		return err
	}
	// The attempt is invalidated before the old player stops, so a late end
	// event from it cannot advance the queue while the song moves.
	var cur *Entry
	if p != nil && p.CurrentEntry.Valid && p.State == StateRunning {
		if cur, err = e.store.CurrentEntry(ctx, p.ID); err != nil {
			return err
		}
		if cur != nil {
			if p, err = e.store.NewAttempt(ctx, p.ID); err != nil {
				return err
			}
		}
	}
	if err := e.Target().Stop(ctx); err != nil && !errors.Is(err, ErrNoOutput) {
		// The new output is already open, so the room still gets its song;
		// a player that will not stop must not block the move.
		slog.Warn("engine: could not stop the old output", "err", err)
	}
	e.SetTarget(t)
	if cur == nil {
		return nil
	}
	// A failed start parks the party paused, the same as any other start.
	if err := e.play(ctx, p, cur); err != nil {
		slog.Error("engine: could not start the song on the new output", "party_id", p.ID, "err", err)
	}
	return nil
}

// Run drains natural-end reports and queue nudges until ctx is cancelled.
func (e *Engine) Run(ctx context.Context) {
	for {
		t := e.Target()
		select {
		case <-ctx.Done():
			return
		case <-e.swapped:
		case <-e.wake:
			e.autostart(ctx)
		case ev := <-t.Events():
			e.ended(ctx, ev)
		}
	}
}

// Wake asks the engine to start the queue head when nothing is playing. It
// never blocks the request that queued the song, and repeated asks coalesce.
func (e *Engine) Wake() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// autostart plays a song that arrived while the queue was empty: the first
// request of the night should not wait for the host. A parked attempt is left
// alone, so a pause the host asked for is never overridden.
func (e *Engine) autostart(ctx context.Context) {
	e.op.Lock()
	defer e.op.Unlock()
	p, err := e.store.Party(ctx)
	if err != nil || p == nil || p.CurrentEntry.Valid {
		return
	}
	if err := e.resume(ctx, p.ID); err != nil {
		slog.Error("engine: autostart failed", "party_id", p.ID, "err", err)
	}
}

func (e *Engine) ended(ctx context.Context, ev Event) {
	e.op.Lock()
	defer e.op.Unlock()
	p, err := e.store.Party(ctx)
	if err != nil {
		slog.Warn("engine: party lookup failed for end event", "play_id", ev.PlayID, "err", err)
		return
	}
	// A late or duplicate terminal event for an attempt that already advanced.
	if p.ID != ev.PartyID || p.ActivePlay != ev.PlayID {
		slog.Debug("engine: ignoring stale end event", "party_id", p.ID, "play_id", ev.PlayID, "active_play", p.ActivePlay)
		return
	}
	if err := e.advance(ctx, p, EntryFinished, true); err != nil {
		slog.Error("engine: advance after end failed", "party_id", p.ID, "err", err)
	}
}

// Resume starts the next waiting song, or replays/resumes the current one.
// After a restart the old attempt is gone, so the current request restarts.
func (e *Engine) Resume(ctx context.Context, partyID int64) error {
	e.op.Lock()
	defer e.op.Unlock()
	return e.resume(ctx, partyID)
}

func (e *Engine) resume(ctx context.Context, partyID int64) error {
	p, err := e.store.Party(ctx)
	if err != nil {
		return err
	}
	if !p.CurrentEntry.Valid {
		return e.advance(ctx, p, "", true)
	}
	cur, err := e.store.CurrentEntry(ctx, partyID)
	if err != nil {
		return err
	}
	if cur == nil {
		return e.advance(ctx, p, "", true)
	}
	attempt := e.attempt(p, cur)
	if _, ok := e.Target().Snapshot(ctx, attempt); ok {
		if err := e.Target().Resume(ctx, attempt); err != nil {
			return err
		}
		_, err = e.store.SetState(ctx, p.ID, StateRunning)
		return err
	}
	p, err = e.store.NewAttempt(ctx, p.ID)
	if err != nil {
		return err
	}
	return e.play(ctx, p, cur)
}

func (e *Engine) Pause(ctx context.Context, partyID int64) error {
	p, err := e.store.Party(ctx)
	if err != nil {
		return err
	}
	e.interrupt(p)
	e.op.Lock()
	defer e.op.Unlock()
	if p, err = e.store.Party(ctx); err != nil {
		return err
	}
	if !p.CurrentEntry.Valid {
		return ErrNotRunning
	}
	cur, err := e.store.CurrentEntry(ctx, partyID)
	if err != nil {
		return err
	}
	if cur != nil {
		if err := e.Target().Pause(ctx, e.attempt(p, cur)); err != nil {
			return err
		}
	}
	_, err = e.store.SetState(ctx, p.ID, StatePaused)
	return err
}

// Skip closes the current attempt. expectPlay names the attempt the caller was
// looking at: if a natural end already advanced past it, the skip is stale and
// does nothing, or a tap at the song change would consume the next song. Zero
// means "whatever is current". While paused it prepares the next entry without
// starting it.
func (e *Engine) Skip(ctx context.Context, partyID, expectPlay int64) error {
	p, err := e.store.Party(ctx)
	if err != nil {
		return err
	}
	if expectPlay == 0 {
		expectPlay = p.ActivePlay
	}
	if p.ActivePlay != expectPlay {
		return ErrStale
	}
	e.interrupt(p)
	e.op.Lock()
	defer e.op.Unlock()
	if p, err = e.store.Party(ctx); err != nil {
		return err
	}
	if p.ActivePlay != expectPlay {
		return ErrStale // the song ended while this waited
	}
	if !p.CurrentEntry.Valid {
		return ErrNotRunning
	}
	if err := e.Target().Stop(ctx); err != nil {
		return err
	}
	return e.advance(ctx, p, EntrySkipped, p.State == StateRunning)
}

func (e *Engine) End(ctx context.Context, partyID int64) error {
	if p, err := e.store.Party(ctx); err == nil {
		e.interrupt(p)
	}
	e.op.Lock()
	defer e.op.Unlock()
	// No output selected is not a failure to stop: clear the party anyway.
	if err := e.Target().Stop(ctx); err != nil && !errors.Is(err, ErrNoOutput) {
		// Still clear the party: a check that cannot stop the room must not
		// keep the invite alive.
		_ = e.store.EndParty(ctx, partyID)
		return err
	}
	return e.store.EndParty(ctx, partyID)
}

func (e *Engine) advance(ctx context.Context, p *Party, outcome string, running bool) error {
	next, entry, err := e.store.Advance(ctx, p.ID, p.ActivePlay, outcome, running)
	if errors.Is(err, ErrStale) {
		return nil // another terminal event already advanced this attempt
	}
	if err != nil {
		return err
	}
	if entry == nil || !running {
		if entry == nil {
			return e.Target().Stop(ctx)
		}
		return nil
	}
	return e.play(ctx, next, entry)
}

func (e *Engine) attempt(p *Party, entry *Entry) Attempt {
	return Attempt{
		PartyID:  p.ID,
		PlayID:   p.ActivePlay,
		TrackID:  entry.TrackID,
		Duration: time.Duration(entry.DurationMs) * time.Millisecond,
	}
}

func (e *Engine) play(ctx context.Context, p *Party, entry *Entry) error {
	a := e.attempt(p, entry)
	err := e.start(ctx, a)
	if errors.Is(err, errInterrupted) {
		// The command that interrupted decides what happens next; the player
		// may already have the song, so it is told to drop it.
		if err := e.Target().Stop(ctx); err != nil && !errors.Is(err, ErrNoOutput) {
			slog.Warn("engine: could not stop an interrupted start", "party_id", p.ID, "err", err)
		}
		return nil
	}
	if err != nil {
		// Keep the request for an explicit Resume retry instead of skipping on.
		if _, serr := e.store.SetState(ctx, p.ID, StatePaused); serr != nil {
			return errors.Join(err, serr)
		}
		return err
	}
	// Remember which player queue item this attempt became. Audio is already
	// running, so a write that fails only costs the next restart's recovery.
	if err := e.store.SavePlayTarget(ctx, a.PlayID, e.Target().ItemID(a)); err != nil {
		slog.Warn("engine: could not record the play target", "party_id", p.ID, "play_id", a.PlayID, "err", err)
	}
	_, err = e.store.SetState(ctx, p.ID, StateRunning)
	return err
}

// Restore re-attaches the target to the attempt a restart interrupted, so the
// stage keeps following the song and its natural end is still noticed. The
// player never stopped, so this starts nothing: it hands the target back the
// queue item it started before, and belief about it comes from what the player
// reports now. adopted reports whether the target is following that item, which
// tells the caller not to pause the track the room was left playing.
func (e *Engine) Restore(ctx context.Context) (adopted bool, err error) {
	p, err := e.store.Party(ctx)
	if errors.Is(err, ErrNoParty) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !p.CurrentEntry.Valid {
		return false, nil
	}
	playID, itemID, ok := e.store.PlayTarget(ctx)
	if !ok || itemID == "" {
		return false, nil
	}
	// Open invalidates a running attempt by bumping its play ID, so a record
	// from the previous process is one or two steps behind this one. Anything
	// older belongs to a song the party has already left.
	if playID != p.ActivePlay && playID+1 != p.ActivePlay {
		return false, nil
	}
	cur, err := e.store.CurrentEntry(ctx, p.ID)
	if err != nil {
		return false, err
	}
	if cur == nil {
		return false, nil
	}
	a := e.attempt(p, cur)
	snap, ok := e.Target().Adopt(ctx, a, itemID)
	if !ok {
		// The player is not on it: keep the invalidation and wait for the host.
		return false, nil
	}
	// The new attempt ID is the one nothing has played under yet, so record the
	// item against it; the next restart then lines up as well.
	if err := e.store.SavePlayTarget(ctx, a.PlayID, itemID); err != nil {
		slog.Warn("engine: could not record the adopted play target", "party_id", p.ID, "err", err)
	}
	if snap.Playing {
		// Audio never stopped, so reporting the room as paused would be a lie.
		if _, err := e.store.SetState(ctx, p.ID, StateRunning); err != nil {
			return true, err
		}
	}
	slog.Info("engine: reattached to the attempt left playing", "party_id", p.ID,
		"play_id", a.PlayID, "playing", snap.Playing, "position_s", snap.Position.Seconds())
	return true, nil
}
