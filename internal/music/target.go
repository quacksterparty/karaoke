package music

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"quackster/internal/party"
)

// Target is Quackster's fixed Music Assistant queue, exposed as a party.Target.
//
// MA reports a natural end only as `ended=true`, which lands several seconds
// after the audio stops, and reports a paused queue as state=idle. So this
// adapter predicts the end from its own sample of the position and treats
// `ended` as confirmation, never as the trigger.
type Target struct {
	c      *Client
	events chan party.Event
	stop   chan struct{}

	mu  sync.Mutex
	cur *attemptState
}

type attemptState struct {
	attempt party.Attempt
	// itemID is the MA queue item our play_media created. MA may rewrite the
	// item's URI (provider mapping, library item), so the queue item id is the
	// verified correlation, not the URI we asked for.
	itemID string
	ended  bool
}

// Predicted ends fire slightly before the reported position reaches the
// duration so the room does not sit silent while MA catches up.
const endLead = 1 * time.Second

// Play only reports success once MA actually reports playing, so a dead target
// never looks like a started song. The sendspin web player needs about eight
// seconds from play_media to state=playing, so the gate is generous.
const startWait = 15 * time.Second

func NewTarget(c *Client) *Target {
	t := &Target{c: c, events: make(chan party.Event, 8), stop: make(chan struct{})}
	go t.poll()
	return t
}

// Close stops sampling this target. Used when the host picks another output
// between parties.
func (t *Target) Close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	select {
	case <-t.stop:
	default:
		close(t.stop)
	}
}

func (t *Target) Events() <-chan party.Event { return t.events }

func (t *Target) Play(ctx context.Context, a party.Attempt) error {
	// The previous queue item must not be mistaken for the one this command
	// creates.
	previous := ""
	if q, err := t.c.queue(ctx); err == nil && q.CurrentItem != nil {
		previous = q.CurrentItem.QueueItemID
	}
	if err := t.c.playOne(ctx, a.TrackID); err != nil {
		return err
	}
	// The queue item our play_media created is the only proof MA took the
	// track: the previous item must not be mistaken for it.
	itemID, err := t.waitFor(ctx, "take the track", func(q *playerQueue) (string, bool) {
		if cur := q.CurrentItem; cur != nil && cur.QueueItemID != "" && cur.QueueItemID != previous {
			return cur.QueueItemID, true
		}
		return "", false
	})
	if err != nil {
		return err
	}
	if _, err := t.waitFor(ctx, "start playback", func(q *playerQueue) (string, bool) {
		return itemID, q.onItem(itemID) && (q.State == "playing" || q.Ended)
	}); err != nil {
		return err
	}
	t.mu.Lock()
	t.cur = &attemptState{attempt: a, itemID: itemID}
	t.mu.Unlock()
	slog.Info("music: attempt started", "party_id", a.PartyID, "play_id", a.PlayID,
		"track", a.TrackID, "queue_item", itemID)
	return nil
}

// waitFor polls the queue until cond accepts it, or the start gate expires.
// The gate is generous because the sendspin web player needs ~8 s to reach
// state=playing.
func (t *Target) waitFor(ctx context.Context, what string, cond func(*playerQueue) (string, bool)) (string, error) {
	deadline := time.Now().Add(startWait)
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		q, err := t.c.queue(ctx)
		if err != nil {
			return "", err
		}
		if v, ok := cond(q); ok {
			return v, nil
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("music assistant did not %s", what)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-tick.C:
		}
	}
}

func (t *Target) Pause(ctx context.Context, a party.Attempt) error {
	if !t.ours(a) {
		return nil
	}
	return t.c.call(ctx, "player_queues/pause", map[string]any{"queue_id": t.c.queueID}, nil)
}

// Resume continues the parked position when MA still holds this attempt, and
// otherwise restarts it, which is what a restart or a replaced queue needs.
func (t *Target) Resume(ctx context.Context, a party.Attempt) error {
	if !t.ours(a) {
		return t.Play(ctx, a)
	}
	t.mu.Lock()
	itemID := ""
	if t.cur != nil && t.cur.attempt.PlayID == a.PlayID {
		itemID = t.cur.itemID
	}
	t.mu.Unlock()
	q, err := t.c.queue(ctx)
	if err != nil {
		return err
	}
	if itemID == "" || !q.onItem(itemID) || q.Ended || q.nearEnd(a.Duration) {
		return t.Play(ctx, a)
	}
	return t.c.call(ctx, "player_queues/resume", map[string]any{"queue_id": t.c.queueID}, nil)
}

func (t *Target) Stop(ctx context.Context) error {
	t.mu.Lock()
	t.cur = nil
	t.mu.Unlock()
	return t.c.call(ctx, "player_queues/stop", map[string]any{"queue_id": t.c.queueID}, nil)
}

func (t *Target) Snapshot(ctx context.Context, a party.Attempt) (party.Snapshot, bool) {
	itemID := t.itemFor(a)
	if itemID == "" {
		return party.Snapshot{}, false
	}
	q, err := t.c.queue(ctx)
	if err != nil || !q.onItem(itemID) {
		return party.Snapshot{}, false
	}
	return party.Snapshot{
		Playing:  q.State == "playing",
		Position: time.Duration(q.ElapsedTime * float64(time.Second)),
	}, true
}

// ItemID is the MA queue item captured for the attempt, or "" if this target
// is not on it. The engine persists it for the next run.
func (t *Target) ItemID(a party.Attempt) string { return t.itemFor(a) }

// Adopt re-attaches to an attempt a restart interrupted and reports what MA
// says about it. The player kept playing, so this starts and stops nothing; a
// record that MA no longer has is dropped, leaving the party paused for an
// explicit Resume instead of following the wrong track.
func (t *Target) Adopt(ctx context.Context, a party.Attempt, itemID string) (party.Snapshot, bool) {
	if itemID == "" {
		return party.Snapshot{}, false
	}
	t.mu.Lock()
	t.cur = &attemptState{attempt: a, itemID: itemID}
	t.mu.Unlock()
	snap, ok := t.Snapshot(ctx, a)
	if !ok {
		t.mu.Lock()
		if t.cur != nil && t.cur.attempt.PlayID == a.PlayID {
			t.cur = nil
		}
		t.mu.Unlock()
	}
	return snap, ok
}

// itemFor returns the MA queue item id this target captured for an attempt.
func (t *Target) itemFor(a party.Attempt) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cur != nil && t.cur.attempt.PlayID == a.PlayID && t.cur.attempt.PartyID == a.PartyID {
		return t.cur.itemID
	}
	return ""
}

func (t *Target) ours(a party.Attempt) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cur != nil && t.cur.attempt.PlayID == a.PlayID && t.cur.attempt.PartyID == a.PartyID
}

func (t *Target) poll() {
	tick := time.NewTicker(pollInterval)
	defer tick.Stop()
	for {
		select {
		case <-t.stop:
			return
		case <-tick.C:
		}
		t.mu.Lock()
		cur := t.cur
		t.mu.Unlock()
		if cur == nil || cur.ended {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		q, err := t.c.queue(ctx)
		cancel()
		if err != nil {
			slog.Warn("music: sampling queue failed", "party_id", cur.attempt.PartyID, "err", err)
			continue
		}
		// Never end an attempt on a queue item that is not ours: an external
		// source on the same player must not advance Quackster's queue.
		if !q.onItem(cur.itemID) {
			continue
		}
		predicted := q.State == "playing" && q.nearEnd(cur.attempt.Duration)
		if !q.Ended && !predicted {
			continue
		}
		t.mu.Lock()
		if t.cur != cur || cur.ended {
			t.mu.Unlock()
			continue
		}
		cur.ended = true
		t.mu.Unlock()
		slog.Info("music: attempt ended", "party_id", cur.attempt.PartyID, "play_id", cur.attempt.PlayID,
			"ended", q.Ended, "predicted", predicted,
			"elapsed_s", q.ElapsedTime, "duration_s", cur.attempt.Duration.Seconds())
		select {
		case <-t.stop:
			return
		case t.events <- party.Event{PartyID: cur.attempt.PartyID, PlayID: cur.attempt.PlayID}:
		}
	}
}
