# Quackster Karaoke

Private karaoke room for one party at a time: invite-only queue, host controls,
and a full-screen lyric stage. Go owns the queue; playback is one fixed target.

Status: **milestone 3** complete — room, invite, queue, host controls, stage
and lyrics, on Music Assistant with a fixed TIDAL player. Music Assistant won
the playback spike (`docs/playback-spike.md`); the TIDAL Web SDK is not used.
A deterministic fake catalog, fake player and fixture lyrics remain for
development and tests.

## Requirements

- Nix with flakes. `flake.lock` pins the Go 1.27 toolchain, sqlc 1.31.1,
  tygo, golangci-lint, node and just, so there is nothing else to install:
  `nix develop`, or `direnv allow` once.
- No Node runtime in production.

Build with `CGO_ENABLED=0`: the SQLite driver (`modernc.org/sqlite`) is pure Go
and this toolchain has no gcc.

The Svelte 5 frontend in `frontend/` is compiled by Vite and embedded in the Go
binary, so `just build` runs `npm ci`, the Vite build and then `go build`: a
build machine needs Node, a deployed binary does not. A plain `go build` still
works; without a frontend build the page routes answer 503 instead of serving
an empty shell.

## Run

From the Nix devshell, build the binary with its frontend before starting it:

```sh
just build
export HOST_SECRET="$(head -c 24 /dev/urandom | base64)"
export PUBLIC_URL="http://localhost:8080"   # https required off loopback
export DATA_DIR="./data"

# Music Assistant (required for real playback). MA_PLAYER_ID is optional: the
# player you pick on /host is stored and reused, and startup fails only if a
# selected player is unavailable, grouped, or no TIDAL provider exists. A
# player that no longer exists (a browser tab that was closed) is dropped at
# startup with a warning, so /host can hand you the picker again.
set -a; . ~/.config/quackster/ma.env; set +a   # MA_TOKEN=...
export MA_URL="https://music.peeraten.net"

./quackster
```

Without `MA_URL` and `MA_TOKEN` Quackster starts on the deterministic fake
player, which is useful for UI work and tests.

`just dev` builds the frontend once, rebuilds Go on source and asset edits,
and sources `~/.config/quackster/ma.env`, sets `MA_URL` to
`https://music.peeraten.net` and defaults `HOST_SECRET` to `dev` (loopback
only). Run `just frontend-build` after a frontend change so the embedded bundle
is current. Nothing in the repo reads that file — it is sourced into the
server's environment and never printed.

1. Open `/host`, sign in with `HOST_SECRET`. Before any party exists, **Room
   output** lists the usable players; press **Use** to bind one (needs a party
   to be ended first to change it later).
2. Press **Start a party** — it refuses until an output is selected.
3. Open `/stage` on the room display (host session required).
4. Guests scan the QR or open the invite link, pick a name, search, add songs.
5. Host controls playback, skips, removes requests, ends the party.

## Checks

Run the checks from the devshell. GitHub CI runs `just ci` and then the Chromium regression.

```sh
nix develop        # go, sqlc, tygo, golangci-lint, node, just, treefmt
just ci            # regenerate, format-check, lint, vet, test, frontend, build
just gen           # sqlc generate && tygo generate after a .sql or api DTO edit
just fmt           # treefmt: gofmt, nixfmt, statix, deadnix

just build         # vite build, then the Go binary with the app embedded
just frontend-check # svelte-check + strict tsc, then vitest

nix fmt            # the same formatter, without entering the shell
nix flake check    # the formatter in --fail-on-change mode
```

`just gen-check` regenerates and then fails when the committed output moved, so
a `queries/*.sql` or api DTO edit that never got regenerated cannot land.

Outside Nix, the versions above also run as
`go run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1 generate`; config is
`sqlc.yaml`, queries are in `internal/party/queries/`.

The Go tests fail on a leaked goroutine (`go.uber.org/goleak` in each package's
`TestMain`), so anything that starts a loop must close it when the test ends.

For the host/guest browser regression, run `just build`, then
`npm --prefix frontend exec -- playwright install chromium` and `just browser`.
On NixOS with Chromium already installed, use
`PLAYWRIGHT_CHROMIUM_EXECUTABLE="$(command -v chromium)" just browser` instead
of downloading it. The test starts its own fake-backed server on
`127.0.0.1:38094` with a temporary database; it never uses Music Assistant.

## Frontend

The browser UI is Svelte 5 with strict TypeScript (`frontend/`), built by Vite
and embedded in the Go binary. Go serves one shell at the canonical routes
(`/join/{invite}`, `/room`, `/host`, `/stage`) and its hashed assets under
`/assets/`; a route guard keeps its HTTP status (404 bad invite, 403 without
the role) and the API decides what a browser may do.

- Browser calls live under `/api/v1` and answer a stable `{ code, message }` on
  failure. `internal/web/api/types.go` is the wire contract, including the
  `/api/v1/events` push event; `just gen` regenerates
  `frontend/src/lib/api-types.ts` and `frontend/src/lib/lyric-types.ts`, and
  `just gen-check` fails when the result is stale. Add endpoints and DTOs
  there, never a second handwritten interface.
- No OpenAPI: the Tygo pipeline already covers these payloads, and the HTTP
  contract is pinned by Go tests against the real handlers.
- Check a changed component with the pinned autofixer:
  `npx @sveltejs/mcp@0.1.31 svelte-autofixer frontend/src/room/Room.svelte --svelte-version 5.60.2`.

## Layout

| Path                      | Contents                                                                                                                                                                                |
| ------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `cmd/quackster/`          | Entry point, config from env                                                                                                                                                            |
| `internal/party/`         | SQLite store, queue invariants, playback engine, fake player                                                                                                                            |
| `internal/party/queries/` | Hand-written SQL; sqlc generates `internal/party/partydb/` from it                                                                                                                      |
| `internal/catalog/`       | `Catalog` interface plus the deterministic fake                                                                                                                                         |
| `internal/web/`           | HTTP handlers, page shells and the versioned API                                                                                                                                        |
| `internal/web/api/`       | `/api/v1` wire DTOs; tygo generates `frontend/src/lib/api-types.ts` from them                                                                                                            |
| `internal/web/appstatic/` | Vite build output embedded by Go; git-ignored except the committed `.gitkeep`                                                                                                            |
| `frontend/`               | Svelte 5 + Vite source, strict TypeScript over app and tests                                                                                                                            |
| `internal/lyrics/`        | dux-go lookup, normalised payloads, worker pool, fixture                                                                                                                                |
| `internal/web/static/`    | Fonts and the duck logo; UI styles live with their Svelte components                                                                                                                    |

Generated `frontend/src/lib/*-types.ts` and `internal/party/partydb/` files are
committed so a plain `go build` needs neither tygo nor sqlc.

## Playback spike (milestone 0, done)

`docs/playback-spike.md` records the result: Music Assistant wins over the TIDAL
Web SDK, with one fixed MA player and a one-item MA queue. The `cmd/maspike`
spike CLI that produced that evidence was removed once the app's own client
replaced it.

Use a token file outside the repo (`~/.config/quackster/ma.env`) and source it;
never commit it.

## Configuration

| Variable       | Meaning                                                                                                                     |
| -------------- | --------------------------------------------------------------------------------------------------------------------------- |
| `PUBLIC_URL`   | Canonical origin for invite links, QR codes and Origin checks. Must be https unless loopback.                               |
| `LISTEN_ADDR`  | Listen address, default `:8080`.                                                                                            |
| `DATA_DIR`     | SQLite database and (later) the lyrics cache. Default `./data`.                                                             |
| `HOST_SECRET`  | Required. Verified at `/host/login`; host sessions are separate from guest cookies.                                         |
| `MA_URL`       | Music Assistant base URL, e.g. `https://music.peeraten.net`. Setting `MA_URL` + `MA_TOKEN` turns off the fake player.       |
| `MA_TOKEN`     | Long-lived MA token, server-side only. Never sent to a browser.                                                             |
| `MA_PLAYER_ID` | Optional default player. The player stored in the host UI wins; with neither, the host picks one on `/host` before a party. |

## Party machine

**HTTPS and the phones.** `PUBLIC_URL` is not advisory: it builds the invite link
and QR, and every unsafe request's `Origin` must equal it exactly (scheme, host,
port). Off loopback the scheme must be `https`, because session cookies are
`Secure` — a phone on the `http://` URL joins nothing.

1. Give the laptop a name phones can resolve (LAN DNS record or a `*.lan` zone;
   phones cannot read `/etc/hosts`).
2. Terminate TLS in front of `LISTEN_ADDR` (Caddy, nginx) with a certificate the
   phones trust — e.g. a `mkcert` CA installed on each phone once.
3. Set `PUBLIC_URL=https://that-name` and test the QR from a phone before the
   party, not during it.

The `/events` stream sends `X-Accel-Buffering: no`; if the proxy is not nginx,
confirm it does not buffer that response, or push degrades to the 12 s poll.

**Music Assistant player.** The room output is chosen on `/host`; the choice is
stored and reused across restarts, and `MA_PLAYER_ID` is only the fallback
default. It can be moved to another player at any time, including while a song
plays: the old player stops and the current song restarts from the top there,
because a Music Assistant queue belongs to one player. A selected player is
validated at startup and on selection: it must exist, be non-grouped, and the
server must have TIDAL. Players that share a display name (two tabs of the
sendspin web player look identical to MA) are listed with a short player id. The
sendspin web player is a browser tab: it must stay open and awake for the whole party, takes ~8 s to
reach `playing`, and reports a paused queue as `state=idle`. If the tab sleeps or
closes, the app shows the target as unavailable rather than a natural end; wake
the tab and press Play.

**Tokens.** `MA_TOKEN` (and, if ever added, any provider secret) lives outside
the repo, e.g. `~/.config/quackster/ma.env` with mode `600`, sourced by the run
shell. It is never logged and never reaches a browser.

**Backups.** Everything that matters is under `DATA_DIR`:

| Path           | Contents                                                     |
| -------------- | ------------------------------------------------------------ |
| `quackster.db` | party, guests, sessions, queue, lyrics text                  |
| `lyrics/`      | dux-go lookup cache — disposable, rebuilt on the next lookup |

The database runs in WAL mode, so copy it with the app stopped (a clean stop
checkpoints the log), or use `sqlite3 quackster.db ".backup out.db"` while it
runs. Do not copy `quackster.db` alone from a running server; the newest writes
are in `-wal`.

**After a restart.** The same invite, QR, cookies, boost state and queue order
survive; the current request comes back paused with a fresh play ID, so nothing
starts playing on its own — the host presses Play. A leftover track in MA is
paused only if it is exactly our track; other sources are left alone.

## Behaviour worth knowing

- **One party at a time.** Starting a party creates a fresh 128-bit invite.
  Ending a party deletes its guests, queue and sessions; the invite dies with it.
- **Guest identity is the cookie.** Names are only display text; authorization
  always uses the stored guest ID.
- **Queue order:** boosted waiting songs by boost sequence, then the rest by
  enqueue order. One boost per guest per party, never refunded, never on the
  playing song. Three waiting requests per guest, no duplicate active song.
- **Playback:** one attempt at a time, identified by a play ID. Natural end and
  Skip each advance once; the loser of a race is discarded, not applied. A skip carries
  the attempt the host was shown, so a tap that races the natural end cannot consume
  the next song.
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
  `instrumental`, `lookup failed` — never invented timing. Queue rows carry the
  status as an icon (synced, plain, none), and a song with none can be given
  lyrics before it plays: the requester or the host opens a paste dialog from
  the row, which links to the song's Genius search.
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
- **Requesting and boosting confirm themselves:** a successful add or boost answers with
  a line in the room's flash area ("Added Sweet Caroline to the queue.", accent colour,
  `role="status"`) and refreshes the queue in the same swap. Rejections use the same
  place with `role="alert"`; there is no other toast or popup.
- **Push instead of fast polling:** `GET /events?kind=stage|host|room&since=<revision>`
  is an SSE stream authorised by the same cookies as the pages. Every mutation bumps one
  revision counter (it survives the party row, so ending a party is a newer revision) and
  one in-memory hub wakes the open streams. Events carry only `{kind, revision, play_id}`;
  the page re-fetches `#host-live`, `/room/now`, `/room/queue` or `/stage/state` when the
  revision is newer, so there is no replay buffer and a duplicate redraws nothing. The
  stage still polls (2 s idle, 500 ms playing) because that poll carries the playback
  position; host and room keep a 12 s slow poll as the resync and as the fallback if
  `EventSource` cannot connect.
- **Search results** show the cover from the catalogue, alongside title, artist
  and duration. They open in a floating panel under the search box, so the queue
  below never shifts while typing, and the box empties itself after a song was
  added.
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
