// Package catalog is the search catalogue Quackster queues from: Music
// Assistant in production, a deterministic fake in development and tests.
package catalog

import (
	"context"
	"strings"
)

type Track struct {
	Provider   string
	ID         string
	Title      string
	Artist     string
	Album      string
	DurationMs int64
	CoverURL   string
}

type Catalog interface {
	Search(ctx context.Context, query string, limit int) ([]Track, error)
	Lookup(ctx context.Context, id string) (Track, error)
}

// CoverPath prefixes a cover id in Track.CoverURL. The web server answers it by
// asking the catalogue, so browsers load every cover from our own origin.
const CoverPath = "/api/v1/covers/"

type Cover struct {
	ContentType string
	Data        []byte
}

// CoverSource is a catalogue that has cover art. The fake has none.
type CoverSource interface {
	Cover(ctx context.Context, id string) (Cover, error)
}

// Fake is the deterministic offline catalog used until the playback spike picks
// a real provider. No cover URLs: the stage must work with missing art.
type Fake struct {
	tracks []Track
}

func NewFake() *Fake {
	return &Fake{tracks: []Track{
		{Provider: "fake", ID: "f1", Title: "Dancing Queen", Artist: "ABBA",
			Album: "Arrival", DurationMs: 231_000},
		{Provider: "fake", ID: "f2", Title: "Bohemian Rhapsody", Artist: "Queen",
			Album: "A Night at the Opera", DurationMs: 355_000},
		{Provider: "fake", ID: "f3", Title: "Total Eclipse of the Heart", Artist: "Bonnie Tyler",
			Album: "Faster Than the Speed of Night", DurationMs: 330_000},
		{Provider: "fake", ID: "f4", Title: "I Will Survive", Artist: "Gloria Gaynor",
			Album: "Love Tracks", DurationMs: 200_000},
		{Provider: "fake", ID: "f5", Title: "Take On Me", Artist: "a-ha",
			Album: "Hunting High and Low", DurationMs: 225_000},
		{Provider: "fake", ID: "f6", Title: "Sweet Caroline", Artist: "Neil Diamond",
			Album: "Brother Love's Travelling Salvation Show", DurationMs: 200_000},
		{Provider: "fake", ID: "f7", Title: "Mr. Brightside", Artist: "The Killers",
			Album: "Hot Fuss", DurationMs: 222_000},
		{Provider: "fake", ID: "f8", Title: "Africa", Artist: "TOTO",
			Album: "Toto IV", DurationMs: 295_000},
		{Provider: "fake", ID: "f9", Title: "Wonderwall", Artist: "Oasis",
			Album: "(What's the Story) Morning Glory?", DurationMs: 258_000},
		{Provider: "fake", ID: "f10", Title: "Rolling in the Deep", Artist: "Adele",
			Album: "21", DurationMs: 228_000},
		{Provider: "fake", ID: "f11", Title: "Song 2", Artist: "Blur",
			Album: "Blur", DurationMs: 122_000},
		{Provider: "fake", ID: "f12", Title: "Toxic", Artist: "Britney Spears",
			Album: "In the Zone", DurationMs: 199_000},
	}}
}

func (f *Fake) Search(_ context.Context, query string, limit int) ([]Track, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" || limit <= 0 {
		return nil, nil
	}
	var out []Track
	for _, t := range f.tracks {
		hay := strings.ToLower(t.Title + " " + t.Artist + " " + t.Album)
		if !strings.Contains(hay, q) {
			continue
		}
		out = append(out, t)
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

func (f *Fake) Lookup(_ context.Context, id string) (Track, error) {
	for _, t := range f.tracks {
		if t.ID == id {
			return t, nil
		}
	}
	return Track{}, ErrNotFound
}

var ErrNotFound = &notFoundError{}

type notFoundError struct{}

func (*notFoundError) Error() string { return "track not found" }
