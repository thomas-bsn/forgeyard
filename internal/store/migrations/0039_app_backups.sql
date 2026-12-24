-- Backup policies also cover the volumes of an app outside projects, named by their path in its container.
-- The restores are copied before the old tables go: dropping backup_policies first would cascade to them.
CREATE TABLE backup_policies_new (
    id             INTEGER PRIMARY KEY,
    stack_id       INTEGER REFERENCES stacks (id) ON DELETE CASCADE,
    app_id         INTEGER REFERENCES apps (id) ON DELETE CASCADE,
    volume         TEXT NOT NULL, -- its name in the compose file, or its path in the app's container
    schedule       TEXT NOT NULL CHECK (schedule IN ('hourly', 'daily')),
    hour           INTEGER NOT NULL DEFAULT 3, -- daily: the hour it runs at, server time
    keep           INTEGER NOT NULL DEFAULT 7, -- the last snapshots kept
    enabled        INTEGER NOT NULL DEFAULT 1,
    last_run_at    INTEGER NOT NULL DEFAULT 0,
    last_status    TEXT NOT NULL DEFAULT '', -- running, ok, error
    last_error     TEXT NOT NULL DEFAULT '',
    last_snapshot  TEXT NOT NULL DEFAULT '',
    created_at     INTEGER NOT NULL,
    CHECK ((stack_id IS NULL) != (app_id IS NULL)),
    UNIQUE (stack_id, volume),
    UNIQUE (app_id, volume)
);
INSERT INTO backup_policies_new (id, stack_id, volume, schedule, hour, keep, enabled, last_run_at, last_status, last_error, last_snapshot, created_at)
SELECT id, stack_id, volume, schedule, hour, keep, enabled, last_run_at, last_status, last_error, last_snapshot, created_at FROM backup_policies;

CREATE TABLE backup_restores_new (
    id          INTEGER PRIMARY KEY,
    policy_id   INTEGER NOT NULL REFERENCES backup_policies_new (id) ON DELETE CASCADE,
    snapshot    TEXT NOT NULL,
    volume      TEXT NOT NULL, -- the new Docker volume
    status      TEXT NOT NULL DEFAULT 'running', -- running, ok, error
    error       TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL,
    -- node_id: where the volume is, as an app may change node without it. NULL before this column.
    node_id     INTEGER REFERENCES nodes (id) ON DELETE SET NULL
);
INSERT INTO backup_restores_new (id, policy_id, snapshot, volume, status, error, created_at)
SELECT id, policy_id, snapshot, volume, status, error, created_at FROM backup_restores;

DROP TABLE backup_restores;
DROP TABLE backup_policies;
ALTER TABLE backup_policies_new RENAME TO backup_policies;
ALTER TABLE backup_restores_new RENAME TO backup_restores;

-- volume_overrides: node → path → the Docker volume used instead of the app's own, after a restored one was
-- put in its place (JSON object). By node: a volume does not follow the app to another one.
ALTER TABLE apps ADD COLUMN volume_overrides TEXT NOT NULL DEFAULT '{}';

-- backup_key marks an app's snapshots: SQLite gives a deleted app's id to a new app, which must not get its
-- backups.
ALTER TABLE apps ADD COLUMN backup_key TEXT NOT NULL DEFAULT '';
UPDATE apps SET backup_key = lower(hex(randomblob(16)));
CREATE TRIGGER apps_backup_key AFTER INSERT ON apps
BEGIN
    UPDATE apps SET backup_key = lower(hex(randomblob(16))) WHERE id = NEW.id;
END;
