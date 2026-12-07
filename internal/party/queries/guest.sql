-- name: GuestByID :one
SELECT id, party_id, name, boost_spent FROM guest WHERE id = ?;

-- name: GuestByName :one
SELECT id, party_id, name, boost_spent FROM guest WHERE party_id = ? AND name_key = ?;

-- name: CreateGuest :exec
INSERT INTO guest (party_id, name, name_key) VALUES (?, ?, ?);

-- name: MarkBoostSpent :exec
UPDATE guest SET boost_spent = 1 WHERE id = ?;

-- name: GuestBoostSpent :one
SELECT boost_spent FROM guest WHERE id = ? AND party_id = ?;
