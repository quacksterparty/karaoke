# Quackster Karaoke

Private karaoke room for one party at a time: invite-only queue, host controls,
and a full-screen lyric stage. Go owns the queue; playback is one fixed target.

Status: **milestone 3** complete — room, invite, queue, host controls, stage
and lyrics, on Music Assistant with a fixed TIDAL player. Music Assistant won
the playback spike (`docs/playback-spike.md`); the TIDAL Web SDK is not used.
A deterministic fake catalog, fake player and fixture lyrics remain for
development and tests.

## Requirements

- Go 1.27.3
- templ 0.3.1118 for regenerating templates:
  `go run github.com/a-h/templ/cmd/templ@v0.3.1118 generate ./...`
- No Node runtime in production.

Build with `CGO_ENABLED=0`: the SQLite driver (`modernc.org/sqlite`) is pure Go
and the Nix toolchain here has no gcc.

## Run

```sh
export HOST_SECRET="$(head -c 24 /dev/urandom | base64)"
export PUBLIC_URL="http://localhost:8080"   # https required off loopback
export DATA_DIR="./data"

# Music Assistant (required for real playback)
set -a; . ~/.config/quackster/ma.env; set +a   # MA_TOKEN=...
export MA_URL="https://music.peeraten.net"
export MA_PLAYER_ID="<fixed, non-grouped player id>"

CGO_ENABLED=0 go run ./cmd/quackster
```

Without the `MA_*` variables Quackster starts on the deterministic fake player,
which is useful for UI work and tests.

1. Open `/host`, sign in with `HOST_SECRET`, press **Start a party**.
2. Open `/stage` on the room display (host session required).
3. Guests scan the QR or open the invite link, pick a name, search, add songs.
4. Host controls playback, skips, removes requests, ends the party.

## Checks

```sh
CGO_ENABLED=0 go run github.com/a-h/templ/cmd/templ@v0.3.1118 generate ./...  # after .templ edits
CGO_ENABLED=0 go test ./...
CGO_ENABLED=1 CC=clang go test -race ./...   # -race needs cgo; no gcc here
CGO_ENABLED=0 go vet ./...
CGO_ENABLED=0 go build ./cmd/quackster
node --test internal/web/static/lyrics.test.js
```

## Layout

| Path | Contents |
| --- | --- |
| `cmd/quackster/` | Entry point, config from env |
| `internal/party/` | SQLite store, queue invariants, playback engine, fake player |
| `internal/catalog/` | `Catalog` interface plus the deterministic fake |
| `internal/web/` | HTTP handlers, templ pages, bundled HTMX/CSS |
| `internal/lyrics/` | dux-go lookup, normalised payloads, worker pool, fixture |
| `internal/web/static/` | `htmx.min.js` 2.0.4, `app.css`, `lyrics.js` (timing, tested), `stage.js` |
| `cmd/maspike/` | Milestone 0 spike against one Music Assistant server |

Generated `*_templ.go` files are committed so a plain `go build` needs no templ.

## Playback spike (milestone 0, done)

`docs/playback-spike.md` records the result: Music Assistant wins over the TIDAL
Web SDK, with one fixed MA player and a one-item MA queue.

```sh
MA_URL=https://ma.example MA_TOKEN=... MA_PLAYER_ID=... go run ./cmd/maspike probe
MA_URL=... MA_TOKEN=... MA_PLAYER_ID=... go run ./cmd/maspike e2e -full
```

Use a token file outside the repo (`~/.config/quackster/ma.env`) and source it;
never commit it.

## Configuration

| Variable | Meaning |
| --- | --- |
| `PUBLIC_URL` | Canonical origin for invite links, QR codes and Origin checks. Must be https unless loopback. |
| `LISTEN_ADDR` | Listen address, default `:8080`. |
| `DATA_DIR` | SQLite database and (later) the lyrics cache. Default `./data`. |
| `HOST_SECRET` | Required. Verified at `/host/login`; host sessions are separate from guest cookies. |
| `MA_URL` | Music Assistant base URL, e.g. `https://music.peeraten.net`. |
| `MA_TOKEN` | Long-lived MA token, server-side only. Never sent to a browser. |
| `MA_PLAYER_ID` | The one fixed, non-grouped player. Startup fails if it is missing, unavailable, grouped, or if no TIDAL provider is available. |
| `MA_QUEUE_ID` | Optional; defaults to the player id. |

## Behaviour worth knowing

- **One party at a time.** Starting a party creates a fresh 128-bit invite.
  Ending a party deletes its guests, queue and sessions; the invite dies with it.
- **Guest identity is the cookie.** Names are only display text; authorization
  always uses the stored guest ID.
- **Queue order:** boosted waiting songs by boost sequence, then the rest by
  enqueue order. One boost per guest per party, never refunded, never on the
  playing song. Three waiting requests per guest, no duplicate active song.
- **Playback:** one attempt at a time, identified by a play ID. Natural end and
  Skip each advance once; the loser of a race is discarded, not applied.
- **Restart:** the current request survives, its attempt is invalidated, and the
  party comes back paused. A leftover track that was still playing in MA is
  paused only if it is exactly our track; unrelated sources are left alone.
- **MA playback:** one item at a time via `option=replace`, so MA cannot reorder
  or auto-advance Quackster's queue. Repeat and autoplay are forced off at
  startup. `ended` arrives ~7 s after the audio, so the adapter predicts the end
  from its own position sample and uses `ended` as confirmation.
- **Search:** TIDAL only, server-side, results cached (bounded) so a queued track
  is always one the server itself resolved; client-supplied metadata and stream
  URLs are never trusted.
- **Lyrics** are looked up on enqueue by one shared dux-go client in a small
  worker pool, coalesced per track, cached under `DATA_DIR/lyrics`. A result is
  attached only while the entry is still looking up; a paste beats a late
  lookup. Statuses are `looking up`, `timed`, `plain only`, `not found`,
  `instrumental`, `lookup failed` — never invented timing.
- **Stage:** timed lyrics follow the playback sample (word highlight when the
  provider supplies it) and live in one continuous track that is moved by a
  transform-driven track (no CSS transition on the transform): each line change
  animates the active line's size over 300 ms while the script eases the track
  toward the centred line every frame, so the slide is interpolated rather than
  snapped; the accent fades out over 1.4 s (in over 0.32 s). A ring slot the active line has passed keeps its
  space in the flow (invisible), because removing it would shift every line
  above it in one frame; the poll clock never runs backwards on jitter. Overlapping vocal lines show as one block,
  and a countdown ring covers the intro and any known gap of 2 s or more in the
  lyric slot itself. Plain lyrics are advanced by the requester or host from
  their phone, keyed by the play attempt so a stale tap cannot move the next
  song. Reduced-motion users get a snap instead of the slide.
- **Stage furniture:** the cover with title, artist, requester and progress sits
  in the footer; the next queued song (with its cover) sits underneath the
  progress bar and the attribution/clock line. A high-contrast invite QR stays
  on screen during playback, so latecomers can join; it starts in the upper-left,
  the host drags it anywhere and resizes it from the diagonal corner handle, and
  the placement is saved (`qr_x`, `qr_y`, `qr_size`).
- **Now playing cards** on the guest room and host pages show the track's cover
  beside the title; search results show the catalogue cover too.
- **Search results** show the cover from the catalogue, alongside title, artist
  and duration.
- **Fake player:** plays silence and ends after the track's real duration so the
  queue can be rehearsed end to end without a provider. Fake tracks get fixture
  lyrics with an intro gap, a timed gap, a wrapping line, grouped vocals and an
  instrumental.

Static assets, party pages and fragments are served with `Cache-Control:
no-store`; cookies are `HttpOnly`, `Secure`, `SameSite=Lax`; unsafe requests
without a matching `Origin` are rejected; join, host login and search are rate
limited per client IP.

`Referrer-Policy` is `same-origin`, not `no-referrer`: browsers serialise
`Origin` as `null` on form posts when the referrer is suppressed, which would
make the origin check reject every form submission. Referrers never leave this
origin, and invite paths stay out of the application log.
