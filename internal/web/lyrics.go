package web

import (
	"encoding/json"
	"strings"

	"quackster/internal/lyrics"
	"quackster/internal/party"
)

func entryLyrics(e *party.Entry) lyrics.Payload {
	if e.LyricText != "" {
		return lyrics.Payload{Status: lyrics.PlainOnly, Plain: e.LyricText}
	}
	if e.LyricJSON != "" {
		var p lyrics.Payload
		if err := json.Unmarshal([]byte(e.LyricJSON), &p); err == nil {
			if p.Credit == "" {
				p.Credit = e.LyricCredit
			}
			return p
		}
	}
	status := e.LyricStatus
	if status == "" {
		status = lyrics.LookingUp
	}
	return lyrics.Payload{Status: status}
}

// lyricState names what the queue shows about a song's lyrics: synced when the
// stage has timings, plain when only text exists, missing when the requester can
// still paste them, and blank while the lookup runs or the song is instrumental.
func lyricState(e *party.Entry) string {
	switch entryLyrics(e).Status {
	case lyrics.Timed:
		return "synced"
	case lyrics.PlainOnly:
		return "plain"
	case lyrics.NotFound, lyrics.LookupFailed:
		return "missing"
	}
	return ""
}

// linesOf returns a plain-lyric entry's lines for the manual cursor. Pasted text
// was validated when it was stored, so reading it back must not re-apply the
// paste caps: the stage splits the same text, and the line counts must match.
func linesOf(e *party.Entry) []string {
	if e == nil {
		return nil
	}
	payload := entryLyrics(e)
	if payload.Status != lyrics.PlainOnly {
		return nil
	}
	var lines []string
	for _, line := range strings.Split(payload.Plain, "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return lines
}
