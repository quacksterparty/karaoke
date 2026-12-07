package music

import (
	"cmp"
	"context"
	"errors"
	"sync"
)

var ErrUnknownPlayer = errors.New("unknown or unusable output")

// PlayerOption is one candidate for the fixed output.
type PlayerOption struct {
	ID   string
	Name string
}

// Switcher owns the one Music Assistant backend and can move it to another
// player at any time. A running song does not follow: a Music Assistant queue
// belongs to one player, so the engine restarts the song on the new one.
type Switcher struct {
	base Config

	mu     sync.Mutex
	client *Client
	target *Target
}

func NewSwitcher(ctx context.Context, cfg Config) (*Switcher, error) {
	s := &Switcher{base: cfg}
	if err := s.open(ctx, cfg.PlayerID); err != nil {
		return nil, err
	}
	return s, nil
}

// open replaces the backend. The previous target stops sampling. Without a
// player id there is no queue to own, so the switcher holds a search-only
// client and no target until the host picks one.
func (s *Switcher) open(ctx context.Context, playerID string) error {
	cfg := s.base
	cfg.PlayerID = playerID // the queue follows the player, so there is nothing else to carry
	c, err := Open(ctx, cfg)
	if err != nil {
		return err
	}
	var newTarget *Target
	if playerID != "" {
		newTarget = NewTarget(c)
	}

	s.mu.Lock()
	old := s.target
	s.client, s.target = c, newTarget
	s.mu.Unlock()
	if old != nil {
		old.Close()
	}
	return nil
}

func (s *Switcher) Catalog() *Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.client
}

// Target is nil until the host picks a player.
func (s *Switcher) Target() *Target {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.target
}

func (s *Switcher) Name() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client == nil {
		return ""
	}
	return s.client.PlayerName()
}

// PlayerID is the bound player, or "" when no output is selected.
func (s *Switcher) PlayerID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client == nil {
		return ""
	}
	return s.client.playerID
}

// Reconcile pauses a leftover track from before a restart.
func (s *Switcher) Reconcile(ctx context.Context, trackID string) error {
	s.mu.Lock()
	c := s.client
	s.mu.Unlock()
	return c.Reconcile(ctx, trackID)
}

// Close stops the active target from sampling. open keeps the swap path tidy;
// this covers the last target and shutdown.
func (s *Switcher) Close() {
	s.mu.Lock()
	t := s.target
	s.mu.Unlock()
	if t != nil {
		t.Close()
	}
}

// Players lists usable targets: available and not grouped.
func (s *Switcher) Players(ctx context.Context) ([]PlayerOption, error) {
	s.mu.Lock()
	c := s.client
	s.mu.Unlock()
	var players []player
	if err := c.call(ctx, "players/all", nil, &players); err != nil {
		return nil, err
	}
	out := make([]PlayerOption, 0, len(players))
	for _, p := range players {
		if !p.Available || len(p.GroupMembers) > 0 {
			continue
		}
		out = append(out, PlayerOption{ID: p.PlayerID, Name: cmp.Or(p.DisplayName, p.Name)})
	}
	return out, nil
}

// Select validates and activates a player, returning its display name.
func (s *Switcher) Select(ctx context.Context, playerID string) (string, error) {
	opts, err := s.Players(ctx)
	if err != nil {
		return "", err
	}
	for _, o := range opts {
		if o.ID != playerID {
			continue
		}
		if err := s.open(ctx, playerID); err != nil {
			return "", err
		}
		return o.Name, nil
	}
	return "", ErrUnknownPlayer
}
