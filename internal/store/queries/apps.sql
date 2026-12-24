-- name: CreateApp :one
INSERT INTO apps (id, name, owner_id, node_id, kind, image, dockerfile, github, port, env_sealed, memory_mb, cpu_millis, volumes, gpu, run_user, deployed_by, created_at, updated_at)
VALUES ((SELECT last + 1 FROM app_ids), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetApp :one
SELECT * FROM apps WHERE id = ?;

-- name: ListApps :many
SELECT sqlc.embed(apps), users.display_name AS owner_name, users.apps_suspended AS owner_suspended, nodes.name AS node_name
FROM apps
JOIN users ON users.id = apps.owner_id
JOIN nodes ON nodes.id = apps.node_id
ORDER BY apps.name;

-- name: ListAppsByOwner :many
SELECT sqlc.embed(apps), users.display_name AS owner_name, users.apps_suspended AS owner_suspended, nodes.name AS node_name
FROM apps
JOIN users ON users.id = apps.owner_id
JOIN nodes ON nodes.id = apps.node_id
WHERE apps.owner_id = ?
ORDER BY apps.name;

-- name: ListAppsByUser :many
SELECT sqlc.embed(apps), users.display_name AS owner_name, users.apps_suspended AS owner_suspended, nodes.name AS node_name
FROM apps
JOIN users ON users.id = apps.owner_id
JOIN nodes ON nodes.id = apps.node_id
WHERE apps.owner_id = sqlc.arg(user_id)
   OR EXISTS (
        SELECT 1 FROM resource_members m
        WHERE m.user_id = sqlc.arg(user_id)
          AND ((m.resource_kind = 'app' AND m.resource_id = apps.id)
            OR (m.resource_kind = 'stack' AND apps.stack_id != 0 AND m.resource_id = apps.stack_id)))
ORDER BY apps.name;

-- name: ListAppsByNode :many
SELECT * FROM apps WHERE node_id = ? ORDER BY id;

-- name: CountAppsByNode :many
SELECT node_id, COUNT(*) AS count FROM apps GROUP BY node_id;

-- name: NodeReservations :one
-- What the apps of a node reserve, stopped ones included, and the ones leaving it. Without a memory limit
-- of its own (0), an app gets the agent's default.
SELECT CAST(COALESCE(SUM(CASE memory_mb WHEN 0 THEN 512 ELSE memory_mb END), 0) AS INTEGER) AS memory_mb,
    CAST(COALESCE(SUM(cpu_millis), 0) AS INTEGER) AS cpu_millis
FROM apps WHERE node_id = ?1 OR moving_from = ?1;

-- name: UpdateAppConfig :one
UPDATE apps SET image = ?, dockerfile = ?, github = ?, port = ?, env_sealed = ?, memory_mb = ?, cpu_millis = ?, volumes = ?, gpu = ?, run_user = ?, pinned_image = ?, deployed_by = ?, generation = generation + 1, updated_at = ?
WHERE id = ?
RETURNING *;

-- name: SetAppVolumeOverrides :one
UPDATE apps SET volume_overrides = ?, updated_at = ? WHERE id = ? RETURNING *;

-- name: SetAppRunning :one
UPDATE apps SET running = ?, generation = generation + ?, updated_at = ? WHERE id = ? RETURNING *;

-- name: SetAppDeployment :exec
UPDATE apps SET pinned_image = ?, deployed_by = ? WHERE id = ?;

-- name: SetAppDNSName :exec
UPDATE apps SET dns_name = ? WHERE id = ?;

-- name: DeleteApp :exec
DELETE FROM apps WHERE id = ?;

-- name: UpdateNodeIngress :one
UPDATE nodes SET public_ip = ?, ingress_mode = ?, ingress_http_port = ?, relayed = ? WHERE id = ? RETURNING *;

-- name: AppExistsByName :one
SELECT EXISTS (SELECT 1 FROM apps WHERE name = ? AND kind = 'web');

-- name: ListAppsByOwnerID :many
SELECT * FROM apps WHERE owner_id = ? ORDER BY id;

-- name: StopAppsByOwner :exec
UPDATE apps SET running = 0, updated_at = ? WHERE owner_id = ?;

-- name: SetAppPublic :exec
UPDATE apps SET public = ? WHERE id = ?;

-- name: ListPublicAppsByOwner :many
SELECT * FROM apps WHERE owner_id = ? AND public = 1 ORDER BY name;

-- name: SetAppLogo :exec
UPDATE apps SET logo_mode = ?, logo_color = ?, logo_updated_at = ? WHERE id = ?;

-- name: PutAppLogoImage :exec
INSERT INTO app_logos (app_id, content_type, data) VALUES (?, ?, ?)
ON CONFLICT (app_id) DO UPDATE SET content_type = excluded.content_type, data = excluded.data;

-- name: GetAppLogoImage :one
SELECT * FROM app_logos WHERE app_id = ?;

-- name: DeleteAppLogoImage :exec
DELETE FROM app_logos WHERE app_id = ?;

-- name: GetImageLogo :one
SELECT * FROM image_logos WHERE repo = ?;

-- name: PutImageLogo :exec
INSERT INTO image_logos (repo, found, content_type, data, fetched_at) VALUES (?, ?, ?, ?, ?)
ON CONFLICT (repo) DO UPDATE SET found = excluded.found, content_type = excluded.content_type,
    data = excluded.data, fetched_at = excluded.fetched_at;

-- name: SuspendCrashingApp :one
UPDATE apps SET running = 0, crash_suspended = 1, updated_at = ? WHERE id = ? AND running = 1 RETURNING *;

-- name: ClearCrashSuspension :exec
UPDATE apps SET crash_suspended = 0 WHERE id = ?;

-- name: ListAppsForNode :many
-- The apps a node runs: its own, and the ones leaving it for another node.
SELECT * FROM apps WHERE node_id = ?1 OR moving_from = ?1 ORDER BY id;

-- name: MoveApp :one
UPDATE apps SET moving_from = ?, node_id = ?, moved_at = ?, updated_at = ? WHERE id = ? RETURNING *;

-- name: FinishMove :one
UPDATE apps SET moving_from = 0 WHERE id = ? AND moving_from != 0 RETURNING *;

-- name: GetAppByName :one
SELECT * FROM apps WHERE name = ?;
