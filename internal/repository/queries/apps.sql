-- name: ListKeptApps :many
SELECT * FROM kept_apps ORDER BY id;

-- name: SetKeptApp :exec
INSERT INTO kept_apps (id, app, seen) VALUES (?, ?, ?)
ON CONFLICT (id) DO UPDATE SET app = excluded.app, seen = excluded.seen;
