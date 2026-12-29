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

	"quackster/internal/party/partydb"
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
	q   *partydb.Queries
	hub *Hub
}

// These three mirror the generated row structs field for field, so a row
// converts with Party(row), Entry(row) or Guest(row) and no Scan plumbing.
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
	s := &Store{db: db, q: partydb.New(db), hub: NewHub()}
	// A crash must not look like a playing attempt on recovery: keep the
	// current request, invalidate its attempt, wait for an explicit Resume.
	tx, err := db.Begin()
	if err != nil {
		db.Close()
		return nil, err
	}
	q := s.q.WithTx(tx)
	if err := q.BumpRevision(context.Background()); err != nil {
		tx.Rollback()
		db.Close()
		return nil, fmt.Errorf("recover: %w", err)
	}
	if err := q.PauseRunningParty(context.Background()); err != nil {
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

// migrateColumns updates databases created before lyrics and local covers existed.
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
	// Covers used to be direct links to TIDAL, which the page policy now blocks.
	_, err := db.Exec(`UPDATE entry SET cover_url = '' WHERE cover_url LIKE 'https://%'`)
	return err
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
	q := s.q.WithTx(tx)
	if err := q.BumpRevision(ctx); err != nil {
		return nil, err
	}
	if err := q.CreateParty(ctx, invite[:32]); err != nil {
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

// partyByID reads a party through whichever Queries handle is in play, so
// callers read one the same way inside and outside a transaction.
func partyByID(ctx context.Context, q *partydb.Queries, id int64) (*Party, error) {
	row, err := q.PartyByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoParty
	}
	if err != nil {
		return nil, err
	}
	p := Party(row)
	return &p, nil
}

// RoomSnapshot is one revision of the party and its queue. A nil Party is idle.
type RoomSnapshot struct {
	Revision int64
	Party    *Party
	Queue    []*Entry
	Current  *Entry
	Guest    *Guest
}

// ReadRoom keeps the revision and the rows it describes in the same SQLite transaction.
// The optional session binds a guest snapshot to its party, even if a new party
// started after the cookie was checked.
func (s *Store) ReadRoom(ctx context.Context, session *Session) (RoomSnapshot, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return RoomSnapshot{}, err
	}
	defer tx.Rollback()
	q := s.q.WithTx(tx)

	p, err := currentParty(ctx, q)
	if errors.Is(err, ErrNoParty) && session == nil {
		revision, err := q.Revision(ctx)
		return RoomSnapshot{Revision: revision}, err
	}
	if err != nil {
		return RoomSnapshot{}, err
	}
	room := RoomSnapshot{Revision: p.Revision, Party: p}
	if session != nil {
		if session.PartyID != p.ID {
			return RoomSnapshot{}, ErrNoParty
		}
		room.Guest, err = guestByID(ctx, q, session.GuestID)
		if errors.Is(err, ErrGuestNotFound) {
			return RoomSnapshot{}, ErrNoParty
		}
		if err != nil {
			return RoomSnapshot{}, err
		}
		if room.Guest.PartyID != p.ID {
			return RoomSnapshot{}, ErrNoParty
		}
	}

	room.Queue, err = readQueue(ctx, q, p.ID)
	if err != nil {
		return RoomSnapshot{}, err
	}
	for _, entry := range room.Queue {
		if entry.State == EntryCurrent {
			room.Current = entry
			break
		}
	}
	return room, nil
}

func (s *Store) Party(ctx context.Context) (*Party, error) {
	return currentParty(ctx, s.q)
}

func currentParty(ctx context.Context, q *partydb.Queries) (*Party, error) {
	row, err := q.CurrentParty(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoParty
	}
	if err != nil {
		return nil, err
	}
	p := Party(row)
	return &p, nil
}

func (s *Store) PartyByInvite(ctx context.Context, invite string) (*Party, error) {
	row, err := s.q.PartyByInvite(ctx, invite)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoParty
	}
	if err != nil {
		return nil, err
	}
	p := Party(row)
	return &p, nil
}

func (s *Store) bumpRevision(ctx context.Context, q *partydb.Queries, partyID int64) error {
	if err := q.BumpRevision(ctx); err != nil {
		return err
	}
	return q.SetPartyRevision(ctx, partyID)
}

// Revision is the current counter. It is served even without a party, so an
// ended party is a newer revision than the party's own last one.
func (s *Store) Revision(ctx context.Context) int64 {
	v, err := s.q.Revision(ctx)
	if err != nil {
		return 0
	}
	return v
}

// SavePlayTarget records the player's queue item for an attempt. It is the one
// correlation that survives a restart, so the stage keeps following a song the
// player never stopped playing.
func (s *Store) SavePlayTarget(ctx context.Context, playID int64, itemID string) error {
	return s.q.SavePlayTarget(ctx, partydb.SavePlayTargetParams{PlayID: playID, ItemID: itemID})
}

// PlayTarget is the attempt the last run started and the queue item behind it.
func (s *Store) PlayTarget(ctx context.Context) (playID int64, itemID string, ok bool) {
	row, err := s.q.PlayTarget(ctx)
	if err != nil {
		return 0, "", false
	}
	return row.PlayID, row.ItemID, true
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
	return Change{
		Revision: p.Revision,
		PartyID:  p.ID,
		PlayID:   p.ActivePlay,
		HasTrack: p.CurrentEntry.Valid,
	}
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
	q := s.q.WithTx(tx)
	if err := q.DeletePartySessions(ctx, sql.NullInt64{Int64: partyID, Valid: true}); err != nil {
		return err
	}
	if err := q.DeleteParty(ctx, partyID); err != nil {
		return err
	}
	if err := q.BumpRevision(ctx); err != nil {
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
	err = s.q.CreateSession(ctx, partydb.CreateSessionParams{
		TokenHash: hashToken(tok),
		Kind:      kind,
		PartyID:   sql.NullInt64{Int64: partyID, Valid: true},
		GuestID:   sql.NullInt64{Int64: guestID, Valid: true},
	})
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
	row, err := s.q.SessionByToken(ctx, hashToken(tok))
	if err != nil {
		return nil, false
	}
	return &Session{
		Kind:       row.Kind,
		PartyID:    row.PartyID.Int64,
		GuestID:    row.GuestID.Int64,
		GuestName:  row.Name.String,
		BoostSpent: row.BoostSpent,
	}, true
}

func (s *Store) GuestByID(ctx context.Context, id int64) (*Guest, error) {
	return guestByID(ctx, s.q, id)
}

func guestByID(ctx context.Context, q *partydb.Queries, id int64) (*Guest, error) {
	row, err := q.GuestByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrGuestNotFound
	}
	if err != nil {
		return nil, err
	}
	g := Guest(row)
	return &g, nil
}

// Join creates the guest for this party. An existing browser is recognised by
// its cookie before this is called, and a name already in the party is refused.
func (s *Store) Join(ctx context.Context, partyID int64, name string) (*Guest, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 32 {
		return nil, ErrBadName
	}
	key := strings.ToLower(name)
	err := s.q.CreateGuest(ctx, partydb.CreateGuestParams{PartyID: partyID, Name: name, NameKey: key})
	if err != nil {
		// Matching the column names, not just "UNIQUE", keeps a different
		// constraint from being reported as a taken name.
		if strings.Contains(err.Error(), "guest.name_key") {
			return nil, ErrNameTaken
		}
		return nil, err
	}
	row, err := s.q.GuestByName(ctx, partydb.GuestByNameParams{PartyID: partyID, NameKey: key})
	if err != nil {
		return nil, err
	}
	g := Guest(row)
	return &g, nil
}

// Output is the host's chosen Music Assistant player, kept across restarts and
// applied at startup. Changing it mid-party restarts the current song there.
func (s *Store) Output(ctx context.Context) (playerID, name string, ok bool) {
	row, err := s.q.Output(ctx)
	if err != nil {
		return "", "", false
	}
	return row.PlayerID, row.Name, true
}

func (s *Store) SaveOutput(ctx context.Context, playerID, name string) error {
	return s.q.SaveOutput(ctx, partydb.SaveOutputParams{PlayerID: playerID, Name: name})
}

// ClearOutput forgets the chosen player, so the host page offers the picker
// again instead of naming an output that no longer exists.
func (s *Store) ClearOutput(ctx context.Context) error {
	return s.q.ClearOutput(ctx)
}

// Setting reads a small persisted UI setting, falling back to def.
func (s *Store) Setting(ctx context.Context, key, def string) string {
	value, err := s.q.Setting(ctx, key)
	if err != nil {
		return def
	}
	return value
}

func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	return s.q.SaveSetting(ctx, partydb.SaveSettingParams{Key: key, Value: value})
}
