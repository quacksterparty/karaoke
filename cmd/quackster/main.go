package main

import (
	"context"
	"errors"
	"log"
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
	listen := env("LISTEN_ADDR", ":8080")
	dataDir := env("DATA_DIR", "./data")

	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		log.Fatalf("data dir: %v", err)
	}
	store, err := party.Open(filepath.Join(dataDir, "quackster.db"))
	if err != nil {
		log.Fatalf("store: %v", err)
	}
	defer store.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg := web.Config{
		PublicURL:  env("PUBLIC_URL", "http://localhost:8080"),
		HostSecret: os.Getenv("HOST_SECRET"),
	}
	b, err := selectBackend(ctx, store)
	if err != nil {
		log.Fatalf("playback backend: %v", err)
	}
	engine := party.NewEngine(store, b.target)

	outputName := func() string {
		if b.switcher == nil {
			return "fake player (development)"
		}
		return b.switcher.Name()
	}

	srv, err := web.New(cfg, store, engine, b.cat, web.StaticFS())
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	if sw := b.switcher; sw != nil {
		srv.SetOutputPicker(web.OutputPicker{
			Name: sw.Name,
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
				engine.SetTarget(sw.Target())
				srv.SetCatalog(sw.Catalog())
				return name, nil
			},
		})
		// A crash must not leave the room playing on its own: pause our own
		// leftover track, never an unrelated source on the fixed player.
		if p, err := store.Party(ctx); err == nil {
			if cur, err := store.CurrentEntry(ctx, p.ID); err == nil && cur != nil {
				if err := sw.Reconcile(ctx, cur.TrackID); err != nil {
					log.Printf("reconcile: %v", err)
				}
			}
		}
	}
	lyricWorker := lyrics.NewWorker(lyrics.New(filepath.Join(dataDir, "lyrics")), store, 2)
	defer lyricWorker.Close()
	srv.SetLyrics(lyricWorker)
	requeueCurrentLyrics(ctx, store, lyricWorker)
	go engine.Run(ctx)

	httpSrv := &http.Server{
		Addr:              listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	go func() {
		log.Printf("quackster listening on %s for %s, output: %s", listen, cfg.PublicURL, outputName())
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("listen: %v", err)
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

// selectBackend picks exactly one playback target at startup: Music Assistant
// when its settings are present, otherwise the deterministic fake. The stored
// host choice of player wins over MA_PLAYER_ID, which stays the default.
func selectBackend(ctx context.Context, store *party.Store) (backend, error) {
	url, token, player := os.Getenv("MA_URL"), os.Getenv("MA_TOKEN"), os.Getenv("MA_PLAYER_ID")
	if url == "" && token == "" && player == "" {
		return backend{cat: catalog.NewFake(), target: party.NewFakeTarget()}, nil
	}
	if stored, name, ok := store.Output(ctx); ok {
		if stored != player {
			log.Printf("using stored output %q (%s) instead of MA_PLAYER_ID", name, stored)
		}
		player = stored
	}
	switcher, err := music.NewSwitcher(ctx, music.Config{
		URL:      url,
		Token:    token,
		PlayerID: player,
		QueueID:  os.Getenv("MA_QUEUE_ID"),
	})
	if err != nil {
		return backend{}, err
	}
	return backend{cat: switcher.Catalog(), target: switcher.Target(), switcher: switcher}, nil
}

// requeueCurrentLyrics retries a lookup that a restart interrupted.
func requeueCurrentLyrics(ctx context.Context, store *party.Store, worker *lyrics.Worker) {
	p, err := store.Party(ctx)
	if err != nil {
		return
	}
	cur, err := store.CurrentEntry(ctx, p.ID)
	if err != nil || cur == nil || cur.LyricStatus != lyrics.LookingUp || cur.LyricJSON != "" || cur.LyricText != "" {
		return
	}
	worker.Enqueue(lyrics.Job{PartyID: p.ID, EntryID: cur.ID, Track: lyrics.Track{
		Provider: cur.Provider, ID: cur.TrackID, Title: cur.Title, Artist: cur.Artist,
		Album: cur.Album, DurationMs: cur.DurationMs,
	}})
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
