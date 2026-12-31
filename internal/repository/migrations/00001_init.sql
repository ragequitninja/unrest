-- +goose Up
-- History, sizes and what is under way: what a server can lose and still
-- have its backups. Times are UTC, fixed-width RFC 3339 with nanoseconds, so
-- they compare as text.

-- Single documents, as JSON: queue (the run going and those waiting, for the
-- next start), upkeep (what the schedule counts from, and what tidy-ups,
-- checks and repairs have still to do), restores (the restores of apps going
-- or cut short), halves (the restores of files that didn't end well),
-- apps_never (Docker's own data).
CREATE TABLE documents (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

-- What runs learned at each destination, as JSON, and when it last answered.
CREATE TABLE destinations (
    id        TEXT PRIMARY KEY,
    last_seen TEXT,
    figures   TEXT NOT NULL
);

-- What each app in a backup brought when Docker last listed it, as JSON, read
-- when Docker can't say.
CREATE TABLE kept_apps (
    id   TEXT PRIMARY KEY,
    app  TEXT NOT NULL,
    seen TEXT NOT NULL
);

-- The finished runs, Activity's history, in the order they finished (seq).
-- at is when a run is listed at: when it started, or was queued. steps,
-- carried and restore are JSON. run_key, again and unreachable are the
-- runner's own: what keeps a run from being queued twice, a run queued
-- again after a shutdown, and a backup that failed for want of its
-- destination.
CREATE TABLE runs (
    seq              INTEGER PRIMARY KEY,
    id               TEXT    NOT NULL UNIQUE,
    kind             TEXT    NOT NULL,
    state            TEXT    NOT NULL,
    run_trigger      TEXT    NOT NULL,
    job_id           TEXT    NOT NULL DEFAULT '',
    job_name         TEXT    NOT NULL DEFAULT '',
    destination_id   TEXT    NOT NULL DEFAULT '',
    destination_name TEXT    NOT NULL DEFAULT '',
    from_id          TEXT    NOT NULL DEFAULT '',
    from_name        TEXT    NOT NULL DEFAULT '',
    first_backup     BOOLEAN NOT NULL DEFAULT FALSE,
    full_read        BOOLEAN NOT NULL DEFAULT FALSE,
    queued           TEXT    NOT NULL,
    started          TEXT,
    finished         TEXT,
    at               TEXT    NOT NULL,
    added            INTEGER NOT NULL DEFAULT 0,
    files_new        INTEGER NOT NULL DEFAULT 0,
    files_changed    INTEGER NOT NULL DEFAULT 0,
    unreadable       INTEGER NOT NULL DEFAULT 0,
    carried          TEXT    NOT NULL DEFAULT '[]',
    copied           INTEGER NOT NULL DEFAULT 0,
    sent             INTEGER NOT NULL DEFAULT 0,
    removed          INTEGER NOT NULL DEFAULT 0,
    freed            INTEGER NOT NULL DEFAULT 0,
    unused           INTEGER NOT NULL DEFAULT 0,
    downloaded       INTEGER NOT NULL DEFAULT 0,
    percent          INTEGER NOT NULL DEFAULT 0,
    read_bytes       INTEGER NOT NULL DEFAULT 0,
    damaged          INTEGER NOT NULL DEFAULT 0,
    restore          TEXT,
    detail           TEXT    NOT NULL DEFAULT '',
    steps            TEXT    NOT NULL DEFAULT '[]',
    run_key          TEXT    NOT NULL DEFAULT '',
    again            BOOLEAN NOT NULL DEFAULT FALSE,
    unreachable      BOOLEAN NOT NULL DEFAULT FALSE
);
CREATE INDEX runs_at ON runs (at, id);
CREATE INDEX runs_job ON runs (kind, job_id);
CREATE INDEX runs_destination ON runs (destination_id, kind);

-- A run's details, kept for fewer runs than the history: the files it
-- couldn't read, those a check found damaged, and its log, each JSON. They
-- are read and dropped whole, with the run's line.
CREATE TABLE run_details (
    run_id           TEXT PRIMARY KEY REFERENCES runs (id) ON DELETE CASCADE,
    unreadable_files TEXT NOT NULL,
    damaged_files    TEXT NOT NULL,
    log              TEXT NOT NULL
);

-- What each folder held when last measured.
CREATE TABLE folder_sizes (
    path     TEXT    PRIMARY KEY,
    bytes    INTEGER NOT NULL,
    files    INTEGER NOT NULL,
    measured TEXT    NOT NULL
);

-- When each item needing attention without a time of its own was first
-- seen.
CREATE TABLE attention (
    id    TEXT PRIMARY KEY,
    since TEXT NOT NULL
);

-- The notifications raised and not resolved, by key: what each said.
CREATE TABLE notifications (
    key  TEXT PRIMARY KEY,
    said TEXT NOT NULL
);
