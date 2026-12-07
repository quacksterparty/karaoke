package party

import (
	"context"
	"database/sql"
	"errors"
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
	res, err := tx.ExecContext(ctx, `
		UPDATE entry
		SET lyric_status = ?, lyric_json = ?, lyric_credit = ?, lyric_rev = lyric_rev + 1
		WHERE id = ? AND party_id = ? AND lyric_text = ''
		  AND (lyric_status = 'looking_up' OR lyric_status = 'lookup_failed')`,
		status, payload, credit, entryID, partyID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return false, nil
	}
	// The revision bump is what wakes the open streams; lyrics are re-fetched
	// by the client when it sees it.
	if err := s.bumpRevision(ctx, tx, partyID); err != nil {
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
	res, err := tx.ExecContext(ctx, `
		UPDATE entry
		SET lyric_text = ?, lyric_status = 'plain_only', lyric_json = '', lyric_credit = '',
		    lyric_rev = lyric_rev + 1
		WHERE id = ? AND party_id = ?`, text, entryID, partyID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	// A revision bump wakes the open streams; lyrics are re-fetched by the client.
	if err := s.bumpRevision(ctx, tx, partyID); err != nil {
		return err
	}
	// Only the playing song owns the cursor: a paste for a song still in the
	// queue must not rewind the room's line.
	if _, err := tx.ExecContext(ctx,
		`UPDATE party SET lyric_line = 0, cursor_rev = cursor_rev + 1 WHERE id = ? AND current_entry = ?`,
		partyID, entryID); err != nil {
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

	p, err := partyByID(ctx, tx, partyID)
	if err != nil {
		return 0, 0, err
	}
	if p.ActivePlay != playID {
		return 0, 0, ErrStale
	}
	var lyricLine, cursorRev, currentEntry int64
	if err := tx.QueryRowContext(ctx,
		`SELECT lyric_line, cursor_rev, COALESCE(current_entry, 0) FROM party WHERE id = ?`, partyID).
		Scan(&lyricLine, &cursorRev, &currentEntry); err != nil {
		return 0, 0, err
	}
	// Plain lyrics can come from a provider or a paste; both are manual.
	var status string
	if err := tx.QueryRowContext(ctx,
		`SELECT lyric_status FROM entry WHERE id = ? AND party_id = ?`, currentEntry, partyID).
		Scan(&status); err != nil {
		return 0, 0, err
	}
	if status != lyricPlainOnly {
		return 0, 0, ErrNotManualLyrics
	}
	next := int(lyricLine) + delta
	if next < 0 {
		next = 0
	}
	if next > count-1 {
		next = count - 1
	}
	if err := s.bumpRevision(ctx, tx, partyID); err != nil {
		return 0, 0, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE party SET lyric_line = ?, cursor_rev = cursor_rev + 1 WHERE id = ?`,
		next, partyID); err != nil {
		return 0, 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	s.publish(ctx)
	return next, cursorRev + 1, nil
}
