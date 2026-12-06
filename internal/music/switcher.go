package music

import (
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
// player between parties. It never switches mid-party.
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

// open replaces the backend. The previous target stops sampling.
func (s *Switcher) open(ctx context.Context, playerID string) error {
	cfg := s.base
	cfg.PlayerID = playerID
	cfg.QueueID = "" // a queue id belongs to one player and never travels with it
	c, err := Open(ctx, cfg)
	if err != nil {
		return err
	}
	newTarget := NewTarget(c)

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

// Reconcile pauses a leftover track from before a restart.
func (s *Switcher) Reconcile(ctx context.Context, trackID string) error {
	s.mu.Lock()
	c := s.client
	s.mu.Unlock()
	return c.Reconcile(ctx, trackID)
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
		out = append(out, PlayerOption{ID: p.PlayerID, Name: firstNonEmpty(p.DisplayName, p.Name)})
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
