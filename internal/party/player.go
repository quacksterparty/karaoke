package party

import (
	"context"
	"errors"
	"sync"
	"time"
)

// ErrNoOutput is returned until the host picks a room output.
var ErrNoOutput = errors.New("party: no output selected")

// Event is a terminal playback report for one attempt. The engine only trusts
// it when the play ID still matches the party's active attempt.
type Event struct {
	PartyID int64
	PlayID  int64
}

// Attempt identifies one playback of one queue entry.
type Attempt struct {
	PartyID  int64
	PlayID   int64
	TrackID  string
	Duration time.Duration
}

// Snapshot is what the target currently observes for an attempt.
type Snapshot struct {
	Playing  bool
	Position time.Duration
}

// Target is the one fixed playback destination. Implementations report natural
// ends on Events and never start audio without Play.
type Target interface {
	Play(ctx context.Context, a Attempt) error
	Pause(ctx context.Context, a Attempt) error
	Resume(ctx context.Context, a Attempt) error
	Stop(ctx context.Context) error
	// Snapshot returns ok=false when the target is not on this attempt.
	Snapshot(ctx context.Context, a Attempt) (Snapshot, bool)
	// ItemID is the queue item this target started for the attempt, or "" when
	// it is not on that attempt. The engine persists it so a restart can find
	// the track again.
	ItemID(a Attempt) string
	// Adopt re-attaches to an item Play captured before a restart and reports
	// what the player sees now. It must not start or stop audio. ok=false means
	// the player is no longer on that item, so a stale record cannot pretend.
	Adopt(ctx context.Context, a Attempt, itemID string) (Snapshot, bool)
	Events() <-chan Event
}

type fakeAttempt struct {
	attempt Attempt
	elapsed time.Duration
	paused  bool
	last    time.Time
}

// FakeTarget plays nothing; it advances a clock so queue transitions and the
// stage can be rehearsed and tested without a provider.
type FakeTarget struct {
	mu  sync.Mutex
	cur *fakeAttempt
	ch  chan Event

	stop    chan struct{}
	stopped sync.Once
	ticking sync.WaitGroup
}

func NewFakeTarget() *FakeTarget {
	p := &FakeTarget{ch: make(chan Event, 8), stop: make(chan struct{})}
	p.ticking.Add(1)
	go p.tick()
	return p
}

// Close stops the clock goroutine. Development keeps one for the life of the
// process; tests close theirs so a leak check has nothing to find.
func (p *FakeTarget) Close() {
	p.stopped.Do(func() { close(p.stop) })
	p.ticking.Wait()
}

func (p *FakeTarget) Events() <-chan Event { return p.ch }

func (p *FakeTarget) tick() {
	defer p.ticking.Done()
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-p.stop:
			return
		case <-t.C:
		}
		p.mu.Lock()
		cur := p.cur
		if cur == nil || cur.paused {
			p.mu.Unlock()
			continue
		}
		cur.elapsed += time.Since(cur.last)
		cur.last = time.Now()
		ended := cur.elapsed >= cur.attempt.Duration
		if ended {
			p.cur = nil
		}
		p.mu.Unlock()
		if !ended {
			continue
		}
		select {
		case p.ch <- Event{PartyID: cur.attempt.PartyID, PlayID: cur.attempt.PlayID}:
		case <-p.stop:
			return
		}
	}
}

func (p *FakeTarget) Play(_ context.Context, a Attempt) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cur = &fakeAttempt{attempt: a, last: time.Now()}
	return nil
}

func (p *FakeTarget) Pause(_ context.Context, a Attempt) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cur == nil || p.cur.attempt.PlayID != a.PlayID {
		return nil
	}
	if !p.cur.paused {
		p.cur.elapsed += time.Since(p.cur.last)
		p.cur.paused = true
	}
	return nil
}

func (p *FakeTarget) Resume(_ context.Context, a Attempt) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cur == nil || p.cur.attempt.PlayID != a.PlayID {
		return ErrNoAttempt
	}
	if p.cur.paused {
		p.cur.paused = false
		p.cur.last = time.Now()
	}
	return nil
}

// ItemID is a stable marker: the fake has no player queue to name.
func (p *FakeTarget) ItemID(a Attempt) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cur == nil || p.cur.attempt.PlayID != a.PlayID {
		return ""
	}
	return "fake"
}

func (p *FakeTarget) Adopt(_ context.Context, a Attempt, itemID string) (Snapshot, bool) {
	if itemID == "" {
		return Snapshot{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cur == nil {
		p.cur = &fakeAttempt{attempt: a, last: time.Now()}
	}
	if p.cur.attempt.PlayID != a.PlayID {
		return Snapshot{}, false
	}
	pos := p.cur.elapsed
	if !p.cur.paused {
		pos += time.Since(p.cur.last)
	}
	return Snapshot{Playing: !p.cur.paused, Position: pos}, true
}

func (p *FakeTarget) Stop(context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cur = nil
	return nil
}

func (p *FakeTarget) Snapshot(_ context.Context, a Attempt) (Snapshot, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cur == nil || p.cur.attempt.PlayID != a.PlayID {
		return Snapshot{}, false
	}
	pos := p.cur.elapsed
	if !p.cur.paused {
		pos += time.Since(p.cur.last)
	}
	return Snapshot{Playing: !p.cur.paused, Position: pos}, true
}

// NoTarget is the engine's target before a room output is chosen: every command
// fails and no end event ever arrives, so nothing can start by accident.
type NoTarget struct{}

func (NoTarget) Play(context.Context, Attempt) error   { return ErrNoOutput }
func (NoTarget) Pause(context.Context, Attempt) error  { return ErrNoOutput }
func (NoTarget) Resume(context.Context, Attempt) error { return ErrNoOutput }
func (NoTarget) Stop(context.Context) error            { return ErrNoOutput }

func (NoTarget) Snapshot(context.Context, Attempt) (Snapshot, bool) { return Snapshot{}, false }

func (NoTarget) ItemID(Attempt) string { return "" }

func (NoTarget) Adopt(context.Context, Attempt, string) (Snapshot, bool) {
	return Snapshot{}, false
}

// Events returns nil: a nil channel is never ready, so the engine waits for
// either a target swap or shutdown.
func (NoTarget) Events() <-chan Event { return nil }
