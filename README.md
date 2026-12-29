<h1 align="center">
  <img src="internal/web/static/duck.svg" alt="" width="110" /><br />
  Quackster Karaoke
</h1>

<p align="center">
  <img alt="Status: early" src="https://shieldcn.dev/badge/status-early-orange.svg?logo=lu:FlaskConical&amp;size=sm" />
  <img alt="License: EUPL-1.2" src="https://shieldcn.dev/badge/license-EUPL--1.2-blue.svg?logo=lu:Scale&amp;size=sm" />
  <img alt="Backend: Go" src="https://shieldcn.dev/badge/backend-Go-00ADD8.svg?logo=go&amp;size=sm" />
  <img alt="Frontend: Svelte 5" src="https://shieldcn.dev/badge/frontend-Svelte%205-FF3E00.svg?logo=svelte&amp;size=sm" />
  <img alt="Plays through Music Assistant" src="https://shieldcn.dev/badge/plays%20through-Music%20Assistant-18BCF2.svg?logo=lu:Music&amp;size=sm" />
</p>

Karaoke for your living room. Guests scan a QR code, queue songs from their
phones, and sing along to synced lyrics on the big screen. The music plays
through your own [Music Assistant](https://www.music-assistant.io/) server.

- **No app or account for guests.** They scan, pick a name and search.
- **A fair queue.** Each guest can have three songs waiting and gets one boost
  per party to move a song ahead.
- **Lyrics on the big screen.** Synced where available, with a countdown through
  intros and long gaps. If none are found, paste them in from a phone.
- **Host controls.** Play, pause, skip, remove songs and switch players from any
  browser.
- **One self-hosted program.** It keeps its data in a single folder.

> [!NOTE]
> This is an early project built for private parties. It runs one party at a time.

## What you need

- A computer that stays on during the party, with [Nix](https://nixos.org/download/)
  and [flakes](https://wiki.nixos.org/wiki/Flakes) enabled
- A Music Assistant server with at least one music source set up and working
- A Music Assistant player for the room. Grouped players aren't supported.
- A screen with a browser for the lyrics
- Phones that can reach that computer, usually over the same Wi-Fi

Any music source in Music Assistant should work, but only TIDAL has been tested.

## Try it without music

Without Music Assistant settings, it starts with sample songs and a silent
player, so you can click through everything first:

```sh
export HOST_SECRET="pick-a-password"
nix run git+https://knot.keyruu.de/did:plc:nyylnhwrv46sckao65zwcith
```

Open <http://localhost:8080/host> and sign in with that password. In this mode
the QR code only works on the same computer.

## Set it up for a party

### 1. Connect Music Assistant

Create a long-lived access token in Music Assistant, then save your settings in a
file outside this repo, such as `~/.config/quackster/ma.env`:

```sh
HOST_SECRET=pick-a-long-password
MA_URL=https://music.example.com
MA_TOKEN=your-music-assistant-token
PUBLIC_URL=https://karaoke.example.com
DATA_DIR=/home/you/quackster-data
```

Only you should be able to read it:

```sh
chmod 600 ~/.config/quackster/ma.env
```

### 2. Make it reachable from phones

`PUBLIC_URL` is the address guests open, and it goes into the QR code. It must
match the address in the browser exactly, including `https://` and any port.

Put a reverse proxy with a certificate that phones trust in front of port 8080.
With [Caddy](https://caddyserver.com/):

```caddyfile
karaoke.example.com {
  reverse_proxy 127.0.0.1:8080
}
```

If the proxy runs on the same computer, also set `LISTEN_ADDR=127.0.0.1:8080` so
nothing can bypass it.

<details>
<summary>No HTTPS? Use plain HTTP on a trusted home network</summary>

Use the computer's private IP address instead of a domain:

```sh
PUBLIC_URL=http://192.168.1.20:8080
ALLOW_INSECURE_HTTP=1
```

The host password and guest sessions are then sent unencrypted. Use a throwaway
password and never forward the port to the internet.

</details>

### 3. Start it

```sh
set -a; . ~/.config/quackster/ma.env; set +a
nix run git+https://knot.keyruu.de/did:plc:nyylnhwrv46sckao65zwcith
```

## Run the party

1. Open `/host` on your phone or laptop and sign in with `HOST_SECRET`.
2. Under **Room output**, choose the player for the room.
3. Press **Start a party**.
4. In the browser on the big screen, sign in at `/host` too, then open `/stage`.
5. Guests scan the QR code, enter a name and add songs.
6. Press **Play / Resume** when you're ready.

Drag the QR code on the stage to move it, or drag its corner to resize it.

**End party** removes the queue and all guests, and the old invite stops working.

Test the whole setup with a real phone before your guests arrive.

## Settings

| Variable              | Default                 | What it does                                                 |
| --------------------- | ----------------------- | ------------------------------------------------------------ |
| `HOST_SECRET`         | required                | Password for the host page                                   |
| `PUBLIC_URL`          | `http://localhost:8080` | Address guests use. Needs HTTPS unless it's `localhost`.     |
| `MA_URL`              | none                    | Address of your Music Assistant server                       |
| `MA_TOKEN`            | none                    | Music Assistant access token. It's never sent to browsers.   |
| `MA_PLAYER_ID`        | none                    | Player to use until you choose one on the host page          |
| `LISTEN_ADDR`         | `:8080`                 | Address and port to listen on                                |
| `DATA_DIR`            | `./data`                | Where the queue, sessions and lyrics are stored              |
| `ALLOW_INSECURE_HTTP` | off                     | Set to `1` to allow plain HTTP on a private IP address       |

You need both `MA_URL` and `MA_TOKEN`. If either is missing, the silent sample
player is used.

## If something goes wrong

**It won't start and mentions a music provider.** Check in Music Assistant that at
least one music source is connected and available.

**It won't start and mentions `PUBLIC_URL`.** Use HTTPS, or see the plain HTTP
option above.

**Signing in or adding songs is refused.** Open the exact address from
`PUBLIC_URL`, not another name or IP for the same computer.

**The player disappeared.** A Music Assistant web player only exists while its
browser tab is open and awake. Reopen it, choose it again on the host page if
needed, and press **Play / Resume**.

**A song has no lyrics.** The host or the person who added it can choose
**Paste lyrics** in the queue. Pasted lyrics aren't timed, so you move through the
lines from your phone.

**"Too many attempts" when signing in as host.** Wait a minute. Behind a reverse
proxy, everyone shares the limit of five sign-in attempts a minute.

**It restarted mid-party.** The invite, guests and queue are kept. If the music
paused, press **Play / Resume**.

## Backups

Your data is in `quackster.db` inside `DATA_DIR`. Stop the app before copying it,
or run this in that folder while it's running:

```sh
sqlite3 quackster.db ".backup backup.db"
```

The `lyrics/` folder is only a cache and can be deleted.

## Development

The server is written in Go and the web pages in Svelte. `nix develop` gives you
every tool you need:

```sh
nix develop
just dev      # sample songs and a silent player, on http://127.0.0.1:8080/host
just dev-ma   # your Music Assistant, using ~/.config/quackster/ma.env
just fmt      # format the code
just ci       # all checks and tests
```

`just dev` uses the password `dev` unless `HOST_SECRET` is set.

## License

Licensed under the [EUPL-1.2](LICENSE).
