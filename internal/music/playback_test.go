package music

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"quackster/internal/party"
)

func TestPlaybackSampleKeepsItsAnchorAndExpires(t *testing.T) {
	t.Parallel()
	now := time.Unix(100, 0)
	a := attemptState{itemID: "current"}
	q := playerQueue{
		State:         "playing",
		ElapsedTime:   10,
		ElapsedTimeAt: 50,
		PlaybackSpeed: 1.5,
		CurrentItem:   &queueItem{QueueItemID: "current"},
	}
	a.observePlayback(&q, now)
	a.observePlayback(&q, now.Add(time.Second)) // identical sample refreshes, but doesn't re-anchor

	snapshot, ok := a.playback.snapshot(now.Add(2 * time.Second))
	if !ok || !snapshot.Playing || snapshot.Position != 13*time.Second {
		t.Fatalf("snapshot = %+v, ok = %v; want 13s and playing", snapshot, ok)
	}
	later := now.Add(maxPlaybackSampleAge + 2*time.Second)
	if _, ok := a.playback.snapshot(later); ok {
		t.Fatal("display cache extrapolated a stale observation")
	}
	a.observePlayback(&q, later)
	if _, ok := a.playback.snapshot(later); ok {
		t.Fatal("a repeated playing sample extended the stale anchor")
	}

	q.ElapsedTimeAt = 1 // a fresh HTTP read can reset the provider clock
	a.observePlayback(&q, later)
	if snapshot, ok := a.playback.snapshot(later); !ok || snapshot.Position != 10*time.Second {
		t.Fatalf("display did not recover from a clock reset: %+v, ok = %v", snapshot, ok)
	}

	q.CurrentItem = &queueItem{QueueItemID: "replacement"}
	a.observePlayback(&q, later)
	if _, ok := a.playback.snapshot(later); ok {
		t.Fatal("display cache retained playback for a replaced item")
	}
}

func TestPlaybackPollFeedsDisplayAndHandoff(t *testing.T) {
	t.Parallel()
	f := newFakeMA()
	tg := &Target{c: open(t, f), events: make(chan party.Event, 1)}
	ctx := t.Context()
	a := party.Attempt{
		PartyID: 1, PlayID: 7, TrackID: "tidal--x://track/1", Duration: time.Minute,
	}
	if err := tg.Play(ctx, a); err != nil {
		t.Fatal(err)
	}
	f.set("idle", 34, false)
	_, _, before := f.snapshot()
	tg.pollPlayback(ctx)
	for range 3 {
		snapshot, ok := tg.PlaybackSnapshot(a)
		if !ok || snapshot.Playing || snapshot.Position != 34*time.Second {
			t.Fatalf("display sample = %+v, ok = %v; want paused at 34s", snapshot, ok)
		}
	}
	_, _, after := f.snapshot()
	if len(after) != len(before)+1 || after[len(before)] != "player_queues/get" {
		t.Fatalf("poll and display reads made unexpected calls: %v", after[len(before):])
	}
	select {
	case ev := <-tg.Events():
		t.Fatalf("a paused queue advanced: %+v", ev)
	default:
	}

	f.set("playing", 59.5, false)
	tg.pollPlayback(ctx)
	select {
	case ev := <-tg.Events():
		if ev.PartyID != a.PartyID || ev.PlayID != a.PlayID {
			t.Fatalf("end event = %+v, want the current attempt", ev)
		}
	default:
		t.Fatal("the poll did not predict the end")
	}
}

func TestPlaybackPollDiscardsSampleAfterAttemptChange(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
			return
		case <-release:
		}
		_ = json.NewEncoder(w).Encode(playerQueue{
			QueueID: "p1", State: "idle", Ended: true,
			CurrentItem: &queueItem{QueueItemID: "q1"},
		})
	}))
	t.Cleanup(srv.Close)
	tg := &Target{
		c:      &Client{base: srv.URL, queueID: "p1", hc: srv.Client()},
		events: make(chan party.Event, 1),
	}
	old := party.Attempt{PartyID: 1, PlayID: 1}
	tg.track(old, "q1", &playerQueue{CurrentItem: &queueItem{QueueItemID: "q1"}})

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tg.pollPlayback(ctx)
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("poll did not arrive")
	}

	current := party.Attempt{PartyID: 1, PlayID: 2}
	tg.track(current, "q2", &playerQueue{
		State: "idle", ElapsedTime: 20,
		CurrentItem: &queueItem{QueueItemID: "q2"},
	})
	close(release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("poll did not return")
	}
	if _, ok := tg.PlaybackSnapshot(old); ok {
		t.Fatal("old attempt still has a display sample")
	}
	if snap, ok := tg.PlaybackSnapshot(current); !ok || snap.Position != 20*time.Second {
		t.Fatalf("old poll changed the current sample: %+v, ok = %v", snap, ok)
	}
	select {
	case ev := <-tg.Events():
		t.Fatalf("the old poll advanced the queue: %+v", ev)
	default:
	}
}

// Pages read the cached sample right after a host action, and nothing tells
// them to look again: it must already say what the action did.
func TestPauseAndResumeShowAtOnce(t *testing.T) {
	t.Parallel()
	f := newFakeMA()
	tg := newTarget(t, open(t, f))
	a := party.Attempt{PartyID: 1, PlayID: 1, TrackID: "tidal--x://track/1", Duration: time.Minute}
	if err := tg.Play(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	if err := tg.Pause(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	if snap, ok := tg.PlaybackSnapshot(a); !ok || snap.Playing {
		t.Fatalf("after pause: %+v, %v", snap, ok)
	}
	if err := tg.Resume(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	if snap, ok := tg.PlaybackSnapshot(a); !ok || !snap.Playing {
		t.Fatalf("after resume: %+v, %v", snap, ok)
	}
}
