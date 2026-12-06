# Playback spike (milestone 0)

**Status: Music Assistant passes; chose MA over the TIDAL Web SDK.**

Reason: MA already owns TIDAL playback end to end (OAuth, stream selection, gapless
handoff, queue state) and exposes a small JSON API. The plan's fallback conditions
were "TIDAL gives previews only or fails full playback" — going straight to MA
trades a browser-side SDK for a server-side API. Quackster keeps its own queue
order and never enqueues more than one item in MA.

## Environment

| Item | Value |
| --- | --- |
| Server | `https://music.peeraten.net` (Music Assistant, authenticated `POST /api`, `/api-docs/commands.json` present) |
| Auth | Long-lived user token with role `admin`, kept outside the repo (`~/.config/quackster/ma.env`) |
| Provider | TIDAL, instance `tidal--JX9pf84h`, available |
| Player | `l3G4Gt_Yt9wvnOv4eg0Gzatv4Gce-rYV-EbZMXGLFWI`, "Web (Firefox on Linux)", provider `sendspin`, non-grouped, `available=true` |
| Queue | Same id as the player; repeat `off`, autoplay `false`, shuffle `false` |
| Client | `go run ./cmd/maspike` (HTTP JSON-RPC, no WebSocket) — that spike CLI has since been removed |

## Verified with `maspike e2e`

The spike CLI is gone; the numbers below are what it reported while it existed.
`maspike e2e -full -track "song 2 blur"` — 14/14 checks pass.

| Check | Result |
| --- | --- |
| Auth + API pinned to the configured server | pass (`auth/me` → user, admin) |
| Fixed player resolved by id, not by name or output selection | pass |
| Queue settings neutralised (repeat/autoplay/shuffle off) | pass |
| TIDAL-only search returns a stable provider URI (`tidal--JX9pf84h://track/151314`) | pass |
| Playback starts, queue holds only the requested item | pass |
| Position advances in real time (~1.0×, sampled over 5 s) | pass |
| Pause stops playback and freezes position (0.0 s drift over 3 s) | pass |
| Resume continues the same item | pass |
| Stop mid-track is `ended=false` | pass |
| Full track through its natural end (`ended=true`) | pass |
| No auto-advance, radio or autoplay after the end (items stays 1, next item empty) | pass |
| Same URI played twice gets distinct `queue_item_id`s | pass |

Also verified by hand: `seek`, `queue holds one item` after `option=replace`,
`player_queues/clear`.

## Findings that shape the integration

1. **`ended=true` arrives ~7 s after the audio stops.** For a room that must be
   silent for seven seconds at every song change, the app should predict the end
   from its own position clock (`elapsed >= duration`) and send the next track
   instead of waiting for `ended`. Treat `ended` as the confirmation, not the
   trigger. Plan step 2's explicit load/play on Go's decision already fits this.
2. **A paused queue reports `state=idle`, not `paused`** on this sendspin player,
   with `resume_pos` parked at the elapsed position. So:
   - natural end = `ended=true` (state idle, elapsed reset to 0);
   - pause = state leaves `playing`, `ended=false`, elapsed frozen;
   - stop = same as pause at queue level, told apart only by the command the app
     just sent. Store desired state separately from observed state, as the plan
     requires; a player that disappears mid-track must be treated as a lost
     target, never as a natural end (elapsed is below duration in that case).
3. **`elapsed_time` can snap to 0 one sample before `ended` flips.** Sampling
   every 500 ms is enough; do not treat elapsed 0 alone as an end.
4. **Duplicate TIDAL matches are normal** ("Song 2" 119–170 s across releases).
   Keep the provider URI returned by search, never re-match by title, and show
   the duration so the room knows which version it gets.
5. **One item at a time.** `player_queues/play_media` with
   `option=replace` gives a one-item queue, so MA cannot reorder or auto-advance
   Quackster's list.

## Open items before milestone 2 is called done

- Play a second representative full track end to end, on the real room player.
- Confirm the party laptop's player (this "Web (Firefox on Linux)" sendspin
  player) is the intended fixed output, that the tab stays open, and that the
  browser does not suspend audio. A dedicated hardware player would remove that
  risk.
- Confirm behaviour when the player disconnects mid-track (`available=false`):
  the app must show "waiting for stage/target", not ended.
- Token storage on the party machine, and the stream URL never reaching a guest.

## Live end-to-end run through Quackster (milestone 2)

Started the app against the same MA server (`MA_PLAYER_ID` fixed, no output
selection) and drove it as a guest and the host:

| Step | Observed |
| --- | --- |
| TIDAL search through `/room/search` | real results with stable provider URIs |
| Enqueue + duplicate + forged id | 204, 409, 400 (forged id is not resolvable) |
| Host Play | MA queue holds one item, state `playing`; stage shows `0:03 / 2:02` |
| Stage progress | position sampled from MA, not wall clock |
| Pause | MA `state=idle`, position frozen; stage keeps the title |
| Resume | same item continues |
| Skip | first entry marked skipped, next starts immediately |
| Song 1 natural end | advance 2 s after audio end via the predicted end, `ended` confirmation ignored as duplicate |
| Song 2 natural end | party returns to `idle`, no auto-advance, queue stays one item |
| End party | MA `state=idle`, invite 404, guest session rejected, party rows deleted |

That run surfaced one real bug, now fixed with a regression test: the
"queue is empty" branch of the advance transaction returned without committing,
so the party never left `running` after the last song.
