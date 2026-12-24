-- The user an app's container runs as, uid or uid:gid; '' for the image's own.
ALTER TABLE apps ADD COLUMN run_user TEXT NOT NULL DEFAULT '';
