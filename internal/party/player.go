package party

import (
	"context"
	"sync"
	"time"
)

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
}

func NewFakeTarget() *FakeTarget {
	p := &FakeTarget{ch: make(chan Event, 8)}
	go p.tick()
	return p
}

func (p *FakeTarget) Events() <-chan Event { return p.ch }

func (p *FakeTarget) tick() {
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for range t.C {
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
		if ended {
			p.ch <- Event{PartyID: cur.attempt.PartyID, PlayID: cur.attempt.PlayID}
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
