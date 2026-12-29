package party

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"quackster/internal/catalog"
)

// slowTarget behaves like a real player: Play returns only once audio runs,
// which can take seconds. The test decides when each start completes.
type slowTarget struct {
	*FakeTarget
	started chan int64

	mu      sync.Mutex
	release map[int64]chan struct{}
}

func newSlowTarget(t *testing.T) *slowTarget {
	return &slowTarget{
		FakeTarget: newFakeTarget(t),
		started:    make(chan int64, 8),
		release:    map[int64]chan struct{}{},
	}
}

func (s *slowTarget) gate(playID int64) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.release[playID] == nil {
		s.release[playID] = make(chan struct{})
	}
	return s.release[playID]
}

func (s *slowTarget) Play(ctx context.Context, a Attempt) error {
	s.started <- a.PlayID
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.gate(a.PlayID):
		return s.FakeTarget.Play(ctx, a)
	}
}

func (s *slowTarget) waitStart(t *testing.T) int64 {
	t.Helper()
	select {
	case id := <-s.started:
		return id
	case <-time.After(5 * time.Second):
		t.Fatal("no song started")
		return 0
	}
}

func finished(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("the command is stuck behind the song that was starting")
		return nil
	}
}

// startingParty has song A mid-start and the rest waiting.
func startingParty(t *testing.T) (*Store, *Engine, *slowTarget, *Party, int64, <-chan error) {
	t.Helper()
	s := testStore(t)
	p, guests := joinTests(t, s, "Ada")
	for _, track := range []catalog.Track{songA, songB} {
		if _, err := s.Request(t.Context(), p.ID, guests[0].ID, track); err != nil {
			t.Fatal(err)
		}
	}
	target := newSlowTarget(t)
	engine := NewEngine(s, target)
	resumed := make(chan error, 1)
	go func() { resumed <- engine.Resume(t.Context(), p.ID) }()
	return s, engine, target, p, target.waitStart(t), resumed
}

// Skipping a song that is still starting must leave the player on the next
// song, whichever start would have answered last. Otherwise the end of that
// song is reported for the wrong attempt and the queue never moves on.
func TestSkipWhileASongIsStarting(t *testing.T) {
	t.Parallel()
	s, engine, target, p, first, resumed := startingParty(t)

	skipped := make(chan error, 1)
	go func() { skipped <- engine.Skip(t.Context(), p.ID, first) }()
	second := target.waitStart(t)
	close(target.gate(second))
	if err := finished(t, skipped); err != nil {
		t.Fatal(err)
	}
	close(target.gate(first)) // the abandoned start answers last
	if err := finished(t, resumed); err != nil {
		t.Fatal(err)
	}

	after, err := s.Party(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	cur, err := s.CurrentEntry(t.Context(), p.ID)
	if err != nil || cur == nil || cur.Title != "B" {
		t.Fatalf("current = %+v, %v", cur, err)
	}
	if _, ok := target.Snapshot(t.Context(), engine.attempt(after, cur)); !ok || after.State != StateRunning {
		t.Fatalf("the player is not on the current song; party is %s", after.State)
	}
}

func TestPauseWhileASongIsStarting(t *testing.T) {
	t.Parallel()
	s, engine, target, p, first, resumed := startingParty(t)

	paused := make(chan error, 1)
	go func() { paused <- engine.Pause(t.Context(), p.ID) }()
	if err := finished(t, paused); err != nil {
		t.Fatal(err)
	}
	close(target.gate(first))
	if err := finished(t, resumed); err != nil {
		t.Fatal(err)
	}
	after, err := s.Party(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	cur, err := s.CurrentEntry(t.Context(), p.ID)
	if err != nil || cur == nil || cur.Title != "A" {
		t.Fatalf("current = %+v, %v", cur, err)
	}
	if snap, ok := target.Snapshot(t.Context(), engine.attempt(after, cur)); after.State != StatePaused || (ok && snap.Playing) {
		t.Fatalf("paused party: state %s, playing %v", after.State, snap.Playing)
	}
}

// A stale skip names a song the room already left. It must not cancel the start
// of the one that followed.
func TestStaleSkipLeavesTheStartingSongAlone(t *testing.T) {
	t.Parallel()
	s, engine, target, p, first, resumed := startingParty(t)
	if err := engine.Skip(t.Context(), p.ID, first+7); !errors.Is(err, ErrStale) {
		t.Fatalf("stale skip = %v", err)
	}
	close(target.gate(first))
	if err := finished(t, resumed); err != nil {
		t.Fatal(err)
	}
	after, err := s.Party(t.Context())
	if err != nil || after.State != StateRunning || after.ActivePlay != first {
		t.Fatalf("party = %+v, %v", after, err)
	}
}
