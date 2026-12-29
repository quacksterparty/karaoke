package party

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"quackster/internal/catalog"
	"quackster/internal/party/partydb"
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
	q := s.q.WithTx(tx)

	if _, err := partyByID(ctx, q, partyID); err != nil {
		return nil, err
	}
	dup, err := q.CountActiveTrack(ctx, partydb.CountActiveTrackParams{
		PartyID: partyID, Provider: t.Provider, TrackID: t.ID,
	})
	if err != nil {
		return nil, err
	}
	if dup > 0 {
		return nil, ErrDuplicateSong
	}
	waiting, err := q.CountWaitingForGuest(ctx, partydb.CountWaitingForGuestParams{PartyID: partyID, GuestID: guestID})
	if err != nil {
		return nil, err
	}
	if waiting >= maxWaitingPerGuest {
		return nil, ErrTooManyWaiting
	}
	id, err := q.CreateEntry(ctx, partydb.CreateEntryParams{
		PartyID:    partyID,
		GuestID:    guestID,
		Provider:   t.Provider,
		TrackID:    t.ID,
		Title:      t.Title,
		Artist:     t.Artist,
		Album:      t.Album,
		DurationMs: t.DurationMs,
		CoverURL:   t.CoverURL,
	})
	if err != nil {
		// Name the columns so only the active-track index maps to ErrDuplicateSong.
		if strings.Contains(err.Error(), "entry.track_id") {
			return nil, ErrDuplicateSong
		}
		return nil, err
	}
	if err := s.bumpRevision(ctx, q, partyID); err != nil {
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
	row, err := s.q.EntryByID(ctx, id)
	if err != nil {
		return nil, err
	}
	e := Entry(row)
	return &e, nil
}

// Boost moves one of the caller's waiting entries ahead of ordinary requests,
// once per guest per party.
func (s *Store) Boost(ctx context.Context, partyID, guestID, entryID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	q := s.q.WithTx(tx)

	owner, err := q.EntryOwner(ctx, entryID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotWaiting
	}
	if err != nil {
		return err
	}
	if owner.PartyID != partyID || owner.State != EntryWaiting {
		return ErrNotWaiting
	}
	if owner.GuestID != guestID {
		return ErrNotYourEntry
	}
	spent, err := q.GuestBoostSpent(ctx, partydb.GuestBoostSpentParams{ID: guestID, PartyID: partyID})
	if err != nil {
		return err
	}
	if spent {
		return ErrBoostSpent
	}
	if err := q.BoostEntry(ctx, partydb.BoostEntryParams{PartyID: partyID, ID: entryID}); err != nil {
		return err
	}
	if err := q.MarkBoostSpent(ctx, guestID); err != nil {
		return err
	}
	if err := s.bumpRevision(ctx, q, partyID); err != nil {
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
	n, err := s.q.RemoveEntry(ctx, partydb.RemoveEntryParams{
		ID: entryID, PartyID: partyID, GuestID: guestID, Host: host,
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotWaiting
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.bumpRevision(ctx, s.q.WithTx(tx), partyID); err != nil {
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
	return readQueue(ctx, s.q, partyID)
}

func readQueue(ctx context.Context, q *partydb.Queries, partyID int64) ([]*Entry, error) {
	rows, err := q.Queue(ctx, partyID)
	if err != nil {
		return nil, err
	}
	var out []*Entry
	for _, row := range rows {
		e := Entry(row)
		out = append(out, &e)
	}
	return out, nil
}

// Entry reads one entry of this party; a row from another party is not found.
func (s *Store) Entry(ctx context.Context, partyID, entryID int64) (*Entry, error) {
	row, err := s.q.EntryOfParty(ctx, partydb.EntryOfPartyParams{ID: entryID, PartyID: partyID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	e := Entry(row)
	return &e, nil
}

func (s *Store) CurrentEntry(ctx context.Context, partyID int64) (*Entry, error) {
	row, err := s.q.CurrentEntry(ctx, partyID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	e := Entry(row)
	return &e, nil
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
	q := s.q.WithTx(tx)

	p, err := partyByID(ctx, q, partyID)
	if err != nil {
		return nil, nil, err
	}
	if p.ActivePlay != expectPlay {
		return nil, nil, ErrStale
	}
	if outcome != "" {
		params := partydb.FinishCurrentEntryParams{State: outcome, PartyID: partyID}
		if err := q.FinishCurrentEntry(ctx, params); err != nil {
			return nil, nil, err
		}
	}
	row, err := q.NextWaiting(ctx, partyID)
	if errors.Is(err, sql.ErrNoRows) {
		if err := s.bumpRevision(ctx, q, partyID); err != nil {
			return nil, nil, err
		}
		if err := q.ClearCurrentEntry(ctx, partyID); err != nil {
			return nil, nil, err
		}
		p, err := partyByID(ctx, q, partyID)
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
	next := Entry(row)
	state := StatePaused
	if running {
		state = StateRunning
	}
	if err := q.MarkEntryCurrent(ctx, next.ID); err != nil {
		return nil, nil, err
	}
	if err := s.bumpRevision(ctx, q, partyID); err != nil {
		return nil, nil, err
	}
	start := partydb.StartNextEntryParams{
		State:        state,
		CurrentEntry: sql.NullInt64{Int64: next.ID, Valid: true},
		ID:           partyID,
	}
	if err := q.StartNextEntry(ctx, start); err != nil {
		return nil, nil, err
	}
	next.State = EntryCurrent
	p, err = partyByID(ctx, q, partyID)
	if err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	s.publish(ctx)
	return p, &next, nil
}

// SetState records an observed playback state for the current attempt.
func (s *Store) SetState(ctx context.Context, partyID int64, state string) (*Party, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	q := s.q.WithTx(tx)

	if err := s.bumpRevision(ctx, q, partyID); err != nil {
		return nil, err
	}
	if err := q.SetPartyState(ctx, partydb.SetPartyStateParams{State: state, ID: partyID}); err != nil {
		return nil, err
	}
	p, err := partyByID(ctx, q, partyID)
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
	q := s.q.WithTx(tx)

	if err := s.bumpRevision(ctx, q, partyID); err != nil {
		return nil, err
	}
	if err := q.BumpActivePlay(ctx, partyID); err != nil {
		return nil, err
	}
	p, err := partyByID(ctx, q, partyID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.publish(ctx)
	return p, nil
}
