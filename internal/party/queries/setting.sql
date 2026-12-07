-- name: Output :one
SELECT player_id, name FROM output WHERE id = 1;

-- name: SaveOutput :exec
INSERT INTO output (id, player_id, name) VALUES (1, ?, ?)
ON CONFLICT (id) DO UPDATE SET player_id = excluded.player_id, name = excluded.name;

-- name: ClearOutput :exec
DELETE FROM output WHERE id = 1;

-- name: Setting :one
SELECT value FROM setting WHERE key = ?;

-- name: SaveSetting :exec
INSERT INTO setting (key, value) VALUES (?, ?)
ON CONFLICT (key) DO UPDATE SET value = excluded.value;
