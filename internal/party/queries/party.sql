-- name: CurrentParty :one
SELECT id, invite, state, current_entry, active_play, revision, lyric_line, cursor_rev
FROM party
ORDER BY id DESC
LIMIT 1;

-- name: PartyByID :one
SELECT id, invite, state, current_entry, active_play, revision, lyric_line, cursor_rev
FROM party
WHERE id = ?;

-- name: PartyByInvite :one
SELECT id, invite, state, current_entry, active_play, revision, lyric_line, cursor_rev
FROM party
WHERE invite = ?;

-- name: CreateParty :exec
INSERT INTO party (invite, revision) VALUES (?, (SELECT value FROM revision));

-- name: SetPartyRevision :exec
UPDATE party SET revision = (SELECT value FROM revision) WHERE party.id = ?;

-- name: SetPartyState :exec
UPDATE party SET state = ? WHERE id = ?;

-- name: PauseRunningParty :exec
UPDATE party
SET state = 'paused', active_play = active_play + 1, revision = (SELECT value FROM revision)
WHERE state = 'running';

-- name: StartNextEntry :exec
UPDATE party
SET state = ?, current_entry = ?, active_play = active_play + 1,
    lyric_line = 0, cursor_rev = cursor_rev + 1
WHERE id = ?;

-- name: ClearCurrentEntry :exec
UPDATE party
SET state = 'idle', current_entry = NULL, active_play = active_play + 1,
    lyric_line = 0, cursor_rev = cursor_rev + 1
WHERE id = ?;

-- name: BumpActivePlay :exec
UPDATE party
SET active_play = active_play + 1, lyric_line = 0, cursor_rev = cursor_rev + 1
WHERE id = ?;

-- name: SetLyricLine :exec
UPDATE party SET lyric_line = ?, cursor_rev = cursor_rev + 1 WHERE id = ?;

-- name: ResetLyricLine :exec
UPDATE party SET lyric_line = 0, cursor_rev = cursor_rev + 1
WHERE id = ? AND current_entry = ?;

-- name: PartyCursor :one
SELECT lyric_line, cursor_rev, current_entry FROM party WHERE id = ?;

-- name: BumpRevision :exec
UPDATE revision SET value = value + 1;

-- name: Revision :one
SELECT value FROM revision WHERE id = 1;

-- name: DeleteParty :exec
DELETE FROM party WHERE id = ?;
