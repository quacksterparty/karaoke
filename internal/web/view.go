package web

import (
	"context"
	"io"
	neturl "net/url"
	"strconv"
	"time"

	"quackster/internal/catalog"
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
	Player  string
	Party   *party.Party
	Queue   []*party.Entry
	Current *party.Entry
	Me      int64
	Spent   bool
	PlayID  int64
	Cursor  int
	Lines   []string
	Status  string
}

func (d roomData) Render(ctx context.Context, w io.Writer) error {
	return roomPage(d).Render(ctx, w)
}

type queueData struct {
	Queue []*party.Entry
	Me    int64
	Spent bool
}

func (d queueData) Render(ctx context.Context, w io.Writer) error {
	return queueList(d).Render(ctx, w)
}

type searchData struct {
	Query   string
	Results []catalog.Track
	Err     string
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
	Output  string
	Outputs []OutputOption
	Err     string
}

func (d hostHomeData) Render(ctx context.Context, w io.Writer) error {
	return hostHome(d).Render(ctx, w)
}

type hostDashData struct {
	Party   *party.Party
	JoinURL string
	Queue   []*party.Entry
	Current *party.Entry
	QR      string
	Output  string
	PlayID  int64
	Cursor  int
	Lines   []string
	Status  string
	Err     string
}

type stagePageView struct{}

func (stagePageView) Render(ctx context.Context, w io.Writer) error {
	return stage().Render(ctx, w)
}

func (d hostDashData) Render(ctx context.Context, w io.Writer) error {
	return hostDashboard(d).Render(ctx, w)
}

type hostLiveData struct {
	Party   *party.Party
	Queue   []*party.Entry
	Current *party.Entry
	PlayID  int64
	Cursor  int
	Lines   []string
	Status  string
}

func (d hostLiveData) Render(ctx context.Context, w io.Writer) error {
	return hostLive(d).Render(ctx, w)
}

func (d hostLiveData) line() string {
	return lineAt(d.Lines, d.Cursor)
}

type nowData struct {
	Current *party.Entry
	PlayID  int64
	Player  int64
	Cursor  int
	Lines   []string
	Status  string
	CanEdit bool
	Host    bool
}

func (d nowData) Render(ctx context.Context, w io.Writer) error {
	return nowPlaying(d).Render(ctx, w)
}

func (d nowData) line() string {
	if d.Cursor < 0 || d.Cursor >= len(d.Lines) {
		return ""
	}
	return d.Lines[d.Cursor]
}

func msToClock(ms int64) string {
	if ms <= 0 {
		return "0:00"
	}
	total := ms / 1000
	return strconv.FormatInt(total/60, 10) + ":" + pad2(total%60)
}

func posClock(d time.Duration) string { return msToClock(d.Milliseconds()) }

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

func lineAt(lines []string, i int) string {
	if i < 0 || i >= len(lines) {
		return ""
	}
	return lines[i]
}

func entryClass(e *party.Entry) string {
	if e.State == "current" {
		return "entry current"
	}
	return "entry"
}

func boostPath(id int64) string { return "/room/requests/" + strconv.FormatInt(id, 10) + "/boost" }

func removePath(id int64) string { return "/host/requests/" + strconv.FormatInt(id, 10) + "/remove" }
