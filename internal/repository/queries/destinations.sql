-- name: ListDestinations :many
SELECT * FROM destinations;

-- name: SetDestination :exec
INSERT INTO destinations (id, last_seen, figures) VALUES (?, ?, ?)
ON CONFLICT (id) DO UPDATE SET last_seen = excluded.last_seen, figures = excluded.figures;

-- name: DeleteDestination :exec
DELETE FROM destinations WHERE id = ?;
