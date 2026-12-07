package web

import (
	"context"
	"io"
	neturl "net/url"
	"strconv"
	"strings"

	"quackster/internal/catalog"
	"quackster/internal/lyrics"
	"quackster/internal/party"
)

// View data doubles as the templ component so handlers pass one value to
// render without wrapping each call site.

type joinData struct {
	Invite string
	Name   string
	Err    string
}

func (d joinData) Render(ctx context.Context, w io.Writer) error {
	return joinPage(d).Render(ctx, w)
}

type roomData struct {
	Player string
	Party  *party.Party
	Queue  []*party.Entry
	Now    nowData
	Me     int64
	Spent  bool
}

func (d roomData) Render(ctx context.Context, w io.Writer) error {
	return roomPage(d).Render(ctx, w)
}

type queueData struct {
	Queue []*party.Entry
	Me    int64
	Spent bool
	// OOB marks a fragment response: only it carries the out-of-band lyrics
	// nag, because the page render would place the same element twice.
	OOB bool
}

func (d queueData) Render(ctx context.Context, w io.Writer) error {
	return queueList(d).Render(ctx, w)
}

// myMissingLyrics lists the caller's own songs that have no lyrics yet. The ids
// double as the key the browser remembers a dismissal by, so a song that turns
// up without lyrics later asks again.
func (d queueData) myMissingLyrics() (ids string, n int) {
	var mine []string
	for _, e := range d.Queue {
		if e.GuestID == d.Me && lyricState(e) == "missing" {
			mine = append(mine, strconv.FormatInt(e.ID, 10))
		}
	}
	return strings.Join(mine, ","), len(mine)
}

type searchData struct {
	Query   string
	Results []catalog.Track
	Err     string
	// More reports that the provider filled the page, so another one may exist.
	More bool
}

func (d searchData) Render(ctx context.Context, w io.Writer) error {
	return searchResults(d).Render(ctx, w)
}

type noticeData struct {
	Message string
	OK      bool
}

func (d noticeData) Render(ctx context.Context, w io.Writer) error {
	return notice(d).Render(ctx, w)
}

type hostLoginData struct{ Err string }

func (d hostLoginData) Render(ctx context.Context, w io.Writer) error {
	return hostLogin(d).Render(ctx, w)
}

type hostHomeData struct {
	Output   string
	OutputID string
	Outputs  []OutputOption
	Err      string
}

func (d hostHomeData) Render(ctx context.Context, w io.Writer) error {
	return hostHome(d).Render(ctx, w)
}

type hostDashData struct {
	Party   *party.Party
	JoinURL string
	Queue   []*party.Entry
	Now     nowData
	QR      string
	Output  string
	// OutputID is the selected player; the picker marks it by id because two
	// players can share a display name.
	OutputID string
	Outputs  []OutputOption
	Err      string
}

// outputLabel names a player, with a short id when another player shares the
// name: two browser tabs of the same web player are otherwise identical rows.
func outputLabel(o OutputOption, opts []OutputOption) string {
	for _, other := range opts {
		if other.ID != o.ID && other.Name == o.Name {
			return o.Name + " · " + o.ID[:min(6, len(o.ID))]
		}
	}
	return o.Name
}

type stagePageView struct{}

func (stagePageView) Render(ctx context.Context, w io.Writer) error {
	return stage().Render(ctx, w)
}

func (d hostDashData) Render(ctx context.Context, w io.Writer) error {
	return hostDashboard(d).Render(ctx, w)
}

type hostLiveData struct {
	Party *party.Party
	Queue []*party.Entry
	Now   nowData
}

func (d hostLiveData) Render(ctx context.Context, w io.Writer) error {
	return hostLive(d).Render(ctx, w)
}

type nowData struct {
	Current *party.Entry
	PlayID  int64
	Player  int64
	Cursor  int
	// Lines are plain lyrics, one per manual cursor step; Timed holds the
	// synced lines the room ticker follows.
	Lines    []string
	Timed    []lyrics.Line
	Status   string
	Credit   string
	Playing  bool
	Position float64
	CanEdit  bool
}

func (d nowData) Render(ctx context.Context, w io.Writer) error {
	return nowPlaying(d).Render(ctx, w)
}

// searchURL is the next page of the same query. show counts what is on screen.
func searchURL(query string, show int) string {
	return "/room/search?" + neturl.Values{
		"q":    {query},
		"show": {strconv.Itoa(show)},
	}.Encode()
}

func msToClock(ms int64) string {
	if ms <= 0 {
		return "0:00"
	}
	total := ms / 1000
	return strconv.FormatInt(total/60, 10) + ":" + pad2(total%60)
}

func pad2(n int64) string {
	if n < 10 {
		return "0" + strconv.FormatInt(n, 10)
	}
	return strconv.FormatInt(n, 10)
}

func geniusURL(e *party.Entry) string {
	if e == nil {
		return "https://genius.com/"
	}
	return "https://genius.com/search?q=" + neturl.QueryEscape(e.Artist+" "+e.Title)
}

// manualLineClass marks the line the requester is on, so a plain-lyric song is
// readable without the script having run yet.
func manualLineClass(i, cursor int) string {
	if i == cursor {
		return "lyric-line active"
	}
	if i < cursor {
		return "lyric-line gone"
	}
	return "lyric-line"
}

func entryClass(e *party.Entry) string {
	if e.State == party.EntryCurrent {
		return "entry current"
	}
	return "entry"
}

// lyricState names what the queue shows about a song's lyrics: synced when the
// stage has timings, plain when only text exists, missing when the requester can
// still paste them, and blank while the lookup runs or the song is instrumental.
func lyricState(e *party.Entry) string {
	switch entryLyrics(e).Status {
	case lyrics.Timed:
		return "synced"
	case lyrics.PlainOnly:
		return "plain"
	case lyrics.NotFound, lyrics.LookupFailed:
		return "missing"
	}
	return ""
}

// lyricsAddClass is the icon-only badge in the queue, or a labelled button in
// the now cards.
func lyricsAddClass(label string) string {
	if label == "" {
		return "lyric-badge missing"
	}
	return "small ghost"
}

func boostPath(id int64) string { return "/room/requests/" + strconv.FormatInt(id, 10) + "/boost" }

func removePath(id int64) string { return "/host/requests/" + strconv.FormatInt(id, 10) + "/remove" }
