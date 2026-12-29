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
// The HTTP poll refreshes the display cache and detects the natural end.
// It keeps the one-second lead because MA's ended flag can arrive late.
type Target struct {
	c       *Client
	events  chan party.Event
	cancel  context.CancelFunc
	workers sync.WaitGroup

	mu  sync.Mutex
	cur *attemptState
}

type attemptState struct {
	attempt party.Attempt
	// MA can rewrite the URI, so queue item ID is the verified correlation.
	itemID string
	ended  bool

	playback playbackSample
}

// Predicted ends fire slightly before the reported position reaches the
// duration so the room does not sit silent while MA catches up.
const endLead = 1 * time.Second

// Play only reports success once MA actually reports playing, so a dead target
// never looks like a started song. The sendspin web player needs about eight
// seconds from play_media to state=playing, so the gate is generous.
const startWait = 15 * time.Second

func NewTarget(c *Client) *Target {
	ctx, cancel := context.WithCancel(context.Background())
	t := &Target{c: c, events: make(chan party.Event, 8), cancel: cancel}
	t.workers.Go(func() { t.poll(ctx) })
	return t
}

// Close stops the HTTP sampler for this output.
func (t *Target) Close() {
	t.cancel()
	t.workers.Wait()
}

func (t *Target) Events() <-chan party.Event { return t.events }

func (t *Target) Play(ctx context.Context, a party.Attempt) error {
	// The previous queue item must not be mistaken for the one this command
	// creates.
	previous := ""
	if q, err := t.c.queue(ctx); err == nil && q.CurrentItem != nil {
		previous = q.CurrentItem.QueueItemID
	}
	// Not cancellable: an abandoned request could still start the song after
	// the Stop that follows an interrupted start.
	if err := t.c.playOne(context.WithoutCancel(ctx), a.TrackID); err != nil {
		return err
	}
	// The queue item our play_media created is the only proof MA took the
	// track: the previous item must not be mistaken for it.
	taken, err := t.waitFor(ctx, "take the track", func(q *playerQueue) bool {
		cur := q.CurrentItem
		return cur != nil && cur.QueueItemID != "" && cur.QueueItemID != previous
	})
	if err != nil {
		return err
	}
	itemID := taken.CurrentItem.QueueItemID
	started, err := t.waitFor(ctx, "start playback", func(q *playerQueue) bool {
		return q.onItem(itemID) && (q.State == "playing" || q.Ended)
	})
	if err != nil {
		return err
	}
	t.track(a, itemID, started)
	slog.Info("music: attempt started", "party_id", a.PartyID, "play_id", a.PlayID,
		"track", a.TrackID, "queue_item", itemID)
	return nil
}

// waitFor polls the queue until cond accepts it, or the start gate expires.
// The gate is generous because the sendspin web player needs ~8 s to reach
// state=playing.
func (t *Target) waitFor(
	ctx context.Context,
	what string,
	cond func(*playerQueue) bool,
) (*playerQueue, error) {
	deadline := time.Now().Add(startWait)
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		q, err := t.c.queue(ctx)
		if err != nil {
			return nil, err
		}
		if cond(q) {
			return q, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("music assistant did not %s", what)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
		}
	}
}

func (t *Target) Pause(ctx context.Context, a party.Attempt) error {
	if !t.ours(a) {
		return nil
	}
	if err := t.c.call(ctx, "player_queues/pause", map[string]any{"queue_id": t.c.queueID}, nil); err != nil {
		return err
	}
	t.show(a, false)
	return nil
}

// show puts a finished pause or resume in the display sample. Pages read it
// right after the action and are not told to look again when MA reports it.
func (t *Target) show(a party.Attempt, playing bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.matches(a) {
		return
	}
	now := time.Now()
	snap, ok := t.cur.playback.snapshot(now)
	if !ok {
		return
	}
	t.cur.playback.position = snap.Position.Seconds()
	t.cur.playback.playing = playing
	t.cur.playback.anchoredAt = now
	t.cur.playback.seenAt = now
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
	if err := t.c.call(ctx, "player_queues/resume", map[string]any{"queue_id": t.c.queueID}, nil); err != nil {
		return err
	}
	t.show(a, true)
	return nil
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
	return queueSnapshot(q), true
}

func queueSnapshot(q *playerQueue) party.Snapshot {
	return party.Snapshot{
		Playing:  q.State == "playing",
		Position: time.Duration(q.ElapsedTime * float64(time.Second)),
	}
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
	q, err := t.c.queue(ctx)
	if err != nil || !q.onItem(itemID) {
		return party.Snapshot{}, false
	}
	t.track(a, itemID, q)
	return queueSnapshot(q), true
}

func (t *Target) track(a party.Attempt, itemID string, q *playerQueue) {
	cur := &attemptState{attempt: a, itemID: itemID}
	cur.observePlayback(q, time.Now())
	t.mu.Lock()
	t.cur = cur
	t.mu.Unlock()
}

func (t *Target) itemFor(a party.Attempt) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.matches(a) {
		return t.cur.itemID
	}
	return ""
}

func (t *Target) ours(a party.Attempt) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.matches(a)
}

// matches is called with mu held.
func (t *Target) matches(a party.Attempt) bool {
	return t.cur != nil && t.cur.attempt.PlayID == a.PlayID && t.cur.attempt.PartyID == a.PartyID
}

func (t *Target) poll(ctx context.Context) {
	tick := time.NewTicker(pollInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			t.pollPlayback(ctx)
		}
	}
}

func (t *Target) pollPlayback(ctx context.Context) {
	t.mu.Lock()
	cur := t.cur
	if cur == nil || cur.ended {
		t.mu.Unlock()
		return
	}
	t.mu.Unlock()

	read, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	q, err := t.c.queue(read)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("music: sampling queue failed", "party_id", cur.attempt.PartyID, "err", err)
		}
		return
	}

	t.mu.Lock()
	if t.cur != cur || cur.ended {
		t.mu.Unlock()
		return
	}
	cur.observePlayback(q, time.Now())

	predicted := q.State == "playing" && q.nearEnd(cur.attempt.Duration)
	if !q.onItem(cur.itemID) || (!q.Ended && !predicted) {
		t.mu.Unlock()
		return
	}
	cur.ended = true
	t.mu.Unlock()

	slog.Info("music: attempt ended",
		"party_id", cur.attempt.PartyID,
		"play_id", cur.attempt.PlayID,
		"ended", q.Ended,
		"predicted", predicted,
		"elapsed_s", q.ElapsedTime,
		"duration_s", cur.attempt.Duration.Seconds(),
	)
	select {
	case <-ctx.Done():
	case t.events <- party.Event{PartyID: cur.attempt.PartyID, PlayID: cur.attempt.PlayID}:
	}
}
