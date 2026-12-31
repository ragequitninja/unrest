-- name: InsertRun :exec
INSERT INTO runs (id, kind, state, run_trigger, job_id, job_name, destination_id, destination_name,
    from_id, from_name, first_backup, full_read, queued, started, finished, at, added, files_new, files_changed, unreadable,
    carried, copied, sent, removed, freed, unused, downloaded, percent, read_bytes, damaged, restore, detail, steps,
    run_key, again, unreachable)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: AmendRun :exec
UPDATE runs SET state = ?, detail = ? WHERE id = ?;

-- name: GetRun :one
SELECT * FROM runs WHERE id = ?;

-- name: ListRuns :many
-- Activity's page: newest first, after the cursor. kinds is a JSON array,
-- empty for every kind; job_id is empty for every job.
SELECT * FROM runs
WHERE (CAST(sqlc.arg(kinds) AS TEXT) = '' OR kind IN (SELECT value FROM json_each(sqlc.arg(kinds))))
    AND (CAST(sqlc.arg(job_id) AS TEXT) = '' OR job_id = sqlc.arg(job_id))
    AND (CAST(sqlc.arg(before_at) AS TEXT) = '' OR at < sqlc.arg(before_at)
        OR at = sqlc.arg(before_at) AND id < CAST(sqlc.arg(before_id) AS TEXT))
ORDER BY at DESC, id DESC
LIMIT sqlc.arg(max);

-- name: LastRun :one
SELECT * FROM runs WHERE kind = ? AND job_id = ? ORDER BY seq DESC LIMIT 1;

-- name: CheckedSince :one
-- Whether the destination was checked again after the run at seq.
SELECT EXISTS (SELECT 1 FROM runs WHERE kind = 'check' AND destination_id = ? AND seq > ?);

-- name: BackedUp :one
SELECT EXISTS (
    SELECT 1 FROM runs
    WHERE kind = 'backup' AND job_id = ? AND destination_id = ? AND state IN ('done', 'warnings')
);

-- name: BackupsAdded :many
SELECT job_id, started, added FROM runs
WHERE kind = 'backup' AND destination_id = ? AND started IS NOT NULL
ORDER BY seq;

-- name: DeleteRunsBefore :exec
DELETE FROM runs WHERE at < ?;

-- name: DeleteRunsBeyond :exec
-- Keeps the newest runs, as many as the argument.
DELETE FROM runs WHERE seq <= (SELECT seq FROM runs ORDER BY seq DESC LIMIT 1 OFFSET ?);

-- name: InsertRunDetails :exec
INSERT INTO run_details (run_id, unreadable_files, damaged_files, log) VALUES (?, ?, ?, ?);

-- name: GetRunDetails :one
SELECT * FROM run_details WHERE run_id = ?;

-- name: DeleteRunDetailsBefore :exec
DELETE FROM run_details WHERE run_id IN (SELECT id FROM runs WHERE at < ?);

-- name: DeleteRunDetailsBeyond :exec
-- Keeps the details of the newest runs that have them, as many as the argument.
DELETE FROM run_details WHERE run_id NOT IN (
    SELECT d.run_id FROM run_details d JOIN runs r ON r.id = d.run_id ORDER BY r.seq DESC LIMIT ?
);
