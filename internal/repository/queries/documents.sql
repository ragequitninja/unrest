-- name: GetDocument :one
SELECT value FROM documents WHERE key = ?;

-- name: SetDocument :exec
INSERT INTO documents (key, value) VALUES (?, ?)
ON CONFLICT (key) DO UPDATE SET value = excluded.value;

-- name: DeleteDocument :exec
DELETE FROM documents WHERE key = ?;
