package party

import (
	"context"
	"database/sql"
	"errors"

	"quackster/internal/party/partydb"
)

// lyricPlainOnly mirrors lyrics.PlainOnly. The store keeps its own copy so the
// persistence layer never imports the provider layer.
const lyricPlainOnly = "plain_only"

var ErrNotManualLyrics = errors.New("party: lyrics are not manual for this song")

// AttachLyrics stores a finished lookup, unless the entry is gone, the party
// ended, or the requester pasted lyrics first. Returns whether it was stored.
func (s *Store) AttachLyrics(ctx context.Context, partyID, entryID int64, status, payload, credit string) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	q := s.q.WithTx(tx)

	n, err := q.AttachLyrics(ctx, partydb.AttachLyricsParams{
		LyricStatus: status,
		LyricJSON:   payload,
		LyricCredit: credit,
		ID:          entryID,
		PartyID:     partyID,
	})
	if err != nil {
		return false, err
	}
	if n == 0 {
		return false, nil
	}
	// The revision bump is what wakes the open streams; lyrics are re-fetched
	// by the client when it sees it.
	if err := s.bumpRevision(ctx, q, partyID); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	s.publish(ctx)
	return true, nil
}

// PasteLyrics stores the requester's own text for any entry of this party: the
// playing song, or one still in the queue. A later lookup worker cannot
// overwrite it because AttachLyrics refuses non-empty lyric_text.
func (s *Store) PasteLyrics(ctx context.Context, partyID, entryID int64, text string, lines int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	q := s.q.WithTx(tx)

	n, err := q.PasteLyrics(ctx, partydb.PasteLyricsParams{LyricText: text, ID: entryID, PartyID: partyID})
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	// A revision bump wakes the open streams; lyrics are re-fetched by the client.
	if err := s.bumpRevision(ctx, q, partyID); err != nil {
		return err
	}
	// Only the playing song owns the cursor: a paste for a song still in the
	// queue must not rewind the room's line.
	reset := partydb.ResetLyricLineParams{
		ID:           partyID,
		CurrentEntry: sql.NullInt64{Int64: entryID, Valid: true},
	}
	if err := q.ResetLyricLine(ctx, reset); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.publish(ctx)
	return nil
}

// MoveLyricLine advances the manual line cursor for the given attempt. Only the
// requester or the host get here; the attempt id makes stale taps harmless.
func (s *Store) MoveLyricLine(ctx context.Context, partyID, playID int64, delta, count int) (int, int64, error) {
	if count <= 0 {
		return 0, 0, ErrNotManualLyrics
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	q := s.q.WithTx(tx)

	p, err := partyByID(ctx, q, partyID)
	if err != nil {
		return 0, 0, err
	}
	if p.ActivePlay != playID {
		return 0, 0, ErrStale
	}
	cursor, err := q.PartyCursor(ctx, partyID)
	if err != nil {
		return 0, 0, err
	}
	// Plain lyrics can come from a provider or a paste; both are manual.
	status, err := q.EntryLyricStatus(ctx, partydb.EntryLyricStatusParams{
		ID: cursor.CurrentEntry.Int64, PartyID: partyID,
	})
	if err != nil {
		return 0, 0, err
	}
	if status != lyricPlainOnly {
		return 0, 0, ErrNotManualLyrics
	}
	next := int(cursor.LyricLine) + delta
	if next < 0 {
		next = 0
	}
	if next > count-1 {
		next = count - 1
	}
	if err := s.bumpRevision(ctx, q, partyID); err != nil {
		return 0, 0, err
	}
	if err := q.SetLyricLine(ctx, partydb.SetLyricLineParams{LyricLine: int64(next), ID: partyID}); err != nil {
		return 0, 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	s.publish(ctx)
	return next, cursor.CursorRev + 1, nil
}
