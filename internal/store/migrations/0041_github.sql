-- Apps built from a GitHub repository. github is the source as JSON (installation, repository, branch, paths,
-- commit, and the user who proved to GitHub that they can read it), '' for the other apps.
ALTER TABLE apps ADD COLUMN github TEXT NOT NULL DEFAULT '';
-- How the deployment of the current generation of such an app goes: pending, success or failure.
ALTER TABLE apps ADD COLUMN github_state TEXT NOT NULL DEFAULT '';
ALTER TABLE app_versions ADD COLUMN github TEXT NOT NULL DEFAULT '';

-- The GitHub account a user connected. token_sealed holds the tokens GitHub gave for them, as sealed JSON.
CREATE TABLE github_users (
    user_id      INTEGER PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    login        TEXT NOT NULL,
    token_sealed TEXT NOT NULL
);

-- The webhook deliveries already handled: GitHub, or someone who saw one, may send it again.
CREATE TABLE github_deliveries (
    id          TEXT PRIMARY KEY,
    received_at INTEGER NOT NULL
);
