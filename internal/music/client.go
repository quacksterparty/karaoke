// Package music is the one Music Assistant integration: a search catalogue and
// the fixed playback queue behind party.Target. Nothing here selects an output
// at play time.
package music

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"quackster/internal/catalog"
)

// Client talks to one Music Assistant server with a server-only token. The
// queue and player are fixed by config; nothing here selects an output.
type Client struct {
	base       string
	token      string
	queueID    string
	playerID   string
	sources    []string // what search asks: the library and every music provider
	playerName string
	hc         *http.Client

	mu    sync.Mutex
	cache map[string]catalog.Track
}

type Config struct {
	URL      string
	Token    string
	PlayerID string
}

const (
	cacheLimit   = 500
	pollInterval = time.Second
)

func Open(ctx context.Context, cfg Config) (*Client, error) {
	if cfg.URL == "" || cfg.Token == "" {
		return nil, errors.New("MA_URL and MA_TOKEN must be set")
	}
	c := &Client{
		base:     strings.TrimRight(cfg.URL, "/"),
		token:    cfg.Token,
		playerID: cfg.PlayerID,
		queueID:  cfg.PlayerID, // a player's queue is always its own id
		hc:       &http.Client{Timeout: 20 * time.Second},
		cache:    map[string]catalog.Track{},
	}

	// The player is optional: a client without one still authenticates and can
	// search, so the host can pick the room output on the host page.
	if c.playerID != "" {
		if err := c.bindPlayer(ctx); err != nil {
			return nil, err
		}
	}

	var provs []provider
	if err := c.call(ctx, "providers", nil, &provs); err != nil {
		return nil, err
	}
	if c.sources = musicSources(provs); c.sources == nil {
		return nil, errors.New("no available music provider on this Music Assistant server")
	}
	if c.playerID == "" {
		return c, nil
	}

	if _, err := c.queue(ctx); err != nil {
		return nil, fmt.Errorf("queue %q: %w", c.queueID, err)
	}
	if err := c.neutralise(ctx); err != nil {
		return nil, err
	}
	return c, nil
}

// ErrPlayerNotFound means the fixed output no longer exists on the Music
// Assistant server, typically a browser player whose tab was closed. Unlike an
// unavailable or grouped target, this one is recoverable: clearing the choice
// and letting the host pick again is enough.
var ErrPlayerNotFound = errors.New("MA player not found")

// bindPlayer resolves the fixed player and refuses a target that cannot hold a
// dedicated queue.
func (c *Client) bindPlayer(ctx context.Context) error {
	var players []player
	if err := c.call(ctx, "players/all", nil, &players); err != nil {
		return err
	}
	for _, p := range players {
		if p.PlayerID != c.playerID {
			continue
		}
		c.playerName = cmp.Or(p.DisplayName, p.Name)
		if !p.Available {
			return fmt.Errorf("MA player %q is not available; open the target first", c.playerName)
		}
		if len(p.GroupMembers) > 0 {
			return fmt.Errorf("MA player %q is grouped; Quackster needs a dedicated, non-grouped target", c.playerName)
		}
		return nil
	}
	return fmt.Errorf("%w: %q not found on %s", ErrPlayerNotFound, c.playerID, c.base)
}

func (c *Client) PlayerName() string { return c.playerName }

// musicSources names what search should ask, or nil when nothing can play. It
// uses domains, not instance ids, so two accounts on one streaming service do
// not return every song twice. An unavailable provider stays listed: MA skips
// it, and it is searched again once it recovers. MA's own builtin provider is
// always there, so it says nothing about whether there is music; tracks added
// to it are found through the library.
func musicSources(provs []provider) []string {
	sources, available := []string{"library"}, false
	for _, p := range provs {
		if p.Type != "music" || p.Domain == "builtin" {
			continue
		}
		available = available || p.Available
		if !slices.Contains(sources, p.Domain) {
			sources = append(sources, p.Domain)
		}
	}
	if !available {
		return nil
	}
	return sources
}

// Search returns tracks from every music source, keyed by the URI MA handed
// back. The sources are named because MA otherwise skips a provider when the
// library already has a close match, which would hide karaoke versions.
func (c *Client) Search(ctx context.Context, query string, limit int) ([]catalog.Track, error) {
	var res searchResults
	err := c.call(ctx, "music/search", map[string]any{
		"search_query": query,
		"media_types":  []string{"track"},
		"limit":        limit,
		"providers":    c.sources,
	}, &res)
	if err != nil {
		return nil, err
	}
	out := make([]catalog.Track, 0, len(res.Tracks))
	for _, t := range res.Tracks {
		source, id, ok := strings.Cut(t.URI, "://track/")
		if !ok || source == "" || id == "" {
			continue
		}
		out = append(out, catalog.Track{
			Provider:   source,
			ID:         t.URI,
			Title:      t.Name,
			Artist:     artistNames(t.Artists),
			Album:      t.Album.Name,
			DurationMs: int64(t.Duration * 1000),
			CoverURL:   coverURL(t.Metadata.Images, []image{t.Album.Image}, t.Album.Metadata.Images),
		})
	}
	c.remember(out)
	return out, nil
}

// Lookup resolves a queued track from the bounded search cache. A client can
// only enqueue something the server itself returned from search.
func (c *Client) Lookup(_ context.Context, id string) (catalog.Track, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.cache[id]
	if !ok {
		return catalog.Track{}, catalog.ErrNotFound
	}
	return t, nil
}

func (c *Client) remember(tracks []catalog.Track) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.cache) >= cacheLimit {
		// One room, short parties: dropping the cache only means the guest
		// searches again. A stale ID then fails loudly instead of resolving
		// to some other recording.
		c.cache = map[string]catalog.Track{}
	}
	for _, t := range tracks {
		c.cache[t.ID] = t
	}
}

func (c *Client) playOne(ctx context.Context, uri string) error {
	return c.call(ctx, "player_queues/play_media", map[string]any{
		"queue_id": c.queueID,
		"media":    []string{uri},
		"option":   "replace",
	}, nil)
}

func (c *Client) neutralise(ctx context.Context) error {
	repeatOff := map[string]any{"queue_id": c.queueID, "repeat_mode": "off"}
	if err := c.call(ctx, "player_queues/repeat", repeatOff, nil); err != nil {
		return fmt.Errorf("repeat off: %w", err)
	}
	autoplayOff := map[string]any{"queue_id": c.queueID, "autoplay_enabled": false}
	if err := c.call(ctx, "player_queues/autoplay", autoplayOff, nil); err != nil {
		return fmt.Errorf("autoplay off: %w", err)
	}
	q, err := c.queue(ctx)
	if err != nil {
		return err
	}
	if q.ShuffleEnabled {
		shuffleOff := map[string]any{"queue_id": c.queueID, "shuffle_enabled": false}
		if err := c.call(ctx, "player_queues/shuffle", shuffleOff, nil); err != nil {
			return fmt.Errorf("shuffle off: %w", err)
		}
	}
	return nil
}

// Reconcile pauses playback that was already running when Go restarted, but
// only when the fixed queue still holds that exact track. An unrelated source
// on the same player is left untouched.
func (c *Client) Reconcile(ctx context.Context, trackID string) error {
	if trackID == "" {
		return nil
	}
	q, err := c.queue(ctx)
	if err != nil {
		return err
	}
	if q.currentURI() != trackID || q.State != "playing" {
		return nil
	}
	return c.call(ctx, "player_queues/pause", map[string]any{"queue_id": c.queueID}, nil)
}

func (c *Client) queue(ctx context.Context) (*playerQueue, error) {
	var q playerQueue
	if err := c.call(ctx, "player_queues/get", map[string]any{"queue_id": c.queueID}, &q); err != nil {
		return nil, err
	}
	if q.QueueID != c.queueID {
		return nil, fmt.Errorf("unexpected queue id %q", q.QueueID)
	}
	return &q, nil
}

func (c *Client) call(ctx context.Context, command string, args map[string]any, out any) error {
	if args == nil {
		args = map[string]any{}
	}
	body, err := json.Marshal(map[string]any{"command": command, "args": args})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	res, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("MA %s: %w", command, err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("MA %s: %s: %s", command, res.Status, strings.TrimSpace(string(data)))
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("MA %s: decode: %w", command, err)
	}
	return nil
}

// --- wire types (only the fields Quackster uses) ---

type player struct {
	PlayerID     string   `json:"player_id"`
	DisplayName  string   `json:"display_name"`
	Name         string   `json:"name"`
	Available    bool     `json:"available"`
	GroupMembers []string `json:"group_members"`
}

type provider struct {
	Type      string `json:"type"`
	Domain    string `json:"domain"`
	Available bool   `json:"available"`
}

type artist struct {
	Name string `json:"name"`
}

type image struct {
	ProxyID string `json:"proxy_id"`
}

type track struct {
	ItemID   string   `json:"item_id"`
	Provider string   `json:"provider"`
	Name     string   `json:"name"`
	URI      string   `json:"uri"`
	Duration float64  `json:"duration"`
	Artists  []artist `json:"artists"`
	Album    struct {
		Name     string `json:"name"`
		Image    image  `json:"image"`
		Metadata struct {
			Images []image `json:"images"`
		} `json:"metadata"`
	} `json:"album"`
	Metadata struct {
		Images []image `json:"images"`
	} `json:"metadata"`
}

type searchResults struct {
	Tracks []track `json:"tracks"`
}

type queueItem struct {
	QueueItemID string `json:"queue_item_id"`
	Name        string `json:"name"`
	MediaItem   *struct {
		URI  string `json:"uri"`
		Name string `json:"name"`
	} `json:"media_item"`
}

type playerQueue struct {
	QueueID         string     `json:"queue_id"`
	State           string     `json:"state"`
	Ended           bool       `json:"ended"`
	ElapsedTime     float64    `json:"elapsed_time"`
	ElapsedTimeAt   float64    `json:"elapsed_time_last_updated"`
	PlaybackSpeed   float64    `json:"playback_speed"`
	Active          *bool      `json:"active"`
	Available       *bool      `json:"available"`
	Items           int        `json:"items"`
	RepeatMode      string     `json:"repeat_mode"`
	AutoplayEnabled bool       `json:"autoplay_enabled"`
	ShuffleEnabled  bool       `json:"shuffle_enabled"`
	CurrentItem     *queueItem `json:"current_item"`
	NextItem        *queueItem `json:"next_item"`
}

func (q *playerQueue) currentURI() string {
	if q.CurrentItem == nil || q.CurrentItem.MediaItem == nil {
		return ""
	}
	return q.CurrentItem.MediaItem.URI
}

// onItem reports whether the queue's current item is the one we started.
func (q *playerQueue) onItem(itemID string) bool {
	return itemID != "" && q.CurrentItem != nil && q.CurrentItem.QueueItemID == itemID
}

// nearEnd reports whether this queue's own position is within the end lead of
// d, so the room does not sit silent while MA catches up. The sender is asked
// for its duration because MA's own duration can differ from the catalogue's.
func (q *playerQueue) nearEnd(d time.Duration) bool {
	return d > 0 && q.ElapsedTime >= d.Seconds()-endLead.Seconds()
}

func artistNames(as []artist) string {
	names := make([]string, 0, len(as))
	for _, a := range as {
		names = append(names, a.Name)
	}
	return strings.Join(names, ", ")
}

// proxyID is MA's opaque image id. MA only serves images it registered itself,
// so an id cannot point the server at an arbitrary address.
var proxyID = regexp.MustCompile(`^[0-9a-f]{64}$`)

// coverURL is our own address for the first image MA can serve, so browsers
// never talk to MA. Local files often carry artwork on the album only.
func coverURL(groups ...[]image) string {
	for _, images := range groups {
		for _, img := range images {
			if proxyID.MatchString(img.ProxyID) {
				return catalog.CoverPath + img.ProxyID
			}
		}
	}
	return ""
}

const maxCoverBytes = 5 << 20

// Cover fetches one image from MA's image proxy, which needs no token. The id
// survives restarts and output switches, so nothing is kept here.
func (c *Client) Cover(ctx context.Context, id string) (catalog.Cover, error) {
	if !proxyID.MatchString(id) {
		return catalog.Cover{}, catalog.ErrNotFound
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/imageproxy/"+id+"?size=512&fmt=jpeg", nil)
	if err != nil {
		return catalog.Cover{}, err
	}
	res, err := c.hc.Do(req)
	if err != nil {
		return catalog.Cover{}, fmt.Errorf("MA cover: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return catalog.Cover{}, catalog.ErrNotFound
	}
	if res.StatusCode != http.StatusOK {
		return catalog.Cover{}, fmt.Errorf("MA cover: %s", res.Status)
	}
	// Bitmaps only: an SVG served from our origin could carry script.
	kind, _, _ := strings.Cut(res.Header.Get("Content-Type"), ";")
	if kind != "image/jpeg" && kind != "image/png" {
		return catalog.Cover{}, fmt.Errorf("MA cover: unexpected type %q", kind)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxCoverBytes+1))
	if err != nil {
		return catalog.Cover{}, fmt.Errorf("MA cover: %w", err)
	}
	if len(data) > maxCoverBytes {
		return catalog.Cover{}, errors.New("MA cover: too large")
	}
	return catalog.Cover{ContentType: kind, Data: data}, nil
}
