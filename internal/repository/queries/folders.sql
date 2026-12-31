-- name: ListFolderSizes :many
SELECT * FROM folder_sizes;

-- name: SetFolderSize :exec
INSERT INTO folder_sizes (path, bytes, files, measured) VALUES (?, ?, ?, ?)
ON CONFLICT (path) DO UPDATE SET bytes = excluded.bytes, files = excluded.files, measured = excluded.measured;
