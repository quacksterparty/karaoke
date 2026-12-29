// Package api holds the browser-facing wire shapes of /api/v1. They are
// explicit DTOs, not store rows: nothing internal, no session data and no
// secret leaks through them.
//
// Tygo turns these into frontend/src/lib/api-types.ts (see tygo.yaml), so a
// renamed json tag fails the frontend type check instead of a browser at
// runtime. Types do not validate data: requests are validated in the handlers,
// and the client narrows unknown responses at its boundary.
package api

import "quackster/internal/lyrics"

// Event is one push invalidation from GET /api/v1/events: a kind and the
// revision it moved to. Revision and PlayID are decimal strings, so the browser
// compares revisions exactly instead of rounding them. The route refetches
// its metadata snapshot on a newer revision.
type Event struct {
	Kind     string `json:"kind"`
	Revision string `json:"revision"`
	PlayID   string `json:"play_id"`
}

// SearchResult is one catalog hit: display metadata plus the id Add needs.
type SearchResult struct {
	Provider   string `json:"provider"`
	TrackID    string `json:"track_id"`
	Title      string `json:"title"`
	Artist     string `json:"artist"`
	Album      string `json:"album"`
	DurationMs int64  `json:"duration_ms"`
	CoverURL   string `json:"cover_url"`
}

// SearchResponse is one page of hits. NextShow is the value to send back as
// ?show= for the next page, and 0 when there is no next page. Results is always
// an array, never null.
type SearchResponse struct {
	Query    string         `json:"query"`
	Results  []SearchResult `json:"results"`
	NextShow int            `json:"next_show"`
}

// AddRequest names a track by catalog id alone: the title, artist and provider
// come from the server's own lookup, never from the browser.
type AddRequest struct {
	TrackID string `json:"track_id"`
}

// AddResponse carries the decimal entry id, the key the queue uses.
type AddResponse struct {
	EntryID string `json:"entry_id"`
	Title   string `json:"title"`
}

// ErrorBody is the stable failure shape: a machine code the client branches on
// and a message it may show as-is.
type ErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// SessionResponse is who this browser is. The host and guest cookies are
// independent, so both can be true in one browser; Name is the guest's name and
// is empty without a guest place. No cookie, invite or secret appears here.
type SessionResponse struct {
	Host  bool   `json:"host"`
	Guest bool   `json:"guest"`
	Name  string `json:"name"`
}

// InviteResponse says the invite in the path is current, and whether this
// browser already holds a guest place in that party, so the entry screen can
// send a returning guest straight back to the room.
type InviteResponse struct {
	Joined bool   `json:"joined"`
	Name   string `json:"name"`
}

// JoinRequest carries only the name the room will see: the invite is the path
// and the party comes from the server's own lookup.
type JoinRequest struct {
	Name string `json:"name"`
}

// HostLoginRequest carries the host secret, which is never echoed back.
type HostLoginRequest struct {
	Secret string `json:"secret"`
}

// QueueEntry is one row of the shared play queue. Rows arrive in play order and
// are never re-sorted by the browser. EntryID is an opaque decimal string, so a
// JavaScript number never rounds it.
type QueueEntry struct {
	EntryID  string `json:"entry_id"`
	Guest    string `json:"guest"`
	Title    string `json:"title"`
	Artist   string `json:"artist"`
	CoverURL string `json:"cover_url"`
	// State is "current" for the playing request and "waiting" otherwise.
	State string `json:"state"`
	// Boosted marks a waiting request moved ahead of ordinary ones.
	Boosted bool `json:"boosted"`
	// Mine and CanBoost are this guest's capabilities, decided by Go: the
	// browser never infers boost eligibility from the row itself.
	Mine     bool `json:"mine"`
	CanBoost bool `json:"can_boost"`
	// CanRemove is the host's capability, also decided by Go: only a waiting
	// request may be dropped, and a guest snapshot never offers it.
	CanRemove bool `json:"can_remove"`
	// Lyrics is the queue badge: "synced", "plain", "missing", or empty while
	// a lookup runs or the song is instrumental.
	Lyrics string `json:"lyrics"`
	// CanPaste offers the paste dialog for this row. Go decides it: the host
	// may paste for anybody, a guest only for their own request.
	CanPaste bool `json:"can_paste"`
}

// NowPlaying is the song currently on the room output, the same shape guest and
// host read. PlayID is the opaque decimal attempt id: a later play is a
// different attempt even for the same track. Position is the playback anchor in
// seconds, valid only together with PlayID.
type NowPlaying struct {
	PlayID     string  `json:"play_id"`
	EntryID    string  `json:"entry_id"`
	Title      string  `json:"title"`
	Artist     string  `json:"artist"`
	Album      string  `json:"album"`
	CoverURL   string  `json:"cover_url"`
	Requester  string  `json:"requester"`
	DurationMs int64   `json:"duration_ms"`
	Playing    bool    `json:"playing"`
	Position   float64 `json:"position"`
	// Lyrics is this attempt's phone lyric state: the mode, the lines, the
	// manual cursor and whether this viewer may change them.
	Lyrics NowLyrics `json:"lyrics"`
}

// LyricLine is one timed line: seconds from the start of the song, and the
// text sung from there.
type LyricLine struct {
	Start float64 `json:"start"`
	Text  string  `json:"text"`
}

// NowLyrics is the phone presentation of the current attempt's lyrics. Status
// keeps the provider distinctions: "timed", "plain_only", "looking_up",
// "instrumental", "not_found" or "lookup_failed". Lines is always an array and
// only filled when Status is timed; Plain only when plain_only.
type NowLyrics struct {
	Status string      `json:"status"`
	Lines  []LyricLine `json:"lines"`
	Plain  []string    `json:"plain"`
	// Cursor is the manual line the room is on, meaningful with Plain.
	Cursor int `json:"cursor"`
	// Credit names where the lyrics came from; pasted text has none.
	Credit string `json:"credit"`
	// CanEdit is Go's decision for this viewer: the requester or the host.
	CanEdit bool `json:"can_edit"`
}

// OutputChoice is one selectable playback target. Label already disambiguates
// players that share a display name, and Selected is decided by Go from the
// current player id, so the browser never marks rows by name.
type OutputChoice struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Selected bool   `json:"selected"`
}

// OutputsResponse is the player list. It is a separate read because listing
// players may call the provider; the recurring host snapshot never does.
type OutputsResponse struct {
	CurrentID string         `json:"current_id"`
	Outputs   []OutputChoice `json:"outputs"`
}

// OutputSelectRequest names the player by id, never by its display name: two
// players can share a name.
type OutputSelectRequest struct {
	OutputID string `json:"output_id"`
}

// SkipRequest carries the attempt the operator was looking at. It is required:
// a missing or malformed play id must not fall back to whatever is current.
type SkipRequest struct {
	PlayID string `json:"play_id"`
}

// PasteLyricsRequest names the queued entry the text is for: the browser never
// lets the server guess which song a paste means.
type PasteLyricsRequest struct {
	EntryID string `json:"entry_id"`
	Text    string `json:"text"`
}

// LyricLineRequest names the attempt the operator saw and the direction to
// move its manual cursor: 1 for next line, -1 for previous.
type LyricLineRequest struct {
	PlayID    string `json:"play_id"`
	Direction int    `json:"direction"`
}

// HostState is everything one host console render needs, read at one revision.
// Active false means no party: the console then offers Start. Revision is a
// decimal string compared as a bigint, InviteURL and InviteQR are empty without
// a party, and Queue is always an array.
type HostState struct {
	Revision    string       `json:"revision"`
	Active      bool         `json:"active"`
	State       string       `json:"state"`
	InviteURL   string       `json:"invite_url"`
	InviteQR    string       `json:"invite_qr"`
	Output      string       `json:"output"`
	OutputID    string       `json:"output_id"`
	OutputReady bool         `json:"output_ready"`
	Now         *NowPlaying  `json:"now"`
	Queue       []QueueEntry `json:"queue"`
}

// RoomState is everything one guest room render needs, read at one revision.
// Revision is a decimal string: compare it as a bigint, never as a float. Queue
// is always an array, now is null when nothing plays, and MissingLyrics names
// only the caller's own songs that have no lyrics yet.
type RoomState struct {
	Revision      string       `json:"revision"`
	Name          string       `json:"name"`
	State         string       `json:"state"`
	BoostSpent    bool         `json:"boost_spent"`
	Now           *NowPlaying  `json:"now"`
	Queue         []QueueEntry `json:"queue"`
	MissingLyrics []string     `json:"missing_lyrics"`
}

// StagePlayback is the named playback event on the stage stream. It can
// change without a party revision bump. An unavailable sample has no position.
type StagePlayback struct {
	Revision  string  `json:"revision"`
	PlayID    string  `json:"play_id"`
	Available bool    `json:"available"`
	Playing   bool    `json:"playing"`
	Position  float64 `json:"position"`
	SampledAt int64   `json:"sampled_at"`
}

// StageState is one snapshot of the room display. Revision, PlayID, LyricsRevision
// and CursorRevision are decimal strings: the stage compares them exactly and
// keys the track's lifetime by PlayID, never by a rounded number. Position is
// the playback anchor in seconds, sampled_at the moment it was read in Unix
// milliseconds. Lyrics are the generated lyric payload, resent only when the
// caller does not already show that attempt's lyrics; omitted means unchanged.
// QrX/QrY/QrSize are the host's saved invite placement, -1 until dragged.
type StageState struct {
	Revision       string          `json:"revision"`
	PlayID         string          `json:"play_id"`
	State          string          `json:"state"`
	Playing        bool            `json:"playing"`
	Position       float64         `json:"position"`
	SampledAt      int64           `json:"sampled_at"`
	Output         string          `json:"output"`
	QR             string          `json:"qr"`
	QRX            int             `json:"qr_x"`
	QRY            int             `json:"qr_y"`
	QRSize         int             `json:"qr_size"`
	Idle           *StageIdle      `json:"idle"`
	Track          *StageTrack     `json:"track"`
	LyricsRevision string          `json:"lyrics_revision"`
	Lyrics         *lyrics.Payload `json:"lyrics,omitempty"`
	Manual         bool            `json:"manual"`
	Cursor         int             `json:"cursor"`
	CursorRevision string          `json:"cursor_revision"`
	Queue          []StageQueue    `json:"queue"`
}

// StageIdle is the join screen while nothing plays: the invite and its QR.
type StageIdle struct {
	JoinURL string `json:"join_url"`
	QR      string `json:"qr"`
}

// StageTrack is the song on the room output, as the display shows it.
type StageTrack struct {
	Title      string `json:"title"`
	Artist     string `json:"artist"`
	Requester  string `json:"requester"`
	DurationMs int64  `json:"duration_ms"`
	CoverURL   string `json:"cover_url"`
}

// StageQueue is one queue row on the display: play order, and which row is the
// song now playing. Rows never carry guest capabilities.
type StageQueue struct {
	Name     string `json:"name"`
	Title    string `json:"title"`
	Artist   string `json:"artist"`
	CoverURL string `json:"cover_url"`
	Boosted  bool   `json:"boosted"`
	Current  bool   `json:"current"`
	Position int    `json:"position"`
}

// StageQRRequest carries where the host left the invite QR, in stage pixels.
// Size is the box edge; Go rejects a placement off any plausible screen.
type StageQRRequest struct {
	X    int `json:"x"`
	Y    int `json:"y"`
	Size int `json:"size"`
}
