package party

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"go.uber.org/goleak"

	"quackster/internal/catalog"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// newFakeTarget closes its clock goroutine when the test ends, so a leak check
// over the package has nothing left to report.
// TestMain fails the package when a test leaves a goroutine behind: the engine
// loop, the fake clock and the lookup worker all own one.
func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func newFakeTarget(t *testing.T) *FakeTarget {
	t.Helper()
	target := NewFakeTarget()
	t.Cleanup(target.Close)
	return target
}

func joinTests(t *testing.T, s *Store, names ...string) (*Party, []*Guest) {
	t.Helper()
	ctx := t.Context()
	p, err := s.EnsureParty(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var guests []*Guest
	for _, n := range names {
		g, err := s.Join(ctx, p.ID, n)
		if err != nil {
			t.Fatal(err)
		}
		guests = append(guests, g)
	}
	return p, guests
}

var (
	songA = catalog.Track{Provider: "fake", ID: "a", Title: "A", Artist: "x", DurationMs: 200_000}
	songB = catalog.Track{Provider: "fake", ID: "b", Title: "B", Artist: "x", DurationMs: 200_000}
	songC = catalog.Track{Provider: "fake", ID: "c", Title: "C", Artist: "x", DurationMs: 200_000}
	songD = catalog.Track{Provider: "fake", ID: "d", Title: "D", Artist: "x", DurationMs: 200_000}
)

func queueIDs(t *testing.T, s *Store, partyID int64) []int64 {
	t.Helper()
	q, err := s.Queue(t.Context(), partyID)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]int64, len(q))
	for i, e := range q {
		ids[i] = e.ID
	}
	return ids
}

func TestReadRoomKeepsQueueAndGuestAtOneRevision(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t)
	p, guests := joinTests(t, s, "Ada")
	ada := guests[0]
	session := &Session{PartyID: p.ID, GuestID: ada.ID}

	first, err := s.Request(ctx, p.ID, ada.ID, songA)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Request(ctx, p.ID, ada.ID, songB)
	if err != nil {
		t.Fatal(err)
	}
	playing, _, err := s.Advance(ctx, p.ID, p.ActivePlay, EntrySkipped, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Boost(ctx, p.ID, ada.ID, second.ID); err != nil {
		t.Fatal(err)
	}

	room, err := s.ReadRoom(ctx, session)
	if err != nil {
		t.Fatal(err)
	}
	if room.Revision <= playing.Revision || room.Party.Revision != room.Revision ||
		room.Party.ActivePlay != playing.ActivePlay {
		t.Fatalf("snapshot revision %d, party %+v", room.Revision, room.Party)
	}
	if len(room.Queue) != 2 || room.Current != room.Queue[0] || room.Current.ID != first.ID ||
		room.Queue[1].ID != second.ID || !room.Queue[1].BoostSeq.Valid || !room.Guest.BoostSpent {
		t.Fatalf("snapshot did not join the queue, current song, and boost: %+v", room)
	}

	if err := s.EndParty(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	idle, err := s.ReadRoom(ctx, nil)
	if err != nil || idle.Party != nil || idle.Revision <= room.Revision {
		t.Fatalf("inactive snapshot = %+v, err = %v", idle, err)
	}
	if _, err := s.EnsureParty(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadRoom(ctx, session); !errors.Is(err, ErrNoParty) {
		t.Fatalf("old guest could read the replacement party: %v", err)
	}
}

func TestWaitingCapAndDuplicates(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t)
	p, gs := joinTests(t, s, "Ada")
	g := gs[0]

	for _, tr := range []catalog.Track{songA, songB, songC} {
		if _, err := s.Request(ctx, p.ID, g.ID, tr); err != nil {
			t.Fatalf("request %s: %v", tr.ID, err)
		}
	}
	if _, err := s.Request(ctx, p.ID, g.ID, songD); !errors.Is(err, ErrTooManyWaiting) {
		t.Fatalf("4th waiting request: got %v", err)
	}
	if _, err := s.Request(ctx, p.ID, g.ID, songA); !errors.Is(err, ErrDuplicateSong) {
		t.Fatalf("duplicate request: got %v", err)
	}
	if got := len(queueIDs(t, s, p.ID)); got != 3 {
		t.Fatalf("queue len = %d, want 3", got)
	}
}

func TestBoostOrderAndOnce(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t)
	p, gs := joinTests(t, s, "Ada", "Bob")
	ada, bob := gs[0], gs[1]

	a, _ := s.Request(ctx, p.ID, ada.ID, songA)
	if _, err := s.Request(ctx, p.ID, bob.ID, songB); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Request(ctx, p.ID, ada.ID, songC); err != nil {
		t.Fatal(err)
	}
	if err := s.Boost(ctx, p.ID, ada.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Boost(ctx, p.ID, ada.ID, a.ID); !errors.Is(err, ErrBoostSpent) {
		t.Fatalf("second boost: got %v", err)
	}
	ids := queueIDs(t, s, p.ID)
	if len(ids) != 3 || ids[0] != a.ID {
		t.Fatalf("queue order = %v, want boosted first", ids)
	}
	// A guest cannot boost someone else's entry, and a boost must not spend the
	// other guest's boost.
	if err := s.Boost(ctx, p.ID, bob.ID, a.ID); !errors.Is(err, ErrNotYourEntry) {
		t.Fatalf("foreign boost: got %v", err)
	}
}

func TestBoostRaceSpendsOnce(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t)
	p, gs := joinTests(t, s, "Ada")
	g := gs[0]
	e, err := s.Request(ctx, p.ID, g.ID, songA)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	results := make([]error, 8)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = s.Boost(ctx, p.ID, g.ID, e.ID)
		}(i)
	}
	wg.Wait()
	ok := 0
	for _, err := range results {
		if err == nil {
			ok++
		}
	}
	if ok != 1 {
		t.Fatalf("successful boosts = %d, want 1", ok)
	}
}

func TestConcurrentRequestsKeepOrder(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t)
	p, gs := joinTests(t, s, "Ada", "Bob")

	var wg sync.WaitGroup
	for i, tr := range []catalog.Track{songA, songB, songC, songD} {
		wg.Add(1)
		go func(i int, tr catalog.Track) {
			defer wg.Done()
			if _, err := s.Request(ctx, p.ID, gs[i%2].ID, tr); err != nil {
				t.Errorf("request: %v", err)
			}
		}(i, tr)
	}
	wg.Wait()
	ids := queueIDs(t, s, p.ID)
	if len(ids) != 4 {
		t.Fatalf("queue = %v", ids)
	}
	for i := 1; i < len(ids); i++ {
		if ids[i] <= ids[i-1] {
			t.Fatalf("queue not in enqueue order: %v", ids)
		}
	}
}

func TestSkipRacingEndedAdvancesOnce(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t)
	p, gs := joinTests(t, s, "Ada")
	engine := NewEngine(s, newFakeTarget(t))

	if _, err := s.Request(ctx, p.ID, gs[0].ID, songA); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Request(ctx, p.ID, gs[0].ID, songB); err != nil {
		t.Fatal(err)
	}
	if err := engine.Resume(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	p, _ = s.Party(ctx)
	firstPlay := p.ActivePlay

	// Simulate skip and natural end for the same attempt at once.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _ = engine.Skip(ctx, p.ID, firstPlay) }()
	go func() {
		defer wg.Done()
		engine.ended(ctx, Event{PartyID: p.ID, PlayID: firstPlay})
	}()
	wg.Wait()

	p, _ = s.Party(ctx)
	q, err := s.Queue(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(q) != 1 || q[0].Title != "B" {
		t.Fatalf("queue after race = %+v, want only B", q)
	}
	if p.State != StateRunning {
		t.Fatalf("state = %s, want running", p.State)
	}
}

func TestSkipWhilePausedPreparesNext(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t)
	p, gs := joinTests(t, s, "Ada")
	engine := NewEngine(s, newFakeTarget(t))

	if _, err := s.Request(ctx, p.ID, gs[0].ID, songA); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Request(ctx, p.ID, gs[0].ID, songB); err != nil {
		t.Fatal(err)
	}
	if err := engine.Resume(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if err := engine.Pause(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if err := engine.Skip(ctx, p.ID, 0); err != nil {
		t.Fatal(err)
	}
	p, _ = s.Party(ctx)
	cur, err := s.CurrentEntry(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cur == nil || cur.Title != "B" {
		t.Fatalf("current = %+v, want B", cur)
	}
	if p.State != StatePaused {
		t.Fatalf("state = %s, want paused", p.State)
	}
}

func TestRestartRequiresResume(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "test.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	p, gs := joinTests(t, s, "Ada", "Bob")
	if _, err := s.Request(ctx, p.ID, gs[0].ID, songA); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Request(ctx, p.ID, gs[1].ID, songB); err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(s, newFakeTarget(t))
	if err := engine.Resume(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	before, _ := s.Party(ctx)
	invite := before.Invite
	s.Close()

	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	after, err := s2.Party(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if after.Invite != invite || after.State != StatePaused {
		t.Fatalf("after restart: invite=%s state=%s", after.Invite, after.State)
	}
	if after.ActivePlay == before.ActivePlay {
		t.Fatal("old attempt was not invalidated on restart")
	}
	cur, err := s2.CurrentEntry(ctx, after.ID)
	if err != nil || cur == nil || cur.Title != "A" {
		t.Fatalf("current after restart = %+v, %v", cur, err)
	}
	if _, ok := s2.LookupSession(ctx, "anything"); ok {
		t.Fatal("sessions must not survive an unknown token")
	}
	if _, err := s2.GuestByID(ctx, gs[0].ID); err != nil {
		t.Fatalf("guest lost on restart: %v", err)
	}
}

// A restart invalidates the attempt, but the player (Music Assistant) never
// stopped playing. The stored queue item is what lets the new process pick the
// song back up instead of freezing the stage at 0:00 and missing its end.
func TestRestartReattachesToTheAttemptLeftPlaying(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	p, gs := joinTests(t, s, "Ada")
	if _, err := s.Request(ctx, p.ID, gs[0].ID, songA); err != nil {
		t.Fatal(err)
	}
	if err := NewEngine(s, newFakeTarget(t)).Resume(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	s.Close()

	// The player keeps playing while this process is gone; the fresh target
	// stands in for it, still holding the queue item the dead process started.
	restarted, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	after, err := restarted.Party(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cur, err := restarted.CurrentEntry(ctx, after.ID)
	if err != nil || cur == nil {
		t.Fatalf("current request lost on restart: %+v %v", cur, err)
	}
	player := newFakeTarget(t)
	engine := NewEngine(restarted, player)

	// Nothing is adopted yet: this is the frozen stage, and a song that ends
	// without the queue ever noticing.
	if _, ok := player.Snapshot(ctx, engine.attempt(after, cur)); ok {
		t.Fatal("a fresh player must not appear to be on the old attempt")
	}

	adopted, err := engine.Restore(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !adopted {
		t.Fatal("the restart did not re-attach to the attempt left playing")
	}
	snap, ok := player.Snapshot(ctx, engine.attempt(after, cur))
	if !ok || !snap.Playing {
		t.Fatalf("after restart snapshot = %+v, ok=%v", snap, ok)
	}
	again, err := restarted.Party(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if again.State != StateRunning {
		t.Fatalf("the room never stopped playing, so the party is running, not %s", again.State)
	}
	if again.ActivePlay != after.ActivePlay {
		t.Fatalf("adopting must not start a new attempt: %d -> %d", after.ActivePlay, again.ActivePlay)
	}
}

// A record the player no longer has must not attach the party to the wrong
// track: without an output, re-attaching adopts nothing and the host resumes.
func TestRestoreWithoutTheItemKeepsThePartyPaused(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	p, gs := joinTests(t, s, "Ada")
	if _, err := s.Request(ctx, p.ID, gs[0].ID, songA); err != nil {
		t.Fatal(err)
	}
	if err := NewEngine(s, newFakeTarget(t)).Resume(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	s.Close()

	restarted, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	adopted, err := NewEngine(restarted, NoTarget{}).Restore(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if adopted {
		t.Fatal("nothing can be adopted without a player")
	}
	after, err := restarted.Party(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if after.State != StatePaused {
		t.Fatalf("state = %s, want paused so the host decides", after.State)
	}
}

// A record from a song the party has already left is ignored.
func TestRestoreIgnoresAStalePlayTarget(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t)
	p, gs := joinTests(t, s, "Ada")
	if _, err := s.Request(ctx, p.ID, gs[0].ID, songA); err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(s, newFakeTarget(t))
	if err := engine.Resume(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	p, err := s.Party(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SavePlayTarget(ctx, p.ActivePlay-3, "queue-item-from-three-songs-ago"); err != nil {
		t.Fatal(err)
	}
	cur, err := s.CurrentEntry(ctx, p.ID)
	if err != nil || cur == nil {
		t.Fatalf("current request lost: %+v %v", cur, err)
	}
	player := newFakeTarget(t)
	adopted, err := NewEngine(s, player).Restore(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if adopted {
		t.Fatal("a record older than the current attempt must not be adopted")
	}
	if _, ok := player.Snapshot(ctx, engine.attempt(p, cur)); ok {
		t.Fatal("a stale record must not make the player look busy")
	}
}

func TestLastSongEndsTheQueue(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t)
	p, gs := joinTests(t, s, "Ada")
	engine := NewEngine(s, newFakeTarget(t))
	if _, err := s.Request(ctx, p.ID, gs[0].ID, songA); err != nil {
		t.Fatal(err)
	}
	if err := engine.Resume(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	p, _ = s.Party(ctx)
	engine.ended(ctx, Event{PartyID: p.ID, PlayID: p.ActivePlay})

	p, err := s.Party(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if p.State != StateIdle || p.CurrentEntry.Valid {
		t.Fatalf("after the last song: state=%s current=%v, want idle and no current", p.State, p.CurrentEntry)
	}
	cur, err := s.CurrentEntry(ctx, p.ID)
	if err != nil || cur != nil {
		t.Fatalf("current entry = %+v, %v", cur, err)
	}
}

func TestEndPartyClearsEverything(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t)
	p, gs := joinTests(t, s, "Ada")
	tok, err := s.NewSession(ctx, "guest", p.ID, gs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(s, newFakeTarget(t))
	if err := engine.End(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PartyByInvite(ctx, p.Invite); !errors.Is(err, ErrNoParty) {
		t.Fatalf("invite still valid after end: %v", err)
	}
	if _, ok := s.LookupSession(ctx, tok); ok {
		t.Fatal("guest session survived end party")
	}
	if _, err := s.GuestByID(ctx, gs[0].ID); err == nil {
		t.Fatal("guest row survived end party")
	}
}

func TestNaturalEndAdvancesOnceUnderRace(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t)
	p, gs := joinTests(t, s, "Ada")
	player := newFakeTarget(t)
	engine := NewEngine(s, player)

	if _, err := s.Request(ctx, p.ID, gs[0].ID, songA); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Request(ctx, p.ID, gs[0].ID, songB); err != nil {
		t.Fatal(err)
	}
	if err := engine.Resume(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	active, _ := s.Party(ctx)

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			engine.ended(ctx, Event{PartyID: p.ID, PlayID: active.ActivePlay})
		}()
	}
	wg.Wait()
	q, err := s.Queue(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(q) != 1 || q[0].Title != "B" {
		t.Fatalf("queue = %+v, want only B", q)
	}
}

// Before the host picks a room output the engine has nothing to play, and the
// request must survive for a retry.
func TestNoOutputYet(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t)
	p, gs := joinTests(t, s, "Ada")
	engine := NewEngine(s, NoTarget{})
	if _, err := s.Request(ctx, p.ID, gs[0].ID, songA); err != nil {
		t.Fatal(err)
	}
	if err := engine.Resume(ctx, p.ID); !errors.Is(err, ErrNoOutput) {
		t.Fatalf("resume without an output: %v", err)
	}
	cur, err := s.CurrentEntry(ctx, p.ID)
	if err != nil || cur == nil || cur.Title != "A" {
		t.Fatalf("current request lost: %+v %v", cur, err)
	}
	// Ending a party is not blocked by having no output.
	if err := engine.End(ctx, p.ID); err != nil {
		t.Fatalf("end with no output: %v", err)
	}
	if _, err := s.Party(ctx); !errors.Is(err, ErrNoParty) {
		t.Fatalf("party survived end: %v", err)
	}
}

type failingTarget struct {
	err     error
	stopErr error
	events  chan Event
}

func (f *failingTarget) Play(context.Context, Attempt) error   { return f.err }
func (f *failingTarget) Pause(context.Context, Attempt) error  { return nil }
func (f *failingTarget) Resume(context.Context, Attempt) error { return f.err }
func (f *failingTarget) Stop(context.Context) error            { return f.stopErr }
func (f *failingTarget) Snapshot(context.Context, Attempt) (Snapshot, bool) {
	return Snapshot{}, false
}
func (f *failingTarget) ItemID(Attempt) string { return "" }
func (f *failingTarget) Adopt(context.Context, Attempt, string) (Snapshot, bool) {
	return Snapshot{}, false
}
func (f *failingTarget) Events() <-chan Event { return f.events }

func TestProviderFailureKeepsCurrentRequest(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t)
	p, gs := joinTests(t, s, "Ada")
	target := &failingTarget{err: errors.New("target down"), events: make(chan Event, 1)}
	engine := NewEngine(s, target)

	if _, err := s.Request(ctx, p.ID, gs[0].ID, songA); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Request(ctx, p.ID, gs[0].ID, songB); err != nil {
		t.Fatal(err)
	}
	if err := engine.Resume(ctx, p.ID); err == nil {
		t.Fatal("failed start must surface to the host")
	}
	p, _ = s.Party(ctx)
	if p.State != StatePaused {
		t.Fatalf("state = %s, want paused", p.State)
	}
	cur, err := s.CurrentEntry(ctx, p.ID)
	if err != nil || cur == nil || cur.Title != "A" {
		t.Fatalf("current = %+v, %v; a failed start must not consume the entry", cur, err)
	}
	q, _ := s.Queue(ctx, p.ID)
	if len(q) != 2 || q[1].Title != "B" {
		t.Fatalf("queue after failure = %+v", q)
	}
}

func TestEndPartyClearsEvenIfTargetFails(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t)
	p, _ := joinTests(t, s, "Ada")
	target := &failingTarget{stopErr: errors.New("target down"), events: make(chan Event, 1)}
	engine := NewEngine(s, target)
	if err := engine.End(ctx, p.ID); err == nil {
		t.Fatal("expected target failure to be reported")
	}
	if _, err := s.Party(ctx); !errors.Is(err, ErrNoParty) {
		t.Fatalf("party survived a failed end: %v", err)
	}
}

func TestEngineFollowsSwappedTarget(t *testing.T) {
	t.Parallel()
	// A synthetic clock: the engine goroutine and both fake clocks run in one
	// bubble, so a swap is observed by waiting rather than by sleeping.
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		s := testStore(t)
		p, gs := joinTests(t, s, "Ada")
		t1, t2 := NewFakeTarget(), NewFakeTarget()
		defer t1.Close()
		defer t2.Close()
		engine := NewEngine(s, t1)
		go engine.Run(ctx)
		synctest.Wait()

		for _, tr := range []catalog.Track{songA, songB} {
			if _, err := s.Request(ctx, p.ID, gs[0].ID, tr); err != nil {
				t.Fatal(err)
			}
		}
		if err := engine.Resume(ctx, p.ID); err != nil {
			t.Fatal(err)
		}
		p, _ = s.Party(ctx)
		playID := p.ActivePlay

		engine.SetTarget(t2)
		synctest.Wait()

		// The old target's event must not advance the queue after the swap.
		t1.ch <- Event{PartyID: p.ID, PlayID: playID}
		synctest.Wait()
		cur, err := s.CurrentEntry(ctx, p.ID)
		if err != nil || cur == nil || cur.Title != "A" {
			t.Fatalf("stale target advanced the queue: %+v %v", cur, err)
		}

		t2.ch <- Event{PartyID: p.ID, PlayID: playID}
		synctest.Wait()
		cur, err = s.CurrentEntry(ctx, p.ID)
		if err != nil || cur == nil || cur.Title != "B" {
			t.Fatalf("new target's end did not advance: %+v %v", cur, err)
		}
	})
}

func TestSwitchOutputRestartsTheSongOnTheNewPlayer(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		s := testStore(t)
		p, gs := joinTests(t, s, "Ada")
		t1, t2 := newFakeTarget(t), newFakeTarget(t)
		engine := NewEngine(s, t1)
		go engine.Run(ctx)
		synctest.Wait()

		for _, tr := range []catalog.Track{songA, songB} {
			if _, err := s.Request(ctx, p.ID, gs[0].ID, tr); err != nil {
				t.Fatal(err)
			}
		}
		if err := engine.Resume(ctx, p.ID); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		before, err := s.Party(ctx)
		if err != nil {
			t.Fatal(err)
		}

		if err := engine.SwitchOutput(ctx, t2); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		after, err := s.Party(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if after.ActivePlay == before.ActivePlay {
			t.Fatal("the switch must start a fresh attempt, not reuse the old one")
		}
		if after.State != StateRunning {
			t.Fatalf("state after the switch = %q, want %q", after.State, StateRunning)
		}
		cur, err := s.CurrentEntry(ctx, after.ID)
		if err != nil || cur == nil || cur.Title != songA.Title {
			t.Fatalf("current entry after the switch = %+v, %v", cur, err)
		}
		snap, ok := t2.Snapshot(ctx, engine.attempt(after, cur))
		if !ok || !snap.Playing {
			t.Fatalf("the new player is not playing the song: %+v %v", snap, ok)
		}
		if snap.Position > 2*time.Second {
			t.Fatalf("the song did not restart: position %s", snap.Position)
		}
		if _, ok := t1.Snapshot(ctx, engine.attempt(before, cur)); ok {
			t.Fatal("the old player is still playing")
		}
	})
}

func TestSwitchOutputWhilePausedLeavesTheSongForTheHost(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		s := testStore(t)
		p, gs := joinTests(t, s, "Ada")
		t1, t2 := newFakeTarget(t), newFakeTarget(t)
		engine := NewEngine(s, t1)
		go engine.Run(ctx)
		synctest.Wait()

		if _, err := s.Request(ctx, p.ID, gs[0].ID, songA); err != nil {
			t.Fatal(err)
		}
		if err := engine.Resume(ctx, p.ID); err != nil {
			t.Fatal(err)
		}
		if err := engine.Pause(ctx, p.ID); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		if err := engine.SwitchOutput(ctx, t2); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		paused, err := s.Party(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if paused.State != StatePaused {
			t.Fatalf("state after the switch = %q, want %q", paused.State, StatePaused)
		}
		cur, err := s.CurrentEntry(ctx, paused.ID)
		if err != nil || cur == nil {
			t.Fatalf("current entry = %+v, %v", cur, err)
		}
		if _, ok := t2.Snapshot(ctx, engine.attempt(paused, cur)); ok {
			t.Fatal("a paused party must not start on the new player")
		}

		// The host's Play is what starts it there.
		if err := engine.Resume(ctx, p.ID); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		running, err := s.Party(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if running.State != StateRunning {
			t.Fatalf("state after Play = %q, want %q", running.State, StateRunning)
		}
		if _, ok := t2.Snapshot(ctx, engine.attempt(running, cur)); !ok {
			t.Fatal("Play did not start the song on the new player")
		}
	})
}

func TestFirstRequestStartsPlayback(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		s := testStore(t)
		p, gs := joinTests(t, s, "Ada")
		engine := NewEngine(s, newFakeTarget(t))
		go engine.Run(ctx)
		synctest.Wait()

		// Nothing is playing, so the first request starts without the host.
		if _, err := s.Request(ctx, p.ID, gs[0].ID, songA); err != nil {
			t.Fatal(err)
		}
		engine.Wake()
		synctest.Wait()
		p, _ = s.Party(ctx)
		cur, err := s.CurrentEntry(ctx, p.ID)
		if err != nil || cur == nil || cur.Title != "A" {
			t.Fatalf("current = %+v, %v; want A", cur, err)
		}
		if p.State != StateRunning {
			t.Fatalf("state = %s, want running", p.State)
		}

		// A pause the host asked for is not overridden by a new request.
		if err := engine.Pause(ctx, p.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Request(ctx, p.ID, gs[0].ID, songB); err != nil {
			t.Fatal(err)
		}
		engine.Wake()
		synctest.Wait()
		p, _ = s.Party(ctx)
		if p.State != StatePaused {
			t.Fatalf("state after a request while paused = %s, want paused", p.State)
		}
	})
}

func TestOutputChoicePersists(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t)
	if _, _, ok := s.Output(ctx); ok {
		t.Fatal("fresh store already has an output choice")
	}
	if err := s.SaveOutput(ctx, "p1", "Web (Firefox on Linux)"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveOutput(ctx, "p2", "Kitchen"); err != nil {
		t.Fatal(err)
	}
	id, name, ok := s.Output(ctx)
	if !ok || id != "p2" || name != "Kitchen" {
		t.Fatalf("output = %q %q %v", id, name, ok)
	}
	if err := s.ClearOutput(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := s.Output(ctx); ok {
		t.Fatal("output survived being cleared")
	}
}

// TestRevisionOutlivesTheParty keeps the SSE contract honest: a revision is
// never reused, so a client that ignores anything not newer than what it has
// still sees the party end and the next party start.
func TestRevisionOutlivesTheParty(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t)
	p, gs := joinTests(t, s, "Ada")
	if _, err := s.Request(ctx, p.ID, gs[0].ID, songA); err != nil {
		t.Fatal(err)
	}
	p, err := s.Party(ctx)
	if err != nil {
		t.Fatal(err)
	}
	playing := p.Revision
	if err := s.EndParty(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	ended := s.Revision(ctx)
	if ended <= playing {
		t.Fatalf("revision after end = %d, playing party was %d", ended, playing)
	}
	next, err := s.EnsureParty(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if next.Revision <= ended {
		t.Fatalf("new party revision = %d, end was %d", next.Revision, ended)
	}
}
