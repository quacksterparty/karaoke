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
	client, target, switcher, err := selectBackend(ctx, store)
	if err != nil {
		log.Fatalf("playback backend: %v", err)
	}
	engine := party.NewEngine(store, target)

	outputName := func() string {
		if switcher == nil {
			return "fake player (development)"
		}
		return switcher.Name()
	}
	cfg.OutputName = outputName
	var srv *web.Server
	if switcher != nil {
		cfg.Outputs = func(ctx context.Context) ([]web.OutputOption, error) {
			players, err := switcher.Players(ctx)
			if err != nil {
				return nil, err
			}
			out := make([]web.OutputOption, len(players))
			for i, p := range players {
				out[i] = web.OutputOption{ID: p.ID, Name: p.Name}
			}
			return out, nil
		}
		cfg.SelectOutput = func(ctx context.Context, playerID string) (string, error) {
			name, err := switcher.Select(ctx, playerID)
			if err != nil {
				return "", err
			}
			engine.SetTarget(switcher.Target())
			srv.SetCatalog(switcher.Catalog())
			return name, nil
		}
		// A crash must not leave the room playing on its own: pause our own
		// leftover track, never an unrelated source on the fixed player.
		if p, err := store.Party(ctx); err == nil {
			if cur, err := store.CurrentEntry(ctx, p.ID); err == nil && cur != nil {
				if err := switcher.Reconcile(ctx, cur.TrackID); err != nil {
					log.Printf("reconcile: %v", err)
				}
			}
		}
	}

	srv, err = web.New(cfg, store, engine, client, web.StaticFS())
	if err != nil {
		log.Fatalf("config: %v", err)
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

// selectBackend picks exactly one playback target at startup: Music Assistant
// when its settings are present, otherwise the deterministic fake. The stored
// host choice of player wins over MA_PLAYER_ID, which stays the default.
func selectBackend(ctx context.Context, store *party.Store) (catalog.Catalog, party.Target, *music.Switcher, error) {
	url, token, player := os.Getenv("MA_URL"), os.Getenv("MA_TOKEN"), os.Getenv("MA_PLAYER_ID")
	if url == "" && token == "" && player == "" {
		return catalog.NewFake(), party.NewFakeTarget(), nil, nil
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
		return nil, nil, nil, err
	}
	return switcher.Catalog(), switcher.Target(), switcher, nil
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
