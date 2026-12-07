-- name: CreateSession :exec
INSERT INTO session (token_hash, kind, party_id, guest_id) VALUES (?, ?, ?, ?);

-- name: SessionByToken :one
-- coalesce keeps a host session (no guest row) scanable into the non-null bool
SELECT s.kind, s.party_id, s.guest_id, g.name, COALESCE(g.boost_spent, 0) AS boost_spent
FROM session s
LEFT JOIN guest g ON g.id = s.guest_id
WHERE s.token_hash = ?;

-- name: DeletePartySessions :exec
DELETE FROM session WHERE party_id = ?;
