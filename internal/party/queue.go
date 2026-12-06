package party

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"quackster/internal/catalog"
)

const maxWaitingPerGuest = 3

// Request queues a server-resolved track for a guest. The partial unique index
// makes duplicate detection atomic together with the waiting cap.
func (s *Store) Request(ctx context.Context, partyID, guestID int64, t catalog.Track) (*Entry, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	if _, err := scanParty(tx.QueryRowContext(ctx,
		`SELECT id, invite, state, current_entry, active_play, revision FROM party WHERE id = ?`, partyID)); err != nil {
		return nil, err
	}
	var dup int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM entry WHERE party_id = ? AND provider = ? AND track_id = ? AND state IN ('waiting', 'current')`,
		partyID, t.Provider, t.ID).Scan(&dup); err != nil {
		return nil, err
	}
	if dup > 0 {
		return nil, ErrDuplicateSong
	}
	var waiting int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM entry WHERE party_id = ? AND guest_id = ? AND state = 'waiting'`,
		partyID, guestID).Scan(&waiting); err != nil {
		return nil, err
	}
	if waiting >= maxWaitingPerGuest {
		return nil, ErrTooManyWaiting
	}
	res, err := tx.ExecContext(ctx, `
		INSERT INTO entry (party_id, guest_id, provider, track_id, title, artist, album, duration_ms, cover_url, lyric_status)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'looking_up')`,
		partyID, guestID, t.Provider, t.ID, t.Title, t.Artist, t.Album, t.DurationMs, t.CoverURL)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, ErrDuplicateSong
		}
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if err := s.bumpRevision(ctx, tx, partyID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	e, err := s.entryByID(ctx, id)
	if err != nil {
		return nil, err
	}
	s.publish(ctx)
	return e, nil
}

func (s *Store) entryByID(ctx context.Context, id int64) (*Entry, error) {
	return scanEntry(s.db.QueryRowContext(ctx,
		`SELECT `+entryCols+` FROM entry e JOIN guest g ON g.id = e.guest_id WHERE e.id = ?`, id))
}

// Boost moves one of the caller's waiting entries ahead of ordinary requests,
// once per guest per party.
func (s *Store) Boost(ctx context.Context, partyID, guestID, entryID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var owner, party int64
	var state string
	err = tx.QueryRowContext(ctx, `SELECT guest_id, party_id, state FROM entry WHERE id = ?`, entryID).
		Scan(&owner, &party, &state)
	if errors.Is(err, sql.ErrNoRows) || party != partyID {
		return ErrNotWaiting
	}
	if err != nil {
		return err
	}
	if owner != guestID {
		return ErrNotYourEntry
	}
	if state != entryWaiting {
		return ErrNotWaiting
	}
	var spent bool
	if err := tx.QueryRowContext(ctx, `SELECT boost_spent FROM guest WHERE id = ? AND party_id = ?`, guestID, partyID).
		Scan(&spent); err != nil {
		return err
	}
	if spent {
		return ErrBoostSpent
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE entry SET boost_seq = (SELECT COALESCE(MAX(boost_seq), 0) + 1 FROM entry WHERE party_id = ?)
		WHERE id = ?`, partyID, entryID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE guest SET boost_spent = 1 WHERE id = ?`, guestID); err != nil {
		return err
	}
	if err := s.bumpRevision(ctx, tx, partyID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.publish(ctx)
	return nil
}

// Remove drops a waiting request. Hosts may remove anyone's; guests only their own.
func (s *Store) Remove(ctx context.Context, partyID, entryID, guestID int64, host bool) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE entry SET state = 'removed'
		WHERE id = ? AND party_id = ? AND state = 'waiting' AND (guest_id = ? OR ?)`,
		entryID, partyID, guestID, host)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotWaiting
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.bumpRevision(ctx, tx, partyID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.publish(ctx)
	return nil
}

// Queue lists the current entry first, then waiting entries in play order.
func (s *Store) Queue(ctx context.Context, partyID int64) ([]*Entry, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+entryCols+` FROM entry e JOIN guest g ON g.id = e.guest_id
		WHERE e.party_id = ? AND e.state IN ('waiting', 'current')
		ORDER BY (e.state = 'current') DESC, (e.boost_seq IS NULL), e.boost_seq, e.id`, partyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Entry
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) CurrentEntry(ctx context.Context, partyID int64) (*Entry, error) {
	e, err := scanEntry(s.db.QueryRowContext(ctx, `
		SELECT `+entryCols+` FROM entry e JOIN guest g ON g.id = e.guest_id
		WHERE e.party_id = ? AND e.state = 'current'`, partyID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return e, err
}

// Advance closes the current attempt and reserves the next entry with a fresh
// play ID. expectPlay makes concurrent terminal events (skip racing a natural
// end) advance at most once: the second caller sees ErrStale.
func (s *Store) Advance(ctx context.Context, partyID, expectPlay int64, outcome string, running bool) (*Party, *Entry, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()

	p, err := scanParty(tx.QueryRowContext(ctx,
		`SELECT id, invite, state, current_entry, active_play, revision FROM party WHERE id = ?`, partyID))
	if err != nil {
		return nil, nil, err
	}
	if p.ActivePlay != expectPlay {
		return nil, nil, ErrStale
	}
	if outcome != "" {
		if _, err := tx.ExecContext(ctx,
			`UPDATE entry SET state = ? WHERE party_id = ? AND state = 'current'`, outcome, partyID); err != nil {
			return nil, nil, err
		}
	}
	next, err := scanEntry(tx.QueryRowContext(ctx, `
		SELECT `+entryCols+` FROM entry e JOIN guest g ON g.id = e.guest_id
		WHERE e.party_id = ? AND e.state = 'waiting'
		ORDER BY (e.boost_seq IS NULL), e.boost_seq, e.id
		LIMIT 1`, partyID))
	if errors.Is(err, sql.ErrNoRows) {
		if err := s.bumpRevision(ctx, tx, partyID); err != nil {
			return nil, nil, err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE party SET state = 'idle', current_entry = NULL, active_play = active_play + 1,
			 lyric_line = 0, cursor_rev = cursor_rev + 1 WHERE id = ?`,
			partyID); err != nil {
			return nil, nil, err
		}
		p, err := scanParty(tx.QueryRowContext(ctx,
			`SELECT id, invite, state, current_entry, active_play, revision FROM party WHERE id = ?`, partyID))
		if err != nil {
			return nil, nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, nil, err
		}
		s.publish(ctx)
		return p, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	state := StatePaused
	if running {
		state = StateRunning
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE entry SET state = 'current' WHERE id = ?`, next.ID); err != nil {
		return nil, nil, err
	}
	if err := s.bumpRevision(ctx, tx, partyID); err != nil {
		return nil, nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE party SET state = ?, current_entry = ?, active_play = active_play + 1,
		 lyric_line = 0, cursor_rev = cursor_rev + 1 WHERE id = ?`,
		state, next.ID, partyID); err != nil {
		return nil, nil, err
	}
	next.State = entryCurrent
	p, err = scanParty(tx.QueryRowContext(ctx,
		`SELECT id, invite, state, current_entry, active_play, revision FROM party WHERE id = ?`, partyID))
	if err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	s.publish(ctx)
	return p, next, nil
}

// SetState records an observed playback state for the current attempt.
func (s *Store) SetState(ctx context.Context, partyID int64, state string) (*Party, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := s.bumpRevision(ctx, tx, partyID); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE party SET state = ? WHERE id = ?`, state, partyID); err != nil {
		return nil, err
	}
	p, err := scanParty(tx.QueryRowContext(ctx,
		`SELECT id, invite, state, current_entry, active_play, revision FROM party WHERE id = ?`, partyID))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.publish(ctx)
	return p, nil
}

// NewAttempt invalidates the current attempt so the request replays from the
// start under a fresh play ID.
func (s *Store) NewAttempt(ctx context.Context, partyID int64) (*Party, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := s.bumpRevision(ctx, tx, partyID); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE party SET active_play = active_play + 1, lyric_line = 0, cursor_rev = cursor_rev + 1
		 WHERE id = ?`, partyID); err != nil {
		return nil, err
	}
	p, err := scanParty(tx.QueryRowContext(ctx,
		`SELECT id, invite, state, current_entry, active_play, revision FROM party WHERE id = ?`, partyID))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.publish(ctx)
	return p, nil
}
