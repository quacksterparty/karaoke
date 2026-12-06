// Package lyrics normalises lyric lookups for the queue and keeps pasted text.
//
// One dux-go client is shared for its cache, rate limits and request dedup.
// Timing data is stored with the queue entry so a replay and a restart both
// keep their lines.
package lyrics

import (
	"context"
	"strings"
	"time"

	dux "github.com/duxlabs-dev/dux-go/lyrics"
)

// Status values mirror the plan's normalised set.
const (
	LookingUp    = "looking_up"
	Timed        = "timed"
	PlainOnly    = "plain_only"
	NotFound     = "not_found"
	Instrumental = "instrumental"
	LookupFailed = "lookup_failed"
)

// Payload is what the stage and phones render. It contains text only, never
// markup from a provider.
type Payload struct {
	Status    string `json:"status"`
	Lines     []Line `json:"lines,omitempty"`
	Plain     string `json:"plain,omitempty"`
	Words     bool   `json:"words,omitempty"`
	Credit    string `json:"credit,omitempty"`
	CreditURL string `json:"credit_url,omitempty"`
	Source    string `json:"source,omitempty"`
}

// Line is one lyric line. Group marks lines that are sung together (lead and
// backing vocal); the stage shows them as one active block.
type Line struct {
	Start float64 `json:"start"`
	End   float64 `json:"end,omitempty"`
	Text  string  `json:"text"`
	Group int     `json:"group,omitempty"`
	Words []Word  `json:"words,omitempty"`
}

type Word struct {
	Start float64 `json:"start"`
	End   float64 `json:"end,omitempty"`
	Text  string  `json:"text"`
}

// Track is the catalogue metadata a lookup needs. No guest-supplied URLs and no
// file paths ever reach a provider.
type Track struct {
	Provider   string
	ID         string
	Title      string
	Artist     string
	Album      string
	DurationMs int64
}

type Client struct {
	dux *dux.Client
}

func New(cacheDir string) *Client {
	return &Client{dux: dux.New(dux.Options{
		CacheDir:  cacheDir,
		UserAgent: "Quackster/1.0 (+party karaoke)",
	})}
}

// Lookup blocks on the network; callers run it in the worker pool.
func (c *Client) Lookup(ctx context.Context, t Track) Payload {
	if t.Provider == "fake" {
		return fixture(t)
	}
	res, err := c.dux.Lookup(ctx, dux.Request{
		Title:    t.Title,
		Artist:   t.Artist,
		Album:    t.Album,
		Duration: time.Duration(t.DurationMs) * time.Millisecond,
	})
	if err != nil {
		return Payload{Status: LookupFailed}
	}
	return Normalise(res)
}

// Normalise maps a dux-go result onto the statuses the UI shows.
func Normalise(res *dux.Result) Payload {
	if res == nil || !res.Found {
		return Payload{Status: NotFound}
	}
	p := Payload{Credit: res.Attribution.Text, CreditURL: res.Attribution.URL, Source: string(res.Source)}
	if p.Credit == "" && res.Attribution.Name != "" {
		p.Credit = res.Attribution.Name
	}
	if res.Instrumental {
		p.Status = Instrumental
		return p
	}
	if len(res.Synced) > 0 {
		p.Status = Timed
		p.Lines = make([]Line, 0, len(res.Synced))
		for _, l := range res.Synced {
			line := Line{
				Start: float64(l.Start),
				End:   float64(l.End),
				Text:  l.Text,
				Group: l.Group,
			}
			if len(l.Words) > 0 {
				line.Words = make([]Word, 0, len(l.Words))
				for _, w := range l.Words {
					line.Words = append(line.Words, Word{Start: float64(w.Start), End: float64(w.End), Text: w.Text})
				}
				p.Words = true
			}
			p.Lines = append(p.Lines, line)
		}
		return p
	}
	if text := strings.TrimSpace(res.Plain); text != "" {
		p.Status = PlainOnly
		p.Plain = text
		return p
	}
	p.Status = NotFound
	return p
}

// SplitPaste validates browser-pasted lyrics and returns normalised lines.
func SplitPaste(text string) ([]string, bool) {
	if len(text) > 32<<10 {
		return nil, false
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		l = strings.TrimRight(l, " \t")
		if strings.TrimSpace(l) == "" {
			continue
		}
		out = append(out, l)
		if len(out) > 500 {
			return nil, false
		}
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

// fixture returns crafted lyrics for the fake catalogue: an intro gap, a timed
// gap, a line that wraps, two lines sung together, word timing and an
// instrumental track. Dev and tests only.
func fixture(t Track) Payload {
	if t.Title == "Song 2" {
		return Payload{Status: Instrumental, Credit: "fixture"}
	}
	if t.Title == "Wonderwall" {
		// Plain-only fixture: no timing, manual lines from a phone.
		return Payload{Status: PlainOnly, Credit: "fixture", Plain: "Today is gonna be the day\nThat they're gonna throw it back to you\nBy now you should've somehow\nRealised what you gotta do"}
	}
	words := func(text string, start float64, step float64) []Word {
		var out []Word
		for i, w := range strings.SplitAfter(text, " ") {
			if strings.TrimSpace(w) == "" {
				continue
			}
			out = append(out, Word{Start: start + float64(i)*step, End: start + float64(i+1)*step, Text: w})
		}
		return out
	}
	return Payload{
		Status: Timed,
		Words:  true,
		Credit: "fixture",
		Lines: []Line{
			{Start: 8, End: 13, Text: "This is the first line, and it is long enough to wrap on a narrow stage column", Words: words("This is the first line, and it is long enough to wrap on a narrow stage column", 8, 0.2)},
			{Start: 13, End: 16, Text: "second line, short", Words: words("second line, short", 13, 0.35)},
			{Start: 16, End: 18, Text: "and a line for the lead voice", Group: 1},
			{Start: 16.2, End: 18, Text: "(backing vocal together)", Group: 1},
			// A known gap of 6 s before the next line, to exercise the ring.
			{Start: 24, End: 30, Text: "after the gap the ring fills up", Words: words("after the gap the ring fills up", 24, 0.3)},
			{Start: 30, End: 34, Text: "last timed line"},
		},
	}
}
