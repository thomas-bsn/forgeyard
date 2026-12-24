-- name: AddAppVersion :exec
INSERT INTO app_versions (app_id, generation, node_id, image, dockerfile, github, image_digest, port, env_sealed, memory_mb, cpu_millis, volumes, gpu, run_user, deployed_by, online_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: PruneAppVersions :exec
DELETE FROM app_versions
WHERE app_versions.app_id = ?1
  AND app_versions.id NOT IN (SELECT v.id FROM app_versions v WHERE v.app_id = ?1 ORDER BY v.id DESC LIMIT 10);

-- name: SetAppVersionOnline :exec
-- The same version came back online, after a restart or on another node.
UPDATE app_versions SET generation = ?, node_id = ? WHERE id = ?;

-- name: LatestAppVersion :one
SELECT * FROM app_versions WHERE app_id = ? ORDER BY id DESC LIMIT 1;

-- name: GetAppVersion :one
SELECT * FROM app_versions WHERE id = ? AND app_id = ?;

-- name: ListAppVersions :many
SELECT sqlc.embed(app_versions), CAST(COALESCE(users.display_name, '') AS TEXT) AS deployed_by_name
FROM app_versions
LEFT JOIN users ON users.id = app_versions.deployed_by
WHERE app_versions.app_id = ?
ORDER BY app_versions.id DESC;
