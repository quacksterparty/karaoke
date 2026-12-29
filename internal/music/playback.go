package music

import (
	"math"
	"time"

	"quackster/internal/party"
)

const maxPlaybackSampleAge = 3 * pollInterval

type playbackSample struct {
	position   float64
	speed      float64
	playing    bool
	reportedAt float64
	anchoredAt time.Time
	seenAt     time.Time
}

// observePlayback interpolates from Go's monotonic clock, not the MA wall clock.
func (a *attemptState) observePlayback(q *playerQueue, now time.Time) {
	previous := a.playback
	if !q.onItem(a.itemID) || explicitlyFalse(q.Active) || explicitlyFalse(q.Available) {
		a.playback = playbackSample{}
		return
	}

	next := playbackSample{
		position:   q.ElapsedTime,
		speed:      q.PlaybackSpeed,
		playing:    q.State == "playing" && !q.Ended,
		reportedAt: q.ElapsedTimeAt,
		anchoredAt: now,
		seenAt:     now,
	}
	if next.speed <= 0 {
		next.speed = 1
	}
	if next.reportedAt > 0 && next.reportedAt == previous.reportedAt &&
		next.position == previous.position && next.playing == previous.playing &&
		next.speed == previous.speed {
		next.anchoredAt = previous.anchoredAt
	}
	a.playback = next
}

func explicitlyFalse(value *bool) bool {
	return value != nil && !*value
}

func (s playbackSample) snapshot(now time.Time) (party.Snapshot, bool) {
	if s.seenAt.IsZero() || now.Sub(s.seenAt) > maxPlaybackSampleAge {
		return party.Snapshot{}, false
	}
	position := s.position
	if s.playing {
		elapsed := now.Sub(s.anchoredAt)
		if elapsed > maxPlaybackSampleAge {
			return party.Snapshot{}, false
		}
		position += elapsed.Seconds() * s.speed
	}
	const maxSeconds = float64(math.MaxInt64) / float64(time.Second)
	if position < 0 || position >= maxSeconds || math.IsNaN(position) {
		return party.Snapshot{}, false
	}
	return party.Snapshot{
		Playing:  s.playing,
		Position: time.Duration(position * float64(time.Second)),
	}, true
}

// PlaybackSnapshot returns a display sample without doing provider I/O.
func (t *Target) PlaybackSnapshot(a party.Attempt) (party.Snapshot, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.matches(a) {
		return party.Snapshot{}, false
	}
	return t.cur.playback.snapshot(time.Now())
}
