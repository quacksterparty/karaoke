// Command maspike exercises one Music Assistant server and one fixed player so
// milestone 0 can be judged on evidence instead of a stream of guesses.
//
//	MA_URL=https://ma.example MA_TOKEN=... MA_PLAYER_ID=... go run ./cmd/maspike probe
//
// Subcommands: probe, settings, search, play, state, pause, resume, stop, skip,
// seek, clear, watch, e2e.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

type client struct {
	base  string
	token string
	hc    *http.Client
}

func newClient() (*client, error) {
	base := strings.TrimRight(os.Getenv("MA_URL"), "/")
	token := os.Getenv("MA_TOKEN")
	if base == "" || token == "" {
		return nil, errors.New("MA_URL and MA_TOKEN must be set")
	}
	return &client{base: base, token: token, hc: &http.Client{Timeout: 30 * time.Second}}, nil
}

func (c *client) call(ctx context.Context, command string, args map[string]any, out any) error {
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
		return fmt.Errorf("%s: %w", command, err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s: %s", command, res.Status, strings.TrimSpace(string(data)))
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%s: decode: %w", command, err)
	}
	return nil
}

type artist struct {
	Name string `json:"name"`
}

type track struct {
	ItemID     string   `json:"item_id"`
	Provider   string   `json:"provider"`
	Name       string   `json:"name"`
	URI        string   `json:"uri"`
	Duration   int      `json:"duration"`
	IsPlayable bool     `json:"is_playable"`
	Artists    []artist `json:"artists"`
}

type searchResults struct {
	Tracks []track `json:"tracks"`
}

type queueItem struct {
	QueueItemID string `json:"queue_item_id"`
	Name        string `json:"name"`
	Duration    int    `json:"duration"`
	Index       *int   `json:"index"`
	MediaItem   *struct {
		URI  string `json:"uri"`
		Name string `json:"name"`
	} `json:"media_item"`
}

type playerQueue struct {
	QueueID         string     `json:"queue_id"`
	DisplayName     string     `json:"display_name"`
	Available       bool       `json:"available"`
	Active          bool       `json:"active"`
	State           string     `json:"state"`
	Ended           bool       `json:"ended"`
	ElapsedTime     float64    `json:"elapsed_time"`
	ElapsedUpdated  float64    `json:"elapsed_time_last_updated"`
	CurrentIndex    *int       `json:"current_index"`
	Items           int        `json:"items"`
	RepeatMode      string     `json:"repeat_mode"`
	AutoplayEnabled bool       `json:"autoplay_enabled"`
	ShuffleEnabled  bool       `json:"shuffle_enabled"`
	CurrentItem     *queueItem `json:"current_item"`
	NextItem        *queueItem `json:"next_item"`
}

func (q *playerQueue) summary() string {
	cur, next := "-", "-"
	if q.CurrentItem != nil {
		cur = q.CurrentItem.Name
		if q.CurrentItem.MediaItem != nil && q.CurrentItem.MediaItem.URI != "" {
			cur += " " + q.CurrentItem.MediaItem.URI
		}
	}
	if q.NextItem != nil {
		next = q.NextItem.Name
	}
	idx := "-"
	if q.CurrentIndex != nil {
		idx = strconv.Itoa(*q.CurrentIndex)
	}
	return fmt.Sprintf("state=%s ended=%v elapsed=%.1fs idx=%s items=%d cur=%q next=%q repeat=%s autoplay=%v shuffle=%v available=%v active=%v",
		q.State, q.Ended, q.ElapsedTime, idx, q.Items, cur, next, q.RepeatMode, q.AutoplayEnabled, q.ShuffleEnabled, q.Available, q.Active)
}

type player struct {
	PlayerID      string   `json:"player_id"`
	DisplayName   string   `json:"display_name"`
	Name          string   `json:"name"`
	Provider      string   `json:"provider"`
	Type          string   `json:"type"`
	State         string   `json:"state"`
	PlaybackState string   `json:"playback_state"`
	ActiveSource  string   `json:"active_source"`
	Available     bool     `json:"available"`
	Enabled       bool     `json:"enabled"`
	GroupMembers  []string `json:"group_members"`
}

type provider struct {
	InstanceID string `json:"instance_id"`
	Domain     string `json:"domain"`
	Name       string `json:"name"`
	Available  bool   `json:"available"`
}

type env struct {
	c        *client
	playerID string
	queueID  string
	tidalID  string
}

func load(ctx context.Context) (*env, error) {
	c, err := newClient()
	if err != nil {
		return nil, err
	}
	playerID := os.Getenv("MA_PLAYER_ID")
	if playerID == "" {
		return nil, errors.New("MA_PLAYER_ID must be set to the dedicated player id")
	}
	queueID := os.Getenv("MA_QUEUE_ID")
	if queueID == "" {
		queueID = playerID
	}
	var players []player
	if err := c.call(ctx, "players/all", nil, &players); err != nil {
		return nil, err
	}
	var found *player
	for i := range players {
		if players[i].PlayerID == playerID {
			found = &players[i]
		}
	}
	if found == nil {
		ids := make([]string, 0, len(players))
		for _, p := range players {
			ids = append(ids, p.PlayerID+" ("+firstNonEmpty(p.DisplayName, p.Name)+")")
		}
		return nil, fmt.Errorf("player %q not found; available: %s", playerID, strings.Join(ids, ", "))
	}
	var provs []provider
	if err := c.call(ctx, "providers", nil, &provs); err != nil {
		return nil, err
	}
	e := &env{c: c, playerID: playerID, queueID: queueID}
	for _, p := range provs {
		if strings.EqualFold(p.Domain, "tidal") && p.Available {
			e.tidalID = p.InstanceID
		}
	}
	return e, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func (e *env) queue(ctx context.Context) (*playerQueue, error) {
	var q playerQueue
	if err := e.c.call(ctx, "player_queues/get", map[string]any{"queue_id": e.queueID}, &q); err != nil {
		return nil, err
	}
	return &q, nil
}

func (e *env) settings(ctx context.Context) error {
	if err := e.c.call(ctx, "player_queues/repeat", map[string]any{"queue_id": e.queueID, "repeat_mode": "off"}, nil); err != nil {
		return err
	}
	if err := e.c.call(ctx, "player_queues/autoplay", map[string]any{"queue_id": e.queueID, "autoplay_enabled": false}, nil); err != nil {
		return err
	}
	return e.c.call(ctx, "player_queues/shuffle", map[string]any{"queue_id": e.queueID, "shuffle_enabled": false}, nil)
}

func (e *env) search(ctx context.Context, q string, limit int) ([]track, error) {
	if e.tidalID == "" {
		return nil, errors.New("no available TIDAL provider found on this server")
	}
	var res searchResults
	err := e.c.call(ctx, "music/search", map[string]any{
		"search_query": q,
		"media_types":  []string{"track"},
		"limit":        limit,
		"providers":    []string{e.tidalID},
	}, &res)
	return res.Tracks, err
}

func main() {
	ctx := context.Background()
	if len(os.Args) < 2 {
		usage()
	}
	cmd := os.Args[1]
	rest := os.Args[2:]

	e, err := load(ctx)
	if err != nil {
		fatal(err)
	}
	switch cmd {
	case "probe":
		err = cmdProbe(ctx, e)
	case "settings":
		err = e.settings(ctx)
	case "search":
		err = cmdSearch(ctx, e, rest)
	case "play":
		err = cmdPlay(ctx, e, rest)
	case "state":
		q, qerr := e.queue(ctx)
		if qerr != nil {
			err = qerr
			break
		}
		fmt.Println(q.summary())
	case "pause", "resume", "stop", "skip", "clear":
		command := "player_queues/" + cmd
		if cmd == "clear" {
			command = "player_queues/clear"
		}
		err = e.c.call(ctx, command, map[string]any{"queue_id": e.queueID}, nil)
	case "seek":
		if len(rest) < 1 {
			fatal(errors.New("seek needs seconds"))
		}
		sec, perr := strconv.Atoi(rest[0])
		if perr != nil {
			fatal(perr)
		}
		err = e.c.call(ctx, "player_queues/seek", map[string]any{"queue_id": e.queueID, "position": sec}, nil)
	case "watch":
		err = cmdWatch(ctx, e, rest)
	case "e2e":
		err = cmdE2E(ctx, e, rest)
	case "help", "-h", "--help":
		usage()
	default:
		fatal(fmt.Errorf("unknown subcommand %q", cmd))
	}
	if err != nil {
		fatal(err)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `maspike - Music Assistant playback spike

env: MA_URL, MA_TOKEN, MA_PLAYER_ID, optional MA_QUEUE_ID (defaults to player id)

  probe                 players, queue settings, TIDAL provider, quick search
  settings              force repeat off, autoplay off, shuffle off on the queue
  search <query>        TIDAL-only track search, prints stable provider URIs
  play <uri>            replace the queue with one item and play it
  state                 one-line queue snapshot
  pause|resume|stop|skip|clear
  seek <seconds>
  watch [seconds]       sample the queue once a second, print transitions
  e2e                   scripted pause/resume/seek/natural-end check on one track
`)
	os.Exit(2)
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}

func cmdProbe(ctx context.Context, e *env) error {
	var me map[string]any
	if err := e.c.call(ctx, "auth/me", nil, &me); err == nil {
		fmt.Printf("user: %v (role %v)\n", me["username"], me["role"])
	} else {
		fmt.Println("auth/me:", err)
	}
	var players []player
	if err := e.c.call(ctx, "players/all", nil, &players); err != nil {
		return err
	}
	for _, p := range players {
		if p.PlayerID != e.playerID {
			continue
		}
		fmt.Printf("player: %s | %s | provider=%s type=%s available=%v enabled=%v state=%s source=%q groups=%v\n",
			p.PlayerID, firstNonEmpty(p.DisplayName, p.Name), p.Provider, p.Type, p.Available, p.Enabled,
			firstNonEmpty(p.PlaybackState, p.State), p.ActiveSource, p.GroupMembers)
		if !p.Available {
			fmt.Println("WARNING: player is not available; open/unlock the target before testing")
		}
		if len(p.GroupMembers) > 0 {
			fmt.Println("WARNING: player is grouped; the spike requires a non-grouped target")
		}
	}
	q, err := e.queue(ctx)
	if err != nil {
		return err
	}
	fmt.Println("queue:", q.summary())
	if q.RepeatMode != "off" || q.AutoplayEnabled || q.ShuffleEnabled {
		fmt.Println("WARNING: queue settings are not neutral; run: maspike settings")
	}
	var provs []provider
	if err := e.c.call(ctx, "providers", nil, &provs); err != nil {
		return err
	}
	for _, p := range provs {
		if strings.EqualFold(p.Domain, "tidal") {
			fmt.Printf("tidal provider: %s available=%v\n", p.InstanceID, p.Available)
		}
	}
	if e.tidalID == "" {
		fmt.Println("WARNING: no available TIDAL provider")
		return nil
	}
	tracks, err := e.search(ctx, "bohemian rhapsody", 3)
	if err != nil {
		return err
	}
	if len(tracks) == 0 {
		fmt.Println("WARNING: TIDAL search returned no tracks")
	}
	for _, t := range tracks {
		fmt.Printf("search hit: %s | %s | %ds | %s | playable=%v\n", t.Name, artistNames(t.Artists), t.Duration, t.URI, t.IsPlayable)
	}
	return nil
}

func artistNames(as []artist) string {
	names := make([]string, 0, len(as))
	for _, a := range as {
		names = append(names, a.Name)
	}
	return strings.Join(names, ", ")
}

func cmdSearch(ctx context.Context, e *env, args []string) error {
	if len(args) < 1 {
		fatal(errors.New("search needs a query"))
	}
	query := strings.Join(args, " ")
	tracks, err := e.search(ctx, query, 10)
	if err != nil {
		return err
	}
	if len(tracks) == 0 {
		fmt.Println("no TIDAL tracks for:", query)
		return nil
	}
	sort.SliceStable(tracks, func(i, j int) bool { return tracks[i].Duration < tracks[j].Duration })
	for _, t := range tracks {
		fmt.Printf("%-40s %-28s %4ds  %s\n", truncate(t.Name, 40), truncate(artistNames(t.Artists), 28), t.Duration, t.URI)
	}
	return nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

func cmdPlay(ctx context.Context, e *env, args []string) error {
	if len(args) < 1 {
		fatal(errors.New("play needs a track URI"))
	}
	if !strings.Contains(args[0], "://") {
		return errors.New("play needs a provider URI, not a title")
	}
	if err := e.c.call(ctx, "player_queues/play_media", map[string]any{
		"queue_id": e.queueID,
		"media":    []string{args[0]},
		"option":   "replace",
	}, nil); err != nil {
		return err
	}
	time.Sleep(2 * time.Second)
	q, err := e.queue(ctx)
	if err != nil {
		return err
	}
	fmt.Println(q.summary())
	return nil
}

func cmdWatch(ctx context.Context, e *env, args []string) error {
	secs := 120
	if len(args) > 0 {
		n, err := strconv.Atoi(args[0])
		if err != nil {
			return err
		}
		secs = n
	}
	deadline := time.Now().Add(time.Duration(secs) * time.Second)
	prev := ""
	var lastElapsed float64
	var lastAt time.Time
	for time.Now().Before(deadline) {
		q, err := e.queue(ctx)
		if err != nil {
			return err
		}
		if q.summary() != prev {
			rate := 0.0
			if !lastAt.IsZero() {
				rate = (q.ElapsedTime - lastElapsed) / time.Since(lastAt).Seconds()
			}
			fmt.Printf("%s  %s  (elapsed rate %.2fx)\n", time.Now().Format("15:04:05"), q.summary(), rate)
			prev = q.summary()
			lastElapsed, lastAt = q.ElapsedTime, time.Now()
		}
		time.Sleep(time.Second)
	}
	q, err := e.queue(ctx)
	if err != nil {
		return err
	}
	fmt.Println("final:", q.summary())
	return nil
}

type check struct {
	name string
	ok   bool
	note string
}

func cmdE2E(ctx context.Context, e *env, args []string) error {
	fs := flag.NewFlagSet("e2e", flag.ExitOnError)
	query := fs.String("track", "song 2 blur", "TIDAL search used to pick the test track")
	lead := fs.Int("lead", 8, "seconds of playback before pausing")
	tail := fs.Int("tail", 12, "seek this many seconds before the track end (0 for a genuine full-track end)")
	full := fs.Bool("full", false, "play the whole track to its natural end (implies -tail 0)")
	timeout := fs.Duration("timeout", 4*time.Minute, "overall timeout")
	_ = fs.Parse(args)

	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	var checks []check
	add := func(name string, ok bool, note string) {
		checks = append(checks, check{name, ok, note})
		fmt.Printf("[%s] %s%s\n", map[bool]string{true: "PASS", false: "FAIL"}[ok], name, func() string {
			if note == "" {
				return ""
			}
			return " — " + note
		}())
	}

	if err := e.settings(ctx); err != nil {
		return err
	}
	q, err := e.queue(ctx)
	if err != nil {
		return err
	}
	add("queue settings neutral", q.RepeatMode == "off" && !q.AutoplayEnabled && !q.ShuffleEnabled,
		fmt.Sprintf("repeat=%s autoplay=%v shuffle=%v", q.RepeatMode, q.AutoplayEnabled, q.ShuffleEnabled))

	tracks, err := e.search(ctx, *query, 5)
	if err != nil {
		return err
	}
	if len(tracks) == 0 {
		return fmt.Errorf("no TIDAL track for %q", *query)
	}
	t := tracks[0]
	add("track resolved by provider URI", strings.Contains(t.URI, "://"), t.Name+" "+t.URI)

	if err := e.c.call(ctx, "player_queues/play_media", map[string]any{
		"queue_id": e.queueID,
		"media":    []string{t.URI},
		"option":   "replace",
	}, nil); err != nil {
		return err
	}

	q, err = waitFor(ctx, e, 30*time.Second, func(q *playerQueue) bool { return q.State == "playing" })
	if err != nil {
		add("playback starts", false, err.Error())
		return report(checks)
	}
	add("playback starts", true, "queue reports playing")
	add("queue holds only the requested item", q.Items == 1, fmt.Sprintf("items=%d", q.Items))
	startURI := currentURI(q)
	add("current item is the requested track", startURI == t.URI, startURI)

	before, err := e.queue(ctx)
	if err != nil {
		return err
	}
	time.Sleep(5 * time.Second)
	after, err := e.queue(ctx)
	if err != nil {
		return err
	}
	delta := after.ElapsedTime - before.ElapsedTime
	add("position advances in real time", delta > 3.5 && delta < 6.5, fmt.Sprintf("+%.1fs over 5s", delta))

	time.Sleep(time.Duration(*lead) * time.Second)
	if err := e.c.call(ctx, "player_queues/pause", map[string]any{"queue_id": e.queueID}, nil); err != nil {
		return err
	}
	// MA's sendspin player reports a paused queue as idle; the discriminator
	// against a natural end is the ended flag, and against stop it is the
	// parked position (resume_pos) plus our own knowledge of the command sent.
	paused, err := waitFor(ctx, e, 10*time.Second, func(q *playerQueue) bool { return q.State != "playing" })
	if err != nil {
		add("pause stops playback", false, err.Error())
	} else {
		add("pause stops playback", true, paused.summary())
		add("pause is not reported as ended", !paused.Ended, "state="+paused.State+" ended="+strconv.FormatBool(paused.Ended))
		frozen := paused.ElapsedTime
		time.Sleep(3 * time.Second)
		again, err := e.queue(ctx)
		if err != nil {
			return err
		}
		add("position frozen while paused", again.ElapsedTime-frozen < 0.6,
			fmt.Sprintf("%.1fs drift over 3s", again.ElapsedTime-frozen))
	}

	if err := e.c.call(ctx, "player_queues/resume", map[string]any{"queue_id": e.queueID}, nil); err != nil {
		return err
	}
	if _, err := waitFor(ctx, e, 15*time.Second, func(q *playerQueue) bool { return q.State == "playing" }); err != nil {
		add("resume", false, err.Error())
	} else {
		add("resume", true, "")
	}

	seekAt := time.Now()
	// Stop mid-track must not be mistaken for a natural end.
	if err := e.c.call(ctx, "player_queues/stop", map[string]any{"queue_id": e.queueID}, nil); err != nil {
		return err
	}
	stopped, err := waitFor(ctx, e, 15*time.Second, func(q *playerQueue) bool { return q.State != "playing" })
	if err != nil {
		add("stop mid-track", false, err.Error())
	} else {
		add("stop mid-track is not reported as ended", !stopped.Ended, "state="+stopped.State+" ended="+strconv.FormatBool(stopped.Ended))
	}
	if err := e.c.call(ctx, "player_queues/play_media", map[string]any{
		"queue_id": e.queueID, "media": []string{t.URI}, "option": "replace",
	}, nil); err != nil {
		return err
	}
	if _, err := waitFor(ctx, e, 30*time.Second, func(q *playerQueue) bool { return q.State == "playing" }); err != nil {
		add("replay after stop starts", false, err.Error())
		return report(checks)
	}

	if *full {
		*tail = 0
	}
	if *tail > 0 && t.Duration > *tail+5 {
		seekTo := t.Duration - *tail
		if err := e.c.call(ctx, "player_queues/seek", map[string]any{"queue_id": e.queueID, "position": seekTo}, nil); err != nil {
			return err
		}
		add("seek accepted", true, fmt.Sprintf("%ds of %ds", seekTo, t.Duration))
	}

	endWait := time.Duration(*tail+90) * time.Second
	if *full {
		endWait = time.Duration(t.Duration+90) * time.Second
	}
	ended, err := waitFor(ctx, e, endWait, func(q *playerQueue) bool { return q.Ended })
	if err != nil {
		add("natural end observed (ended flag)", false, err.Error())
		return report(checks)
	}
	latency := time.Since(seekAt).Seconds()
	if *full {
		latency -= float64(t.Duration)
	} else {
		latency -= float64(*tail)
	}
	add("natural end observed (ended flag)", ended.Ended,
		fmt.Sprintf("%.0fs after the end of the audio (detection lag)", latency))
	add("no auto-advance or radio after end", ended.NextItem == nil && ended.Items == 1 && currentURI(ended) == t.URI,
		ended.summary())

	// Repeated songs stay distinguishable: play the same URI twice and compare queue item ids.
	if err := e.c.call(ctx, "player_queues/play_media", map[string]any{
		"queue_id": e.queueID, "media": []string{t.URI}, "option": "replace",
	}, nil); err != nil {
		return err
	}
	first, err := waitFor(ctx, e, 20*time.Second, func(q *playerQueue) bool { return q.CurrentItem != nil })
	if err != nil {
		return report(checks)
	}
	id1 := first.CurrentItem.QueueItemID
	if err := e.c.call(ctx, "player_queues/stop", map[string]any{"queue_id": e.queueID}, nil); err != nil {
		return err
	}
	if err := e.c.call(ctx, "player_queues/play_media", map[string]any{
		"queue_id": e.queueID, "media": []string{t.URI}, "option": "replace",
	}, nil); err != nil {
		return err
	}
	second, err := waitFor(ctx, e, 20*time.Second, func(q *playerQueue) bool { return q.CurrentItem != nil })
	if err != nil {
		return report(checks)
	}
	id2 := second.CurrentItem.QueueItemID
	add("repeated song has a stable distinct queue item", id1 != "" && id2 != "" && id1 != id2,
		id1+" -> "+id2)

	_ = e.c.call(ctx, "player_queues/stop", map[string]any{"queue_id": e.queueID}, nil)
	return report(checks)
}

func currentURI(q *playerQueue) string {
	if q.CurrentItem == nil || q.CurrentItem.MediaItem == nil {
		return ""
	}
	return q.CurrentItem.MediaItem.URI
}

func waitFor(ctx context.Context, e *env, d time.Duration, pred func(*playerQueue) bool) (*playerQueue, error) {
	deadline := time.Now().Add(d)
	for {
		q, err := e.queue(ctx)
		if err != nil {
			return nil, err
		}
		if pred(q) {
			return q, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("timed out after %s: last %s", d, q.summary())
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func report(checks []check) error {
	pass, fail := 0, 0
	for _, c := range checks {
		if c.ok {
			pass++
		} else {
			fail++
		}
	}
	fmt.Printf("\n%d passed, %d failed\n", pass, fail)
	if fail > 0 {
		os.Exit(1)
	}
	return nil
}
