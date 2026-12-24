-- The versions of a standalone app that really went online, to go back to one. Its configuration is copied
-- as it ran, variables sealed as in apps; image_digest is what the node ran: repo@sha256:… for a pulled
-- image, the image's ID on node_id for one built from a Dockerfile. Only the latest are kept.
CREATE TABLE app_versions (
    id           INTEGER PRIMARY KEY,
    app_id       INTEGER NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    generation   INTEGER NOT NULL, -- the app's generation when it was last seen online
    node_id      INTEGER NOT NULL,
    image        TEXT NOT NULL,
    dockerfile   TEXT NOT NULL,
    image_digest TEXT NOT NULL,
    port         INTEGER NOT NULL,
    env_sealed   TEXT NOT NULL,
    memory_mb    INTEGER NOT NULL,
    cpu_millis   INTEGER NOT NULL,
    volumes      TEXT NOT NULL,
    gpu          TEXT NOT NULL,
    run_user     TEXT NOT NULL,
    deployed_by  INTEGER REFERENCES users (id) ON DELETE SET NULL,
    online_at    INTEGER NOT NULL
);

CREATE INDEX app_versions_app_id ON app_versions (app_id, id);

-- The exact image an app runs after going back to a version (see image_digest), '' to follow image.
ALTER TABLE apps ADD COLUMN pinned_image TEXT NOT NULL DEFAULT '';
-- Who asked for the current generation, NULL for the apps deployed before versions were kept.
ALTER TABLE apps ADD COLUMN deployed_by INTEGER REFERENCES users (id) ON DELETE SET NULL;
