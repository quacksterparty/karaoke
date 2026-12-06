package music

import (
	"context"
	"errors"
	"log"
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
	itemID, err := t.waitNewItem(ctx, previous)
	if err != nil {
		return err
	}
	if err := t.waitPlaying(ctx, itemID); err != nil {
		return err
	}
	t.mu.Lock()
	t.cur = &attemptState{attempt: a, itemID: itemID}
	t.mu.Unlock()
	log.Printf("music: attempt %d/%d started %s (queue item %s)", a.PartyID, a.PlayID, a.TrackID, itemID)
	return nil
}

// waitNewItem waits for the queue item created by our play_media command.
func (t *Target) waitNewItem(ctx context.Context, previous string) (string, error) {
	deadline := time.Now().Add(startWait)
	for {
		q, err := t.c.queue(ctx)
		if err != nil {
			return "", err
		}
		if q.CurrentItem != nil && q.CurrentItem.QueueItemID != "" && q.CurrentItem.QueueItemID != previous {
			return q.CurrentItem.QueueItemID, nil
		}
		if time.Now().After(deadline) {
			return "", errors.New("Music Assistant did not take the track")
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func (t *Target) waitPlaying(ctx context.Context, itemID string) error {
	deadline := time.Now().Add(startWait)
	for {
		q, err := t.c.queue(ctx)
		if err != nil {
			return err
		}
		if q.onItem(itemID) && (q.State == "playing" || q.Ended) {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("Music Assistant did not start playback")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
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
	if itemID == "" || !q.onItem(itemID) || q.Ended || q.ElapsedTime >= a.Duration.Seconds()-endLead.Seconds() {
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
			log.Printf("music: sampling queue: %v", err)
			continue
		}
		// Never end an attempt on a queue item that is not ours: an external
		// source on the same player must not advance Quackster's queue.
		if !q.onItem(cur.itemID) {
			continue
		}
		predicted := q.State == "playing" &&
			q.ElapsedTime >= cur.attempt.Duration.Seconds()-endLead.Seconds()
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
		log.Printf("music: attempt %d/%d ended (ended=%v predicted=%v elapsed=%.1fs of %.0fs)",
			cur.attempt.PartyID, cur.attempt.PlayID, q.Ended, predicted, q.ElapsedTime, cur.attempt.Duration.Seconds())
		select {
		case <-t.stop:
			return
		case t.events <- party.Event{PartyID: cur.attempt.PartyID, PlayID: cur.attempt.PlayID}:
		}
	}
}
