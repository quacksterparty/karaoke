package lyrics

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	dux "github.com/duxlabs-dev/dux-go/lyrics"
)

func TestNormaliseTimedLinesAndWords(t *testing.T) {
	t.Parallel()
	res := &dux.Result{
		Found:       true,
		Source:      dux.LRCLIB,
		Attribution: dux.Attribution{Text: "Lyrics by LRCLIB", URL: "https://lrclib.net"},
		Lyrics: dux.Lyrics{
			Synced: []dux.Line{
				{Start: 8, End: 13, Text: "one", Words: []dux.Word{{Start: 8, End: 9, Text: "one"}}},
				{Start: 16, Text: "lead", Group: 1},
				{Start: 16.2, Text: "backing", Group: 1},
			},
		},
	}
	p := Normalise(res)
	if p.Status != Timed || !p.Words {
		t.Fatalf("payload = %+v", p)
	}
	if len(p.Lines) != 3 || p.Lines[0].Start != 8 || p.Lines[0].Words[0].Text != "one" {
		t.Fatalf("lines = %+v", p.Lines)
	}
	if p.Lines[1].Group != 1 || p.Lines[2].Group != 1 {
		t.Fatalf("groups lost: %+v", p.Lines)
	}
	if p.Credit != "Lyrics by LRCLIB" || p.CreditURL != "https://lrclib.net" {
		t.Fatalf("credit = %q %q", p.Credit, p.CreditURL)
	}
}

func TestNormalisePlainInstrumentalAndMissing(t *testing.T) {
	t.Parallel()
	plain := Normalise(&dux.Result{Found: true, Lyrics: dux.Lyrics{Plain: "  line one\nline two  "}})
	if plain.Status != PlainOnly || plain.Plain != "line one\nline two" {
		t.Fatalf("plain = %+v", plain)
	}
	if len(plain.Lines) != 0 {
		t.Fatal("plain lyrics must not invent timing")
	}
	inst := Normalise(&dux.Result{Found: true, Lyrics: dux.Lyrics{Instrumental: true}})
	if inst.Status != Instrumental {
		t.Fatalf("instrumental = %+v", inst)
	}
	if got := Normalise(&dux.Result{Found: false}); got.Status != NotFound {
		t.Fatalf("missing = %+v", got)
	}
	if got := Normalise(nil); got.Status != NotFound {
		t.Fatalf("nil = %+v", got)
	}
	if got := Normalise(&dux.Result{Found: true}); got.Status != NotFound {
		t.Fatalf("empty = %+v", got)
	}
}

func TestSplitPasteNormalisesAndCaps(t *testing.T) {
	t.Parallel()
	lines, ok := SplitPaste("a\r\n\r\n  b  \r\nc\n")
	if !ok || len(lines) != 3 || lines[1] != "  b" || lines[2] != "c" {
		t.Fatalf("lines = %q ok=%v", lines, ok)
	}
	if _, ok := SplitPaste(" \n \t \n"); ok {
		t.Fatal("blank paste accepted")
	}
	if _, ok := SplitPaste(strings.Repeat("x", 33<<10)); ok {
		t.Fatal("oversized paste accepted")
	}
	many := strings.Repeat("\n", 501) + strings.Repeat("line\n", 501)
	if _, ok := SplitPaste(many); ok {
		t.Fatal("501 lines accepted")
	}
}

type sink struct {
	mu       sync.Mutex
	attached []string
	accept   bool
}

func (s *sink) AttachLyrics(_ context.Context, partyID, entryID int64, status, payload, credit string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attached = append(s.attached, status)
	return s.accept, nil
}

func (s *sink) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.attached)
}

func TestWorkerCoalescesAndAttaches(t *testing.T) {
	t.Parallel()
	s := &sink{accept: true}
	w := NewWorker(New(t.TempDir()), s, 2)
	defer w.Close()

	job := Job{PartyID: 1, EntryID: 7, Track: Track{Provider: "fake", ID: "f1", Title: "Dancing Queen"}}
	w.Enqueue(job)
	job.EntryID = 8
	w.Enqueue(job) // same provider track: coalesced, then attached from the cache

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && s.count() < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	if got := s.count(); got != 2 {
		t.Fatalf("attached %d payloads, want 2", got)
	}
}

func TestWorkerDropsRejectedResults(t *testing.T) {
	t.Parallel()
	s := &sink{accept: false}
	w := NewWorker(New(t.TempDir()), s, 1)
	defer w.Close()
	w.Enqueue(Job{PartyID: 1, EntryID: 9, Track: Track{Provider: "fake", ID: "x", Title: "Dancing Queen"}})
	time.Sleep(200 * time.Millisecond)
	if got := s.count(); got != 1 {
		t.Fatalf("attempted %d attaches, want 1", got)
	}
}

func TestFixtureCoversTheStageCases(t *testing.T) {
	t.Parallel()
	p := fixture(Track{Title: "Dancing Queen"})
	if p.Status != Timed || !p.Words || len(p.Lines) < 5 {
		t.Fatalf("fixture = %+v", p)
	}
	var haveGap, haveGroup, haveLong bool
	for _, l := range p.Lines {
		if l.Group > 0 {
			haveGroup = true
		}
		if len(l.Text) > 60 {
			haveLong = true
		}
	}
	if p.Lines[0].Start < 5 {
		t.Fatal("fixture needs an intro before the first line")
	}
	for i := 0; i+1 < len(p.Lines); i++ {
		if p.Lines[i].End > 0 && p.Lines[i+1].Start-p.Lines[i].End >= 2 {
			haveGap = true
		}
	}
	if !haveGap || !haveGroup || !haveLong {
		t.Fatalf("fixture missing gap/group/wrap: gap=%v group=%v wrap=%v", haveGap, haveGroup, haveLong)
	}
	if fixture(Track{Title: "Song 2"}).Status != Instrumental {
		t.Fatal("fixture needs an instrumental track")
	}
}

// flakyLooker fails the first lookup, then answers: a transient failure must
// not be cached as the permanent answer for that track.
type flakyLooker struct {
	mu    sync.Mutex
	calls int
}

func (f *flakyLooker) Lookup(context.Context, Track) Payload {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.calls == 1 {
		return Payload{Status: LookupFailed}
	}
	return Payload{Status: Timed, Lines: []Line{{Start: 1, Text: "line"}}}
}

func TestWorkerRetriesAFailedLookup(t *testing.T) {
	t.Parallel()
	s := &sink{accept: true}
	looker := &flakyLooker{}
	w := NewWorker(looker, s, 1)
	defer w.Close()

	job := Job{PartyID: 1, EntryID: 3, Track: Track{Provider: "fake", ID: "retry", Title: "Song"}}
	w.Enqueue(job)
	waitForAttaches(t, s, 1)
	w.Enqueue(job)
	waitForAttaches(t, s, 2)

	s.mu.Lock()
	defer s.mu.Unlock()
	if got := s.attached[1]; got != Timed {
		t.Fatalf("second attempt attached %q, want %q", got, Timed)
	}
}

func waitForAttaches(t *testing.T, s *sink, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && s.count() < want {
		time.Sleep(10 * time.Millisecond)
	}
	if got := s.count(); got < want {
		t.Fatalf("attached %d payloads, want %d", got, want)
	}
}

// TestMain fails the package when a test leaves a goroutine behind: targets,
// workers and their provider clients all own one.
func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}
