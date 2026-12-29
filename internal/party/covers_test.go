package party

import (
	"path/filepath"
	"testing"

	"quackster/internal/catalog"
)

// TestOpenDropsRemoteCovers: a queue saved by an older version links straight
// to TIDAL, which pages may no longer load. Our own cover paths are kept.
func TestOpenDropsRemoteCovers(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "covers.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	p, guests := joinTests(t, s, "Ada")
	old, current := songA, songB
	old.CoverURL = "https://resources.tidal.com/images/a/750x750.jpg"
	current.CoverURL = catalog.CoverPath + "id"
	for _, song := range []catalog.Track{old, current} {
		if _, err := s.Request(t.Context(), p.ID, guests[0].ID, song); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()

	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	queue, err := s.Queue(t.Context(), p.ID)
	if err != nil || len(queue) != 2 {
		t.Fatalf("queue: %d rows, %v", len(queue), err)
	}
	if queue[0].CoverURL != "" || queue[1].CoverURL != current.CoverURL {
		t.Fatalf("covers = %q, %q", queue[0].CoverURL, queue[1].CoverURL)
	}
}
