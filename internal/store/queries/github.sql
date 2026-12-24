-- name: ListGithubApps :many
SELECT * FROM apps WHERE github != '' ORDER BY id;

-- name: SetAppGithub :execrows
-- Nothing when the app changed since it was read.
UPDATE apps SET github = sqlc.arg(github), image = sqlc.arg(image) WHERE id = sqlc.arg(id) AND generation = sqlc.arg(generation) AND running = sqlc.arg(was_running);

-- name: SetAppGithubState :execrows
-- A commit that went online stays deployed, whatever happens to its containers later.
UPDATE apps SET github_state = sqlc.arg(state) WHERE id = sqlc.arg(id) AND generation = sqlc.arg(generation) AND github != ''
  AND (github_state != sqlc.arg(state) OR sqlc.arg(state) = 'pending')
  AND (github_state != 'success' OR sqlc.arg(state) != 'failure');

-- name: GetGithubUser :one
SELECT * FROM github_users WHERE user_id = ?;

-- name: PutGithubUser :exec
INSERT INTO github_users (user_id, login, token_sealed) VALUES (?, ?, ?)
ON CONFLICT (user_id) DO UPDATE SET login = excluded.login, token_sealed = excluded.token_sealed;

-- name: DeleteGithubUser :exec
DELETE FROM github_users WHERE user_id = ?;

-- name: DeleteGithubUsers :exec
DELETE FROM github_users;

-- name: AddGithubDelivery :execrows
-- Nothing when it was already handled; one that never was may be sent again.
INSERT INTO github_deliveries (id, received_at, event, body) VALUES (?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET received_at = excluded.received_at WHERE github_deliveries.event != '';

-- name: GithubDeliveryHandled :exec
UPDATE github_deliveries SET event = '', body = '' WHERE id = ?;

-- name: ListGithubDeliveriesToHandle :many
SELECT * FROM github_deliveries WHERE event != '' ORDER BY received_at;

-- name: PruneGithubDeliveries :exec
DELETE FROM github_deliveries WHERE received_at < ?;
