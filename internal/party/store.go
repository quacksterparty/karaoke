// Package party owns the one active party: its guests, request queue, playback
// attempt and the SQLite persistence behind them. Every write goes through one
// connection, so each check-then-act transition is atomic without retry loops.
package party

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaSQL string

var (
	ErrNoParty        = errors.New("party: no party")
	ErrGuestNotFound  = errors.New("party: guest not found")
	ErrNameTaken      = errors.New("party: name taken")
	ErrBadName        = errors.New("party: invalid name")
	ErrTooManyWaiting = errors.New("party: too many waiting requests")
	ErrDuplicateSong  = errors.New("party: song already queued")
	ErrNotYourEntry   = errors.New("party: not your request")
	ErrBoostSpent     = errors.New("party: boost already used")
	ErrNotWaiting     = errors.New("party: request is not waiting")
	ErrNotRunning     = errors.New("party: not running")
	ErrStale          = errors.New("party: stale playback attempt")
)

type Store struct {
	db  *sql.DB
	hub *Hub
}

type Party struct {
	ID           int64
	Invite       string
	State        string
	CurrentEntry sql.NullInt64
	ActivePlay   int64
	Revision     int64
	// LyricLine and CursorRev are the manual lyric cursor, read with the party
	// so the stage poll does not need a second query for them.
	LyricLine int64
	CursorRev int64
}

type Guest struct {
	ID         int64
	PartyID    int64
	Name       string
	BoostSpent bool
}

type Entry struct {
	ID          int64
	PartyID     int64
	GuestID     int64
	GuestName   string
	Provider    string
	TrackID     string
	Title       string
	Artist      string
	Album       string
	DurationMs  int64
	CoverURL    string
	LyricText   string
	LyricStatus string
	LyricJSON   string
	LyricCredit string
	LyricRev    int64
	State       string
	BoostSeq    sql.NullInt64
}

func Open(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// One room, one writer: serializing on a single connection keeps every
	// check-then-act transition atomic without retry loops.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schemaSQL); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	if err := migrateColumns(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	s := &Store{db: db, hub: NewHub()}
	// A crash must not look like a playing attempt on recovery: keep the
	// current request, invalidate its attempt, wait for an explicit Resume.
	tx, err := db.Begin()
	if err != nil {
		db.Close()
		return nil, err
	}
	if _, err := tx.Exec(`UPDATE revision SET value = value + 1`); err != nil {
		tx.Rollback()
		db.Close()
		return nil, fmt.Errorf("recover: %w", err)
	}
	if _, err := tx.Exec(`UPDATE party SET state = 'paused', active_play = active_play + 1,
		revision = (SELECT value FROM revision) WHERE state = 'running'`); err != nil {
		tx.Rollback()
		db.Close()
		return nil, fmt.Errorf("recover: %w", err)
	}
	if err := tx.Commit(); err != nil {
		db.Close()
		return nil, fmt.Errorf("recover: %w", err)
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

// migrateColumns adds columns to databases created before lyrics existed.
// SQLite has no ADD COLUMN IF NOT EXISTS, so a duplicate column is success.
func migrateColumns(db *sql.DB) error {
	for _, stmt := range []string{
		`ALTER TABLE entry ADD COLUMN lyric_status TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE entry ADD COLUMN lyric_json TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE entry ADD COLUMN lyric_credit TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE entry ADD COLUMN lyric_rev INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE party ADD COLUMN lyric_line INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE party ADD COLUMN cursor_rev INTEGER NOT NULL DEFAULT 0`,
	} {
		if _, err := db.Exec(stmt); err != nil && !strings.Contains(err.Error(), "duplicate column name") {
			return err
		}
	}
	return nil
}

func newToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func hashToken(tok string) []byte {
	sum := sha256.Sum256([]byte(tok))
	return sum[:]
}

// SecretMatch compares a submitted secret with the configured one in constant time.
func SecretMatch(got, want string) bool {
	a, b := sha256.Sum256([]byte(got)), sha256.Sum256([]byte(want))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

const (
	StateIdle    = "idle"
	StateRunning = "running"
	StatePaused  = "paused"

	EntryWaiting  = "waiting"
	EntryCurrent  = "current"
	EntryFinished = "finished"
	EntrySkipped  = "skipped"
	EntryRemoved  = "removed"
)

// EnsureParty returns the single active party, creating it when none exists.
func (s *Store) EnsureParty(ctx context.Context) (*Party, error) {
	p, err := s.Party(ctx)
	if err == nil {
		return p, nil
	}
	if !errors.Is(err, ErrNoParty) {
		return nil, err
	}
	invite, err := newToken()
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE revision SET value = value + 1`); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO party (invite, revision) VALUES (?, (SELECT value FROM revision))`, invite[:32]); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	p, err = s.Party(ctx)
	if err != nil {
		return nil, err
	}
	s.publish(ctx)
	return p, nil
}

const partyCols = `id, invite, state, current_entry, active_play, revision, lyric_line, cursor_rev`

// queryRower is satisfied by both *sql.DB and *sql.Tx, so callers read a party
// the same way inside and outside a transaction.
type queryRower interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func partyByID(ctx context.Context, q queryRower, id int64) (*Party, error) {
	return scanParty(q.QueryRowContext(ctx, `SELECT `+partyCols+` FROM party WHERE id = ?`, id))
}

func (s *Store) Party(ctx context.Context) (*Party, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+partyCols+` FROM party ORDER BY id DESC LIMIT 1`)
	return scanParty(row)
}

func (s *Store) PartyByInvite(ctx context.Context, invite string) (*Party, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+partyCols+` FROM party WHERE invite = ?`, invite)
	return scanParty(row)
}

type rowScanner interface{ Scan(...any) error }

func scanParty(row rowScanner) (*Party, error) {
	var p Party
	err := row.Scan(&p.ID, &p.Invite, &p.State, &p.CurrentEntry, &p.ActivePlay, &p.Revision, &p.LyricLine, &p.CursorRev)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoParty
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Store) bumpRevision(ctx context.Context, tx *sql.Tx, partyID int64) error {
	if _, err := tx.ExecContext(ctx, `UPDATE revision SET value = value + 1`); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx,
		`UPDATE party SET revision = (SELECT value FROM revision) WHERE id = ?`, partyID)
	return err
}

// Revision is the current counter. It is served even without a party, so an
// ended party is a newer revision than the party's own last one.
func (s *Store) Revision(ctx context.Context) int64 {
	var v int64
	if err := s.db.QueryRowContext(ctx, `SELECT value FROM revision WHERE id = 1`).Scan(&v); err != nil {
		return 0
	}
	return v
}

// Hub is the one fan-out point for open streams.
func (s *Store) Hub() *Hub { return s.hub }

// Change is the state an open stream should sync to. A missing party still has
// a revision, so an ended party drops the view the client was showing.
func (s *Store) Change(ctx context.Context) Change {
	p, err := s.Party(ctx)
	if err != nil {
		return Change{Revision: s.Revision(ctx)}
	}
	return Change{Revision: p.Revision, PlayID: p.ActivePlay}
}

// publish wakes every open stream after a committed mutation.
func (s *Store) publish(ctx context.Context) {
	s.hub.Publish(s.Change(ctx))
}

// EndParty stops playback, drops the invite and all guest data for this party.
func (s *Store) EndParty(ctx context.Context, partyID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM session WHERE party_id = ?`, partyID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM party WHERE id = ?`, partyID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE revision SET value = value + 1`); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.publish(ctx)
	return nil
}

// NewSession stores only a hash of the issued cookie token.
func (s *Store) NewSession(ctx context.Context, kind string, partyID, guestID int64) (string, error) {
	tok, err := newToken()
	if err != nil {
		return "", err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO session (token_hash, kind, party_id, guest_id) VALUES (?, ?, ?, ?)`,
		hashToken(tok), kind, partyID, guestID)
	if err != nil {
		return "", err
	}
	return tok, nil
}

type Session struct {
	Kind       string
	PartyID    int64
	GuestID    int64
	GuestName  string
	BoostSpent bool
}

func (s *Store) LookupSession(ctx context.Context, tok string) (*Session, bool) {
	if tok == "" {
		return nil, false
	}
	var (
		sess    Session
		guestID sql.NullInt64
		name    sql.NullString
		boost   sql.NullBool
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT s.kind, COALESCE(s.party_id, 0), s.guest_id, g.name, g.boost_spent
		FROM session s LEFT JOIN guest g ON g.id = s.guest_id
		WHERE s.token_hash = ?`, hashToken(tok)).Scan(&sess.Kind, &sess.PartyID, &guestID, &name, &boost)
	if err != nil {
		return nil, false
	}
	sess.GuestID = guestID.Int64
	sess.GuestName = name.String
	sess.BoostSpent = boost.Bool
	return &sess, true
}

func (s *Store) GuestByID(ctx context.Context, id int64) (*Guest, error) {
	var g Guest
	err := s.db.QueryRowContext(ctx, `SELECT id, party_id, name, boost_spent FROM guest WHERE id = ?`, id).
		Scan(&g.ID, &g.PartyID, &g.Name, &g.BoostSpent)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrGuestNotFound
	}
	return &g, err
}

// Join creates the guest for this party. An existing browser is recognised by
// its cookie before this is called, and a name already in the party is refused.
func (s *Store) Join(ctx context.Context, partyID int64, name string) (*Guest, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 32 {
		return nil, ErrBadName
	}
	key := strings.ToLower(name)
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO guest (party_id, name, name_key) VALUES (?, ?, ?)`, partyID, name, key)
	if err != nil {
		// Matching the column names, not just "UNIQUE", keeps a different
		// constraint from being reported as a taken name.
		if strings.Contains(err.Error(), "guest.name_key") {
			return nil, ErrNameTaken
		}
		return nil, err
	}
	row := s.db.QueryRowContext(ctx,
		`SELECT id, party_id, name, boost_spent FROM guest WHERE party_id = ? AND name_key = ?`,
		partyID, key)
	var g Guest
	if err := row.Scan(&g.ID, &g.PartyID, &g.Name, &g.BoostSpent); err != nil {
		return nil, err
	}
	return &g, nil
}

func scanEntry(row rowScanner) (*Entry, error) {
	var e Entry
	err := row.Scan(&e.ID, &e.PartyID, &e.GuestID, &e.GuestName, &e.Provider, &e.TrackID,
		&e.Title, &e.Artist, &e.Album, &e.DurationMs, &e.CoverURL, &e.LyricText,
		&e.LyricStatus, &e.LyricJSON, &e.LyricCredit, &e.LyricRev, &e.State, &e.BoostSeq)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, sql.ErrNoRows
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

const entryCols = `e.id, e.party_id, e.guest_id, g.name, e.provider, e.track_id, e.title, e.artist,
	e.album, e.duration_ms, e.cover_url, e.lyric_text, e.lyric_status, e.lyric_json, e.lyric_credit,
	e.lyric_rev, e.state, e.boost_seq`

// Output is the host's chosen Music Assistant player, kept across restarts and
// applied at startup. It is only changeable between parties.
func (s *Store) Output(ctx context.Context) (playerID, name string, ok bool) {
	err := s.db.QueryRowContext(ctx, `SELECT player_id, name FROM output WHERE id = 1`).Scan(&playerID, &name)
	return playerID, name, err == nil
}

func (s *Store) SaveOutput(ctx context.Context, playerID, name string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO output (id, player_id, name) VALUES (1, ?, ?)
		 ON CONFLICT (id) DO UPDATE SET player_id = excluded.player_id, name = excluded.name`,
		playerID, name)
	return err
}

// Setting reads a small persisted UI setting, falling back to def.
func (s *Store) Setting(ctx context.Context, key, def string) string {
	var value string
	if err := s.db.QueryRowContext(ctx, `SELECT value FROM setting WHERE key = ?`, key).Scan(&value); err != nil {
		return def
	}
	return value
}

func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO setting (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`,
		key, value)
	return err
}
