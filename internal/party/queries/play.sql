-- name: SavePlayTarget :exec
INSERT INTO play_target (id, play_id, item_id) VALUES (1, ?, ?)
ON CONFLICT (id) DO UPDATE SET play_id = excluded.play_id, item_id = excluded.item_id;

-- name: PlayTarget :one
SELECT play_id, item_id FROM play_target WHERE id = 1;
