package lyrics

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"
)

// Sink stores a finished lookup against the queue entry it belongs to.
type Sink interface {
	AttachLyrics(ctx context.Context, partyID, entryID int64, status, payload, credit string) (bool, error)
}

// Job is one enqueued request's lookup.
type Job struct {
	PartyID int64
	EntryID int64
	Track   Track
}

func (j Job) key() string {
	if j.Track.ID != "" {
		return j.Track.Provider + "\x00" + j.Track.ID
	}
	return j.Track.Provider + "\x00" + j.Track.Title + "\x00" + j.Track.Artist
}

// Looker is what the worker needs from the provider client; tests supply a fake.
type Looker interface {
	Lookup(ctx context.Context, t Track) Payload
}

// Worker runs lookups off the request path. Lookups are coalesced per provider
// track, so two guests requesting the same song cost one provider call and both
// entries still get the result. Sink rejections (removed entry, pasted lyrics,
// ended party) are dropped.
type Worker struct {
	client Looker
	sink   Sink
	jobs   chan Job
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu    sync.Mutex
	done  map[string]string // key -> marshalled payload already fetched
	waits map[string][]Job  // key -> jobs waiting on the in-flight lookup
}

// doneLimit bounds the coalescing cache. Beyond it a lookup simply runs again.
const doneLimit = 200

func NewWorker(client Looker, sink Sink, size int) *Worker {
	ctx, cancel := context.WithCancel(context.Background())
	w := &Worker{
		client: client,
		sink:   sink,
		jobs:   make(chan Job, 32),
		ctx:    ctx,
		cancel: cancel,
		done:   map[string]string{},
		waits:  map[string][]Job{},
	}
	for i := 0; i < size; i++ {
		w.wg.Add(1)
		go w.run()
	}
	return w
}

// Enqueue never blocks the request path: a full pool marks the entries failed
// instead of stalling the room.
func (w *Worker) Enqueue(job Job) {
	key := job.key()
	w.mu.Lock()
	if payload, ok := w.done[key]; ok {
		w.mu.Unlock()
		w.attach(job, payload)
		return
	}
	if _, running := w.waits[key]; running {
		w.waits[key] = append(w.waits[key], job)
		w.mu.Unlock()
		return
	}
	w.waits[key] = []Job{job}
	w.mu.Unlock()

	select {
	case w.jobs <- job:
	case <-w.ctx.Done():
	default:
		slog.Warn("lyrics: pool full, giving up", "track", job.Track.Title)
		w.finish(key, Payload{Status: LookupFailed})
	}
}

// finish records a result and attaches it to every job waiting on that key.
// Only definitive answers are kept: a timeout or a full pool must not pin
// "lookup failed" on that song for the rest of the process.
func (w *Worker) finish(key string, p Payload) {
	payload := mustJSON(p)
	w.mu.Lock()
	jobs := w.waits[key]
	delete(w.waits, key)
	if p.Status != LookupFailed && len(w.done) < doneLimit {
		w.done[key] = payload
	}
	w.mu.Unlock()
	for _, job := range jobs {
		w.attach(job, payload)
	}
}

func (w *Worker) run() {
	defer w.wg.Done()
	for {
		select {
		case <-w.ctx.Done():
			return
		case job := <-w.jobs:
			lookupCtx, cancel := context.WithTimeout(w.ctx, 25*time.Second)
			payload := w.client.Lookup(lookupCtx, job.Track)
			cancel()
			w.finish(job.key(), payload)
		}
	}
}

func (w *Worker) attach(job Job, payload string) {
	var p Payload
	_ = json.Unmarshal([]byte(payload), &p)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	attached, err := w.sink.AttachLyrics(ctx, job.PartyID, job.EntryID, p.Status, payload, p.Credit)
	if err != nil {
		slog.Error("lyrics: attach failed", "track", job.Track.Title, "entry_id", job.EntryID, "err", err)
		return
	}
	if !attached {
		slog.Debug("lyrics: result dropped", "track", job.Track.Title, "entry_id", job.EntryID)
	}
}

func (w *Worker) Close() {
	w.cancel()
	w.wg.Wait()
}

func mustJSON(p Payload) string {
	data, err := json.Marshal(p)
	if err != nil {
		return `{"status":"lookup_failed"}`
	}
	return string(data)
}
