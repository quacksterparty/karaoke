-- name: CountActiveTrack :one
SELECT COUNT(*) FROM entry
WHERE party_id = ? AND provider = ? AND track_id = ? AND state IN ('waiting', 'current');

-- name: CountWaitingForGuest :one
SELECT COUNT(*) FROM entry
WHERE party_id = ? AND guest_id = ? AND state = 'waiting';

-- name: CreateEntry :one
INSERT INTO entry (party_id, guest_id, provider, track_id, title, artist, album, duration_ms, cover_url, lyric_status)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'looking_up')
RETURNING id;

-- name: EntryByID :one
SELECT e.id, e.party_id, e.guest_id, g.name AS guest_name, e.provider, e.track_id, e.title,
       e.artist, e.album, e.duration_ms, e.cover_url, e.lyric_text, e.lyric_status,
       e.lyric_json, e.lyric_credit, e.lyric_rev, e.state, e.boost_seq
FROM entry e
JOIN guest g ON g.id = e.guest_id
WHERE e.id = ?;

-- name: Queue :many
SELECT e.id, e.party_id, e.guest_id, g.name AS guest_name, e.provider, e.track_id, e.title,
       e.artist, e.album, e.duration_ms, e.cover_url, e.lyric_text, e.lyric_status,
       e.lyric_json, e.lyric_credit, e.lyric_rev, e.state, e.boost_seq
FROM entry e
JOIN guest g ON g.id = e.guest_id
WHERE e.party_id = ? AND e.state IN ('waiting', 'current')
ORDER BY (e.state = 'current') DESC, (e.boost_seq IS NULL), e.boost_seq, e.id;

-- name: EntryOfParty :one
SELECT e.id, e.party_id, e.guest_id, g.name AS guest_name, e.provider, e.track_id, e.title,
       e.artist, e.album, e.duration_ms, e.cover_url, e.lyric_text, e.lyric_status,
       e.lyric_json, e.lyric_credit, e.lyric_rev, e.state, e.boost_seq
FROM entry e
JOIN guest g ON g.id = e.guest_id
WHERE e.id = ? AND e.party_id = ?;

-- name: CurrentEntry :one
SELECT e.id, e.party_id, e.guest_id, g.name AS guest_name, e.provider, e.track_id, e.title,
       e.artist, e.album, e.duration_ms, e.cover_url, e.lyric_text, e.lyric_status,
       e.lyric_json, e.lyric_credit, e.lyric_rev, e.state, e.boost_seq
FROM entry e
JOIN guest g ON g.id = e.guest_id
WHERE e.party_id = ? AND e.state = 'current';

-- name: NextWaiting :one
SELECT e.id, e.party_id, e.guest_id, g.name AS guest_name, e.provider, e.track_id, e.title,
       e.artist, e.album, e.duration_ms, e.cover_url, e.lyric_text, e.lyric_status,
       e.lyric_json, e.lyric_credit, e.lyric_rev, e.state, e.boost_seq
FROM entry e
JOIN guest g ON g.id = e.guest_id
WHERE e.party_id = ? AND e.state = 'waiting'
ORDER BY (e.boost_seq IS NULL), e.boost_seq, e.id
LIMIT 1;

-- name: EntryOwner :one
SELECT guest_id, party_id, state FROM entry WHERE id = ?;

-- name: BoostEntry :exec
UPDATE entry
SET boost_seq = (SELECT COALESCE(MAX(e2.boost_seq), 0) + 1 FROM entry e2 WHERE e2.party_id = ?)
WHERE entry.id = ?;

-- name: RemoveEntry :execrows
UPDATE entry SET state = 'removed'
WHERE id = ? AND party_id = ? AND state = 'waiting' AND (guest_id = ? OR sqlc.arg(host));

-- name: FinishCurrentEntry :exec
UPDATE entry SET state = ? WHERE party_id = ? AND state = 'current';

-- name: MarkEntryCurrent :exec
UPDATE entry SET state = 'current' WHERE id = ?;

-- name: AttachLyrics :execrows
UPDATE entry
SET lyric_status = ?, lyric_json = ?, lyric_credit = ?, lyric_rev = lyric_rev + 1
WHERE id = ? AND party_id = ? AND lyric_text = ''
  AND (lyric_status = 'looking_up' OR lyric_status = 'lookup_failed');

-- name: PasteLyrics :execrows
UPDATE entry
SET lyric_text = ?, lyric_status = 'plain_only', lyric_json = '', lyric_credit = '',
    lyric_rev = lyric_rev + 1
WHERE id = ? AND party_id = ?;

-- name: EntryLyricStatus :one
SELECT lyric_status FROM entry WHERE id = ? AND party_id = ?;
