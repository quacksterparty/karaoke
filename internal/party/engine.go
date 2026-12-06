package party

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

var ErrNoAttempt = errors.New("no playback attempt")

// Engine owns playback transitions: one attempt at a time, identified by the
// party's active play ID.
type Engine struct {
	store *Store

	mu      sync.Mutex
	target  Target
	swapped chan struct{}
	wake    chan struct{}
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

// SetTarget swaps the output between parties and wakes Run so it listens to
// the new target's events instead of the old one.
func (e *Engine) SetTarget(t Target) {
	e.mu.Lock()
	e.target = t
	e.mu.Unlock()
	select {
	case e.swapped <- struct{}{}:
	default:
	}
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
	p, err := e.store.Party(ctx)
	if err != nil || p == nil || p.CurrentEntry.Valid {
		return
	}
	if err := e.Resume(ctx, p.ID); err != nil {
		slog.Error("engine: autostart failed", "party_id", p.ID, "err", err)
	}
}

func (e *Engine) ended(ctx context.Context, ev Event) {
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
	if expectPlay != 0 && p.ActivePlay != expectPlay {
		return ErrStale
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
	err := e.Target().Play(ctx, e.attempt(p, entry))
	if err != nil {
		// Keep the request for an explicit Resume retry instead of skipping on.
		if _, serr := e.store.SetState(ctx, p.ID, StatePaused); serr != nil {
			return errors.Join(err, serr)
		}
		return err
	}
	_, err = e.store.SetState(ctx, p.ID, StateRunning)
	return err
}
