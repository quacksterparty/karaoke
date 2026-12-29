// Command quackster serves the party room: host console, guest queue and lyric
// stage, playing through one fixed Music Assistant output.
package main

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"quackster/internal/catalog"
	"quackster/internal/lyrics"
	"quackster/internal/music"
	"quackster/internal/party"
	"quackster/internal/web"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	listen := env("LISTEN_ADDR", ":8080")
	dataDir := env("DATA_DIR", "./data")

	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		fatal("data dir", err)
	}
	store, err := party.Open(filepath.Join(dataDir, "quackster.db"))
	if err != nil {
		fatal("store", err)
	}
	defer store.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg := web.Config{
		PublicURL:         env("PUBLIC_URL", "http://localhost:8080"),
		HostSecret:        os.Getenv("HOST_SECRET"),
		AllowInsecureHTTP: os.Getenv("ALLOW_INSECURE_HTTP") == "1",
	}
	backend, err := selectBackend(ctx, store)
	if err != nil {
		fatal("playback backend", err)
	}
	engine := party.NewEngine(store, backend.target)
	// The player keeps playing across a restart; adopt what it is on so the
	// stage follows it and the song's end still advances the queue. A track the
	// player is not on is paused below instead, so a crash never leaves audio
	// running unattended.
	adopted, err := engine.Restore(ctx)
	if err != nil {
		slog.Warn("adopt the attempt left playing", "err", err)
	}

	outputName := func() string {
		if backend.switcher == nil {
			return "fake player (development)"
		}
		return cmp.Or(backend.switcher.Name(), "no room output selected")
	}

	srv, err := web.New(cfg, store, engine, backend.cat, web.StaticFS())
	if err != nil {
		fatal("config", err)
	}
	if sw := backend.switcher; sw != nil {
		srv.SetOutputPicker(web.OutputPicker{
			Name:    sw.Name,
			Current: sw.PlayerID,
			List: func(ctx context.Context) ([]web.OutputOption, error) {
				players, err := sw.Players(ctx)
				if err != nil {
					return nil, err
				}
				out := make([]web.OutputOption, len(players))
				for i, p := range players {
					out[i] = web.OutputOption{ID: p.ID, Name: p.Name}
				}
				return out, nil
			},
			Select: func(ctx context.Context, playerID string) (string, error) {
				name, err := sw.Select(ctx, playerID)
				if err != nil {
					return "", err
				}
				srv.SetCatalog(sw.Catalog())
				if err := engine.SwitchOutput(ctx, roomTarget(sw)); err != nil {
					return "", err
				}
				return name, nil
			},
		})
		// A crash must not leave the room playing on its own: pause our own
		// leftover track, never an unrelated source on the fixed player. An
		// adopted attempt is meant to keep playing, so it is left alone.
		if !adopted {
			if p, err := store.Party(ctx); err == nil {
				if cur, err := store.CurrentEntry(ctx, p.ID); err == nil && cur != nil {
					if err := sw.Reconcile(ctx, cur.TrackID); err != nil {
						slog.Warn("reconcile could not pause the leftover track", "err", err)
					}
				}
			}
		}
	}
	lyricWorker := lyrics.NewWorker(lyrics.New(filepath.Join(dataDir, "lyrics")), store, 2)
	defer lyricWorker.Close()
	srv.SetLyrics(lyricWorker)
	requeueLyrics(ctx, store, lyricWorker)
	go engine.Run(ctx)

	httpSrv := &http.Server{
		Addr:              listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	go func() {
		slog.Info("quackster listening", "listen", listen, "public_url", cfg.PublicURL, "output", outputName())
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			fatal("listen", err)
		}
	}()

	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdown)
}

// backend is the one playback integration this process uses.
type backend struct {
	cat      catalog.Catalog
	target   party.Target
	switcher *music.Switcher
}

// selectBackend picks exactly one playback backend at startup: Music Assistant
// when its URL and token are present, otherwise the deterministic fake. The
// stored host choice wins over MA_PLAYER_ID, and with neither the host picks a
// player on the host page before starting a party.
func selectBackend(ctx context.Context, store *party.Store) (backend, error) {
	url, token := os.Getenv("MA_URL"), os.Getenv("MA_TOKEN")
	if url == "" || token == "" {
		return backend{cat: catalog.NewFake(), target: party.NewFakeTarget()}, nil
	}
	player := os.Getenv("MA_PLAYER_ID")
	if stored, name, ok := store.Output(ctx); ok {
		if stored != player {
			slog.Info("using the stored output instead of MA_PLAYER_ID", "output", name, "player_id", stored)
		}
		player = stored
	}
	switcher, err := music.NewSwitcher(ctx, music.Config{
		URL:      url,
		Token:    token,
		PlayerID: player,
	})
	// A browser player only exists while its tab is open, so a stored one can
	// vanish between runs. Clearing it and booting without an output keeps
	// /host reachable, which is the only place a new output can be picked.
	if errors.Is(err, music.ErrPlayerNotFound) {
		slog.Warn("stored output is gone; clear it and pick another on the host page", "err", err)
		if clearErr := store.ClearOutput(ctx); clearErr != nil {
			return backend{}, clearErr
		}
		switcher, err = music.NewSwitcher(ctx, music.Config{URL: url, Token: token})
	}
	if err != nil {
		return backend{}, err
	}
	target := roomTarget(switcher)
	if _, ok := target.(party.NoTarget); ok {
		slog.Warn("no room output selected: pick one on the host page before starting a party")
	}
	return backend{cat: switcher.Catalog(), target: target, switcher: switcher}, nil
}

// roomTarget is the switcher's bound player, or the target that refuses every
// command while no output is selected.
func roomTarget(sw *music.Switcher) party.Target {
	if t := sw.Target(); t != nil {
		return t
	}
	return party.NoTarget{}
}

// requeueLyrics retries the lookups that a restart interrupted.
func requeueLyrics(ctx context.Context, store *party.Store, worker *lyrics.Worker) {
	p, err := store.Party(ctx)
	if err != nil {
		return
	}
	queue, err := store.Queue(ctx, p.ID)
	if err != nil {
		slog.Warn("could not retry interrupted lyric lookups", "err", err)
		return
	}
	for _, e := range queue {
		if e.LyricStatus != lyrics.LookingUp || e.LyricJSON != "" || e.LyricText != "" {
			continue
		}
		worker.Enqueue(lyrics.Job{PartyID: p.ID, EntryID: e.ID, Track: lyrics.Track{
			Provider: e.Provider, ID: e.TrackID, Title: e.Title, Artist: e.Artist,
			Album: e.Album, DurationMs: e.DurationMs,
		}})
	}
}

// fatal logs the reason and exits: a process that cannot do its job must not
// pretend to run.
func fatal(msg string, err error) {
	slog.Error(msg, "err", err)
	os.Exit(1)
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
