# Quackster Karaoke — v1 implementation plan

**Start with milestone 0.** Prove that the app can play and control two full songs on the actual party setup before building the UI. Implement one playback backend, not both. This repository starts empty; this document specifies the behavior, not an existing API.

## Status snapshot (handoff for a new session)

**Milestones 0–3 are built and verified.** The rest of this document is the spec; this
section is where the work actually stands. Nothing here overrides the spec — read the
spec for intent, this for state.

| Milestone                         | State                                                                                                                                                                                                                                                                                                                                             |
| --------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 0. Playback spike                 | Done with Music Assistant, recorded in `docs/playback-spike.md`. TIDAL Web SDK was not used: MA already owns TIDAL playback and exposes `POST /api`. Two full tracks ran to their natural ends in sequence through the app, then the party went idle.                                                                                             |
| 1. Room, invite, queue            | Done. SQLite (`modernc.org/sqlite`, pure Go), opaque cookies, 128-bit invites, one party at a time, boost/waiting-cap/duplicate invariants, restart recovery.                                                                                                                                                                                     |
| 2. Winning player + host controls | Done against MA: fixed player validated at startup, one-item queue via `option=replace`, repeat/autoplay/shuffle forced off, predicted end + `ended` confirmation, host Play/Pause/Skip/Remove/End, output switch at any time (a running song restarts on the new player).                                                                                                                  |
| 3. Lyrics                         | Done: dux-go (`v1.6.3-0.20261202211837-7e490b384678`), worker pool with coalescing, normalised statuses, paste + manual lines, stage renderer, word timing, countdown ring, reduced motion.                                                                                                                                                       |
| 4. Package + rehearsal            | Built, not rehearsed: provider/output setup, LAN/HTTPS troubleshooting, token storage, backups and restart behaviour are in `README.md` ("Party machine"); config is validated at startup; assets are embedded. The checks below pass on the fake backend and in CI shape. The device rehearsal on the real room display is still the user's job. |

### What exists in the repo

- `cmd/quackster/` — the app. The milestone-0 spike CLI (`cmd/maspike`) was removed
  once `internal/music` replaced it; `docs/playback-spike.md` keeps its evidence.
- `internal/party/` — schema, store, queue invariants, engine (play IDs, stale-event
  guard), fake target.
- `internal/music/` — MA client, playback target, switcher (host-side output choice).
- `internal/lyrics/` — dux-go wrapper, normalisation, paste validation, worker pool,
  stage fixture (`internal/lyrics/lyrics.go` `fixture()`).
- `internal/web/` — handlers, templ pages, SSE push (`events.go`, hub on the store),
  static assets (`app.css`, `lyrics.js`, `stage.js`, `events.js`, `live.js`, `htmx.min.js`,
  `package.json` for node ESM tests).
- `docs/playback-spike.md` — spike result and the MA quirks the integration depends on.

### Run and check

```sh
# run (Music Assistant)
set -a; . ~/.config/quackster/ma.env; set +a
MA_URL=https://music.peeraten.net MA_PLAYER_ID=<fixed player> \
PUBLIC_URL=http://localhost:8097 HOST_SECRET=devsecret DATA_DIR=/tmp/qma2 \
CGO_ENABLED=0 go run ./cmd/quackster

# run on the fake backend (no MA env): fake catalogue, fake player, fixture lyrics
CGO_ENABLED=0 go run ./cmd/quackster

CGO_ENABLED=0 go run github.com/a-h/templ/cmd/templ@v0.3.1118 generate ./...
CGO_ENABLED=0 go test ./...
CGO_ENABLED=1 CC=clang go test -race ./...      # no gcc here; clang works
CGO_ENABLED=0 go vet ./...
node --test internal/web/static/*.test.js
```

Config: `PUBLIC_URL`, `LISTEN_ADDR`, `DATA_DIR`, `HOST_SECRET`, `MA_URL`, `MA_TOKEN`,
`MA_PLAYER_ID` (optional default; the host picks the output in the UI). Token
files live outside the repo (`~/.config/quackster/ma.env`).

### Checks last run (2026-12-06)

| Check                                                                          | Result                                                  |
| ------------------------------------------------------------------------------ | ------------------------------------------------------- |
| `templ generate ./...`                                                         | Passed, `updates=0` — committed `*_templ.go` is current |
| `go test ./...`                                                                | Passed (`party`, `web`, `lyrics`, `music`)              |
| `go test -race ./...`                                                          | Passed (CGO + clang)                                    |
| `go vet ./...`                                                                 | Passed                                                  |
| `go build ./cmd/quackster`                                                     | Passed                                                  |
| `node --test lyrics.test.js events.test.js`                                    | Passed, 11 tests                                        |
| Device rehearsal (lyric size/contrast, QR placement, colour fade, real phones) | Not run — needs the room display                        |

### Behaviour that was hard-won (do not regress it)

- **MA rewrites queue item URIs.** A played track's `media_item.uri` can differ from the
  URI we sent. Correlation is the captured `queue_item_id`, never the URI.
- **MA's sendspin web player takes ~8 s to reach `playing`**, and reports a paused queue
  as `state=idle`. The start gate is 15 s; pause is told apart from an end by the
  `ended` flag; a stop/end must never look like the other.
- **`ended` arrives ~7 s after the audio.** The target predicts the end from its own
  position sample and treats `ended` as confirmation.
- **`Referrer-Policy` must stay `same-origin`.** With `no-referrer`, Chrome sends
  `Origin: null` on form posts and every POST fails the origin check.
- **templ sanitises `src`.** Generated `data:` QR images need `templpkg.SafeURL`.
- **Static files need prefix stripping** (`/static/` + sub-FS) and `Cache-Control:
no-cache`: ES modules import each other by relative path, so a `?v=` query on the entry
  script does not reach `lyrics.js`.
- **Empty-queue advance must commit** (`Advance`'s last-song branch). A missing commit
  left the party `running` after the final song for a while.
- **Coalesced lyric lookups must attach to every waiting entry**, not just the first.
- **Provider _plain_ lyrics advance by line too**; the cursor path must not require
  `lyric_text` (only pasted text sets that column).
- **The stage never keeps the previous song's lyrics** on a `play_id` change.
- **Long lines never wrap.** The lyric track takes the full padded width and every
  block is `white-space: nowrap`: growing a line that wraps would re-wrap it
  mid-animation, so the wrap is prevented by giving the line width instead of by
  freezing its font size. A line longer than the screen at the active size is
  clipped at the viewport edge, never wrapped onto a second row.
- **Ring slots that have been passed stay in the flow, invisible**, or removing them
  shifts every line above in one frame.
- **The party revision counter outlives the party row** (`revision` table). Ending a
  party is a newer revision than its last song, so open streams and a reloading stage
  drop the old view. A revision is never reused: clients only compare numbers.
- **SSE events must be unnamed** (`data: {...}`, no `event:` line):
  `EventSource.onmessage` never fires for a named event.
- **htmx 2.0.4 does not swap 4xx responses** (`responseHandling` in the bundle). Every
  rejection flash answers 409/400, so the page needs the `htmx-config` meta in `page()`
  that swaps 400/409. Without it the room shows no reason a request was refused.
  The host page also needs its own `#flash`, since the lyrics forms there target it.
- **Push is a wake-up, not state**: events carry only kind, revision and play ID, and a
  client re-fetches its fragment. Duplicates and replays are dropped by revision on
  both the stream and the page, so nothing re-renders or restarts an animation.
- **A restart re-adopts the attempt the player never stopped.** `play_target` keeps the
  MA queue item behind the current attempt, and boot hands it back to the target
  (`Engine.Restore`) only when the player still reports that item — a stale record is
  refused and the party stays paused for the host. The boot-time invalidation in
  `store.Open` stays: a crash must not look like a playing attempt. Without this, the
  stage froze at 0:00 after every restart and a song's natural end was never noticed,
  because `Snapshot` and the end sampler both key off the captured queue item.
- **Skip names the attempt it was shown for.** The host controls sit inside the pushed
  `#host-live` fragment so the Skip form always carries the current play ID; a skip for
  an attempt that already ended answers "That song already changed" instead of
  consuming the next song.

### Open items

1. **Device rehearsal** on the actual room display: lyric size and contrast from across
   the room, QR placement, and the colour fade can only be judged there.
2. **Token storage** on the party machine (currently an env file) and the MA player's
   lifetime (a browser tab that can sleep).
3. **Stage DOM writing is checked by hand** — the frame's decisions (which line is
   active, the ring, the sung words, the footer clock) are `node --test` in
   `stage-frame.test.js`, as is the state reducer; the appliers that write those
   decisions to the DOM are still verified by looking at the room display.
4. One room per process; no multi-tenant assumptions.

## What done looks like

The host starts one private party and opens a dedicated lyrics screen on the laptop connected to the room speakers. Guests scan the QR, enter their names, and request songs from TIDAL. The queue says who requested each song. One guest can boost one of their waiting songs per party. The host can control playback and the queue from a phone without changing the room's audio output. Lyrics follow playback when they have timing; otherwise the requester or host can turn lines manually. The party survives a Go server restart, but audio does not automatically start on recovery.

- **Full original tracks**, including original vocals. No YouTube video playback, vocal removal, audio downloads, automatic intro/outro trimming, or preview substitution. Give the room a countdown to the first timed line and give the host Skip.
- **One active party and one playback target.** Go owns queue order. Try the official TIDAL browser player first; Music Assistant (MA) with one fixed player is the fallback. No MPRIS, Party Mode, output auto-selection, or mid-party backend switching.
- **One fixed invite per party.** Generate a fresh random invite when the next party starts. No invite rotation during a party, accounts, or guest approval. Anyone holding the full link may use or share it; knowing the hostname is not enough.
- **Small frontend.** Go `net/http`, SQLite via `database/sql` and a pinned driver (prefer pure Go), templ, self-hosted HTMX, CSS, and small ES modules. No SPA, WebSocket server for the app UI, or Node runtime in production. Bundle TIDAL's JS and required assets at build time only if that backend wins.

## UI design language

Use the supplied Dux Shell screenshots as the reference for the warm accent, dark blurred artwork, moving lyric stack, and circular cue before vocals. Quackster is the room's lyric screen, not a copy of the desktop player: put the lyrics at center stage instead of sharing the screen equally with transport controls.

1. **Album art sets the mood.** Fill the stage with the current cover, scaled to crop and hide blur edges. Blur it substantially and add a dark scrim behind all text. Derive `--accent` from a prominent cover color, lightened as needed for legibility; `#ffab80` (warm copper) is the fallback. Use CSS variables for background, surface, accent, text and muted text. Missing or broken art falls back to a dark gradient. If the art loads but can't be sampled (e.g. CORS), still show it and use the fallback accent; don't add an image proxy just for recoloring. Verify at least 4.5:1 contrast for lyric text, including the readable gray preview, over light and dark test covers. Only use catalog-supplied public HTTPS artwork from approved origins; no credentials or arbitrary image URLs.
2. **The current lyric stays centered.** Large, heavy system type; center-align lines in a column wide enough to wrap long phrases without clipping. During a song, show the previous line above, the active line in the middle, and the next line below. Previous and upcoming lines are neutral gray; the active line uses the adjusted cover accent. For word sync, use the same accent for sung/current words while keeping upcoming words on that line readable. Treat overlapping vocal lines as one active block. Keep title, artist, requester and a small track progress bar out of the lyric column, e.g. in a bottom footer.
3. **Move the lyrics, not the whole layout.** When a line changes, slide the stack up by the measured line/block height and crossfade the colors over about 240 ms: the old line turns gray, the new line takes the accent. Manual Next/Previous use the same transition in the corresponding direction. Anchor to the actual active line after a seek or reconnect instead of animating through missed lines. Use `transform` and CSS color transitions; no animation library. With `prefers-reduced-motion`, snap to the new line and keep the highlight without sliding.
4. **Use a ring for silence between vocals, not a loading spinner.** Show an accent-colored progress ring in the active slot before the first timed line and during a known vocal gap of at least two seconds, with the upcoming line visible below. Fill it by elapsed gap time so a full ring means sing now; show remaining whole seconds in its center for clarity. Drive it from the same playback position as the lyrics. Freeze it on actual playback pause/buffering and label that state separately. Don't invent a gap if a line's end can't be determined from line or word timing; no ring when there is no timed next line, including an outro or manual lyrics. For short gaps, keep a steady preview rather than flashing the ring.
5. **Keep the phones practical.** Share the dark surfaces, typography and accent, but show no blurred backdrop behind forms. Use clear touch-sized actions and labeled states, not color alone. Guest priority: search, now playing, queue, and big Previous/Next when it's their turn. Host priority: explicit Play/Pause/Skip and queue moderation. Idle stage: a high-contrast QR and room queue; playback stage: no big play controls over the lyrics except the local enable-audio prompt if needed.

Build this with one stage template, CSS and a small JS renderer. Check the stage on the actual room display from across the room, not just at desk distance. In addition to live playback, use a fixture that exercises a short intro, a timed gap, wrapped and overlapping lines, a jump in position, playback pause during the ring, manual advance, missing art, and reduced motion.

## Build order

### 0. Prove playback on the actual laptop and network

1. Set one canonical `PUBLIC_URL`. Serve it over HTTPS trusted by the laptop and phones; ensure the phones can reach it. Test the exact intended TIDAL OAuth redirect URI and origin, not just a localhost demo. Confirm the host can register a developer app and authorize it with their own TIDAL account. Leave secrets out of the repo and logs; the host does the interactive login. Test catalog search for tracks in the host's market, returning stable IDs, title, artist, album, duration and a cover URL where supported.
2. With the official Web SDK and a host click to unlock playback, play two representative full tracks, including one through its natural end. Check `getPlaybackContext()` for full presentation and actual duration; request success or a `play` event is not proof of full playback. Verify playback position, pause/resume, a skip, genuine track end, token refresh, and sound through the intended speakers. Do not select an output in app code. Record browser/OS, SDK version, origin, and results (no credentials) in `docs/playback-spike.md`.
3. Try SDK next-track preload as an optimization. `setNext` can also auto-transition. Verify that changing the next song before the boundary (e.g. by boosting B ahead of preloaded A) cannot start the stale song or double-advance. If the SDK cannot guarantee this, ship explicit load/play on Go's decision; prefetch lyrics, not audio. No replay of private endpoints, persistent audio cache, or downloading exported files. Buffering reduces transition delays, not dependence on a network.
4. **If TIDAL gives previews only or fails the required full playback/control checks**, spike MA instead. Configure its TIDAL provider and an explicit, dedicated, non-grouped `MA_PLAYER_ID`. Search only TIDAL tracks via MA and keep the returned provider URI for playback; do not guess a URI or match by title. Verify the pinned server's API/auth, fixed player and queue IDs, elapsed position, pause/resume, stop, and natural end. Replace the dedicated MA queue with one item at a time; don't enqueue the whole Quackster list. Verify no MA repeat, radio/autoplay, or automatic fallback output, and that stopping/losing the target doesn't look like natural end. Repeated songs must be distinguishable by MA queue item or another verified correlation mechanism.
5. **Exit gate:** one backend passes search, full playback, reliable position, controls, natural end, and fixed-output checks. Record which backend won and why. On failure of both, stop and report the blocker; don't ship fake playback or silently switch sources. After a successful spike, keep only the chosen integration plus a deterministic test fake. Budget roughly 1–2 hours of hands-on testing if accounts, deployment, and players are already set up; access issues can block the milestone.

### 1. Build the private room and queue with fake search/playback

- Start with one Go module and an embedded schema/assets. Suggested layout: `cmd/quackster/`, `internal/party/` (SQLite and transitions), `internal/web/` (HTTP/templ/bundled static assets), `internal/catalog/`, and `internal/lyrics/`. Keep provider code where used; don't build a plugin framework. Add a README with pinned Go/templ versions, `go generate ./...`, `go run ./cmd/quackster`, and `go test ./...`. Commit generated templ Go so a normal Go build doesn't require templ.
- Build `/host` for login and host actions, `/join/{invite}` for name entry, `/room` for guest search/queue, and `/stage` for the large room display. Stage enrollment requires host auth; guest links never open it. On the chosen output, stage shows the invite and waiting queue while idle, then large lyrics, track title and requester during playback. Stage is still needed with MA but does not play audio itself in that branch.
- Back the party and guest identity with SQLite. Use opaque session cookies, not display names, for authorization and ownership. Generate the invite and session secrets with `crypto/rand` (at least 128 bits). A valid invite creates a guest cookie only after name submission; reuse the existing guest in the same browser and party. Names: trim, 1–32 characters, unique ignoring case within a party. No account recovery if someone deletes their cookie. Prevent impersonation by authorizing everything with guest IDs regardless of names.
- Gate all party reads and mutations. Provision a separate host secret out of band, verify it at `/host/login`, and issue a host cookie; host/guest cookies can coexist. Store session token hashes, not raw credentials. Use `HttpOnly`, `SameSite=Lax`, `Secure`, same-origin checks on unsafe requests (including join/login), and rate limits on join, host login, and search. Fail closed on missing/invalid Origin unless another verified CSRF mechanism is in place. Escape all text and use `textContent` for browser-rendered lyrics. Do not expose provider playback/auth URLs, tokens or secrets to guests. Public cover art URLs may be used under the stage artwork rules above. Serve party pages/fragments with `Cache-Control: no-store`; set `Referrer-Policy: no-referrer`; redact invite paths and cookies from app/proxy logs. Use the configured URL, not a request's `Host` header, for the QR and origin check.
- **Exit gate:** on two phones or isolated browser sessions, join via QR, refresh, request songs, see names and one-time boost behavior, and use the host page. A client with just the hostname can't read the queue or join. Restart Go and verify the same QR and browser identities still work.

### 2. Integrate the winning player and host controls

- Implement the winning catalog search server-side. Debounce input (~350 ms), bound query length and results (e.g. 20), cancel stale requests, require an active session, and distinguish empty results from a provider error. Enqueue only a server-resolved track of the selected provider: accept an opaque track ID, re-resolve or use a bounded server-side result cache, and never trust client metadata/stream URLs.
- Drive playback from the server state machine below. TIDAL: stage exclusively owns SDK playback; the remote host sends app commands, not commands directly to the SDK. Handle autoplay by offering **Enable audio** locally; a remote `Resume` must not report success until playback actually starts. Allow only one active stage driver with a short renewable lease and a per-tab ID; second tabs are read-only unless the old driver has released or timed out. On lease loss or unauthorized state, the old tab stops its local audio. MA: Go talks to MA using server-only credentials and the configured target; do not put MA secrets or playback capability in the stage browser.
- Offer host **Start/Resume**, **Pause**, **Skip**, **Remove waiting request**, and **End party**. Skip moves the current entry out and starts the next when the room is running; skip while paused prepares the next without starting it. End stops this party's playback, invalidates the invite and guest sessions, and clears party data (not the dux-go cache). Report failures or uncertain stop status honestly. On MA reconnection after a server crash, reconcile the dedicated queue before sending new commands; don't stop an unrelated active source or assume MA stopped when Go died.
- **Exit gate:** on the real setup, start locally, pause/resume/skip from the phone, and see an `ended` event advance the correct song once. Demonstrate that provider failure, no stage, or duplicate/lost events don't consume the next song or choose another output.

### 3. Add lyrics, countdown and live line control

- Pin `github.com/duxlabs-dev/dux-go` to a verified revision. `7e490b3846788259be5fe3a670661eaab3b05a74` is a source-inspected candidate (Go 1.27); verify module resolution and tests before using it. Share one `lyrics.Client` and use its disk cache. Lookup on enqueue in a bounded worker pool and coalesce by provider track ID; cancel work on room end and don't attach a result to a removed request/new party. Pass title, artist, album and exact catalog duration; don't pass guest URLs or `FileURL`. Never block the queue or playback on a lookup.
- Normalize the lookup to `Looking up`, `Timed`, `Plain only`, `Not found`, `Instrumental`, or `Lookup failed`. No synthetic timing for plain text and no claiming that a provider match is guaranteed correct. Keep attribution and show its supplied credit. Don't fall back to a different recording by stripping version labels or retrying without duration. Prefer word highlighting when words are present with valid timing; otherwise highlight lines. Fall back gracefully if timing data is unusable, and show a countdown from player position to the first valid line.
- TIDAL stage reads SDK position directly. MA stage uses a server sample of position/state plus elapsed time only while playing; resync on the next sample, stop interpolating when stale, and correct immediately on pause, buffering, seek, or track change. Do not use wall clock since request start as the lyric clock. Render the centered lyric window and pause ring defined in the UI design language. Keep phrase whitespace, render all simultaneously active lines, and group/highlight words where available. Unit-test timestamp boundaries, gap detection and rebasing without real-time sleeps.
- For plain lyrics, show the lines and make line 1 active initially. Give requester and host Previous/Next on their phones, with bounds, keyed by play attempt. Display the shared cursor on stage; don't store timings. If not found/failed, show a Genius **search link** and plain-text paste form for requester/host. Prefer manual text over any subsequently completed lookup for that request. Cap input (e.g. 32 KiB and 500 non-empty lines), normalize newlines, and render as text only. Keep pasted text with the request until party end; a replay of the same request starts at line 1. No scraping Genius, timed edit UI, or proxying Genius content.
- **Exit gate:** play examples with word timing, line timing, plain lyrics, and none. Pausing/skipping keeps the screen in sync, and a requester's phone changes the plain lyric line on the stage within about one second on the LAN. Other guests' posts are rejected.

### 4. Package and run the party rehearsal

- Document the chosen provider setup, fixed output setup, authorized redirect if applicable, and LAN/DNS/HTTPS troubleshooting. Config names: `PUBLIC_URL`, `LISTEN_ADDR`, `DATA_DIR`, `HOST_SECRET`, and only the winning provider's settings. Validate configuration at startup rather than silently accepting an insecure origin or unknown output. Serve compiled UI assets with the Go binary. Write SQLite and the lyrics cache under `DATA_DIR`. Document backups and the behavior after restart.
- Run `go generate ./...`, `go test ./...`, `go test -race ./...`, `go vet ./...`, and `go build ./cmd/quackster`; run the small frontend lyric tests with the build toolchain (e.g. `node --test`). Check generated files are up to date. Run the device rehearsal below and report passed, failed, and not run checks separately.

## Shared contracts

### Minimum persisted state

| Record        | Fields that matter                                                                                                                                                                                                             |
| ------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Party         | ID, fixed invite, activity state (`idle`, `running`, `paused`), current entry, active play ID, monotonic command/view revision. Only one active party.                                                                         |
| Guest/session | Party ID, guest ID, normalized display name, session token hash, spent boost flag. Host and stage sessions are separate from guest identity.                                                                                   |
| Queue entry   | Party ID, entry ID, guest ID, provider + track ID (or MA URI), trusted song metadata, enqueue sequence, nullable boost sequence, entry state (`waiting`, `current`, `finished`, `skipped`, `removed`), optional pasted lyrics. |

Use monotonic database sequence values rather than timestamp order. Persist party/guest/queue state together; do not persist a playing claim or guessed timecode as fact. Transient data: driver lease, provider connection, latest player sample, live lyric line and in-flight lookups. Keep provider credentials separate from party data. Include migrations; set foreign keys on the active SQLite connection. One database connection and short transactions are enough for one room. No provider I/O inside a transaction.

### Queue and playback invariants

1. **Request** atomically checks active party, guest's three-waiting cap, and no identical `provider + track ID` in `waiting` or `current`. Songs that left those states can be requested again. Take boosted waiting entries by ascending boost sequence, then ordinary entries by ascending enqueue sequence. Show the requester's name on queued and current songs.
2. **Boost** requires the caller's own waiting entry and an unspent boost. Set boost sequence and spend it in one transaction. Removing, skipping, or replaying a song doesn't refund it. Playing songs cannot be bumped or boosted. Cookie identity is the limit, not a claim that one human can't open another browser.
3. **Start/advance** reserves one entry with a fresh play ID before sending a provider command. Store desired state separately from observed state (`loading`, `playing`, `paused`, `waiting for stage`, `error` as appropriate). Establish the actual start before accepting a natural end. Use explicit Play/Pause commands rather than toggles. When the running queue empties, show idle; Start/Resume starts the next song. On reload/restart or player loss, keep the current request, invalidate its old attempt, and require explicit host Resume, replaying it from the start.
4. **Race handling**: serialize state transitions. Skip, natural end, and player events compare party and play ID; two terminal events for the same attempt cannot both advance. Include a command revision for changes within an attempt and ignore stale acknowledgements. Capture IDs when issuing work, not from whatever happens to be current when a late callback arrives. Map SDK/MA events to the verified underlying playback instance; ignore external MA playback. On provider error, leave the current request for Resume (retry) or Skip; never spin through the queue. An operation that times out or loses its connection isn't a natural end.
5. **Manual lyrics** use party + play ID and a cursor revision; only the requester or host can change it, and only in plain mode. Retrying or reordering requests must not allow stale taps to affect a new song. Reset the cursor and ignore outstanding samples/events on every new play ID.

### HTTP shape

| Endpoint family                                                                                                          | Behavior                                                                                                                                                                                                                                                                                                                   |
| ------------------------------------------------------------------------------------------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `GET/POST /join/{invite}`, `GET /room`                                                                                   | Invite validation/name submission, then redirect to clean room URL. Refuse expired/wrong invites.                                                                                                                                                                                                                          |
| `GET /room/search`, `GET /room/queue`, `POST /room/requests`, `POST /room/requests/{id}/boost`                           | Render HTMX fragments. Host can use the guest flow to enqueue their own songs. A successful request or boost answers 200 with the `#flash` confirmation (the server's track title) plus `HX-Trigger: queue-updated`, so the queue refreshes in the same swap; a rejected one answers 409 with the error in the same place. |
| `GET /host`, `POST /host/login`, `POST /host/{start-party,play,pause,skip,end-party}`, `POST /host/requests/{id}/remove` | Host-only except login. Room-wide controls carry the relevant party ID and commands targeting a song carry its play ID.                                                                                                                                                                                                    |
| `GET /stage`, `GET /stage/state`, `POST /stage/{claim,heartbeat,event}`                                                  | Host-authorized display and JSON snapshot with no secrets; lease/reporting endpoints for TIDAL only. `/stage/state` returns a revision, desired action, play ID, observed state, track details and lyrics/cursor. Use `since`/conditional responses to avoid resending unchanged lyrics.                                   |
| `POST /room/lyrics/{line,paste}`                                                                                         | Resolve the active attempt and authorize requester or host; validate revision/ID and payload.                                                                                                                                                                                                                              |

Push is the primary refresh (below). What remains is the resync and the fallback: 12 s HTMX polling for the room and host fragments, and 500 ms polling for `/stage/state` while a song plays, because that poll carries the playback position. No overlapping polls; don't apply revisions older than the last rendered result. Return clear validation, conflict and error messages without exposing internal credentials. On visibility return, refresh immediately. Use local frame updates only for lyric highlighting, not for authoritative queue decisions.

### Push upgrade (SSE) — built

Server-Sent Events is the agreed upgrade path. It is not a WebSocket server (which the
frontend constraint excludes) and it fits the shape of the app: the server pushes, pages
only need to refresh a fragment. Built as specified below, with two deliberate
deviations: revisions are monotonic across parties (see the hard-won list, which is what
makes the client rule one comparison), and the stage keeps its 2 s idle / 500 ms
playing poll because that poll is the lyric position clock, not a refresh poll. Host and
room use a 12 s slow poll as the resync and as the fallback. Everything else is as
designed below:

1. `GET /events?kind=stage|host|room&since=<revision>` — `text/event-stream`,
   `Cache-Control: no-store`, `X-Accel-Buffering: no`, flush after every event. Authorise
   with the existing cookies (`host` for stage/host, guest for room) and reject an
   unauthorised stream with the same 403 the pages use.
2. Events carry only `{kind, revision, play_id}`. No lyric text, no queue rows: the client
   re-fetches the fragment or `/stage/state?since=` when the revision is newer. Revisions
   make duplicates and out-of-order delivery harmless, so no replay buffer is needed; send
   a comment heartbeat every ~20 s to keep proxies from closing the stream.
3. Publish from the mutation points — request, boost, remove, play/pause/skip, end party,
   lyrics attach/paste/line, party start — through one in-memory hub. The engine owns
   playback transitions, so it publishes there; handlers publish their own mutations.
4. Clients: `EventSource`; on a newer revision refresh `#host-live`, `/room/now`,
   `/room/queue`, or re-poll `/stage/state`. Keep a 10–15 s slow poll as a resync, and let
   `EventSource` reconnect on its own. If `EventSource` is unavailable or the stream
   fails, the slow poll keeps working.
5. Acceptance: a skip from a phone updates the host page and the stage in well under a
   second; killing the stream falls back to polling; a duplicate or replayed event does
   not re-render or animate anything.

Measured on the fake backend: skip → stage re-render 20 ms, host/room fragment 250 ms
(background tabs), fallback poll picked a new request up within 14 s with `/events`
blocked. On the real MA player the same push lands 1.07 s after the tap, because MA's
own stop call takes that long; the push adds ~0 ms. Tests: `internal/web/events_test.go`
(auth, mutation, connect sync, duplicate/replay quiet, polling resync, end party),
`internal/party/party_test.go` (revision monotonic across parties),
`internal/web/static/events.test.js` (client ignores non-newer revisions).

## Acceptance checks for the handoff

- **Access:** Guessing the host URL gives no queue; QR works from real phones. Refresh retains name and spent boost. Bad invite, bad Origin, forged guest ID and guest calls to host/driver endpoints fail. Old invite and cookies don't work after end/new party. Lyrics text including HTML stays literal.
- **Queue:** Two guests add concurrently; deterministic normal and boost order. Concurrent boosts by the same guest spend once. A duplicate song or fourth waiting request fails without modifying order. A boost can't overtake the current song.
- **Player:** On the real target, play two full tracks in sequence including natural end, and exercise pause, resume, skip, provider failure, stage reload and end party. Simulate `skip` racing `ended`, and a late error from the skipped song; neither consumes another entry. In the MA branch, disconnect the explicit player and confirm the app doesn't try another one.
- **Lyrics:** Fixture tests for word/line/plain/missing/error, pause/seek/late result, attribution, and malicious paste. Two phones demonstrate valid live control, wrong-guest rejection, and reset on next play. Assess two versions of the same song against catalog duration and preserve version labels in search results.
- **Recovery:** Stop and start Go with a populated queue and current song. Verify party, QR, identities, boost state and order persist; audio doesn't start from a server request until host action. If the player kept playing through the restart, the stage must keep following the song and its natural end must still advance the queue without a host resume; if the player lost the item, the party stays paused. Test the audio stop/lease behavior of the chosen integration separately from persisted state.

## Primary references checked while planning

- [TIDAL Web Player API exports](https://github.com/tidal-music/tidal-sdk-web/blob/main/packages/player/src/api/index.ts), [playback context](https://github.com/tidal-music/tidal-sdk-web/blob/main/packages/player/src/api/interfaces.ts), [setNext behavior](https://github.com/tidal-music/tidal-sdk-web/blob/main/packages/player/src/internal/handlers/set-next.ts), [auth and secure redirect](https://github.com/tidal-music/tidal-sdk-web/tree/main/packages/auth). The SDK's presence does **not** establish full-playback entitlement for this app. No public playable-file download API was verified.
- [MA TIDAL provider](https://github.com/music-assistant/server/tree/dev/music_assistant/providers/tidal), [official client queue commands](https://github.com/music-assistant/client/blob/main/music_assistant_client/player_queues.py), [catalog search](https://github.com/music-assistant/client/blob/main/music_assistant_client/music.py). Verify against the installed MA version before fixing protocol fields in Go.
- [dux-go lyrics API and formats](https://github.com/duxlabs-dev/dux-go/tree/7e490b3846788259be5fe3a670661eaab3b05a74/lyrics), [Genius public API](https://docs.genius.com/). The latter documents search and song metadata, not a full-lyrics export for this app.

**Planning status:** Public interfaces were inspected; neither live provider path was exercised with the host's account, origin, or speakers. The playback spike is a release gate, not a check already passed.
