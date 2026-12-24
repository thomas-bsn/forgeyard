-- The volumes of an app carry its id on its node. SQLite gives the id of a deleted app to the next one, which
-- could then mount what the first left on a node that was offline. app_ids remembers the highest id ever given.
CREATE TABLE app_ids (last INTEGER NOT NULL);

-- Every place that remembers an app id. The ids of the apps already deleted are not known: an instance in use
-- skips a thousand of them.
INSERT INTO app_ids (last)
SELECT max(
    (SELECT coalesce(max(id), 0) FROM apps),
    (SELECT coalesce(max(resource_id), 0) FROM resource_members WHERE resource_kind = 'app'),
    (SELECT coalesce(max(change_resource_id), 0) FROM bind_requests WHERE change_resource_type = 'app')
) + CASE WHEN EXISTS (SELECT 1 FROM users) THEN 1000 ELSE 0 END;

CREATE TRIGGER apps_last_id AFTER INSERT ON apps
BEGIN
    UPDATE app_ids SET last = max(last, NEW.id);
END;

-- A GitHub delivery is kept with what it says (event is its kind, body the part Forgeyard reads) until it is
-- handled, then both are emptied: a server that stops in between handles it at its next start.
ALTER TABLE github_deliveries ADD COLUMN event TEXT NOT NULL DEFAULT '';
ALTER TABLE github_deliveries ADD COLUMN body TEXT NOT NULL DEFAULT '';
