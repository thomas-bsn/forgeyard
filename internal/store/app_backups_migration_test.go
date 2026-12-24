package store

import (
	"database/sql"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestAppBackupsMigrationKeepsRestores upgrades a database that already has backups: rebuilding their tables
// must lose neither the policies nor the restores that cascade from them.
func TestAppBackupsMigrationKeepsRestores(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	old.SetMaxOpenConns(1)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := old.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	exec(`CREATE TABLE schema_migrations (name TEXT PRIMARY KEY)`)
	names, _ := fs.Glob(migrations, "migrations/*.sql")
	sort.Strings(names)
	for _, p := range names {
		name := strings.TrimPrefix(p, "migrations/")
		if name >= "0039" {
			break
		}
		script, err := migrations.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(script))
		exec(`INSERT INTO schema_migrations (name) VALUES (?)`, name)
	}
	exec(`INSERT INTO users (id, username, password_hash, display_name, role, created_at) VALUES (1, 'boss', 'x', 'Boss', 'superadmin', 1)`)
	exec(`INSERT INTO nodes (id, name, status, created_at) VALUES (1, 'nas', 'active', 1)`)
	exec(`INSERT INTO stacks (id, name, owner_id, node_id, compose, created_at, updated_at) VALUES (4, 'blog', 1, 1, '', 1, 1)`)
	exec(`INSERT INTO apps (id, name, owner_id, node_id, image, port, created_at, updated_at) VALUES (1, 'a', 1, 1, 'nginx', 80, 1, 1), (2, 'b', 1, 1, 'nginx', 80, 1, 1)`)
	exec(`INSERT INTO backup_policies (id, stack_id, volume, schedule, hour, keep, enabled, last_run_at, last_status, last_error, last_snapshot, created_at)
		VALUES (7, 4, 'pgdata', 'daily', 5, 9, 0, 11, 'error', 'boom', 'abcd', 10)`)
	exec(`INSERT INTO backup_restores (id, policy_id, snapshot, volume, status, error, created_at) VALUES (3, 7, 'abcd', 'forgeyard-stack-4-pgdata-x', 'ok', '', 12)`)
	old.Close()

	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	p, err := st.GetBackupPolicy(ctx, 7)
	if err != nil || p.StackID.Int64 != 4 || p.AppID.Valid || p.Volume != "pgdata" || p.Schedule != "daily" || p.Hour != 5 || p.Keep != 9 || p.Enabled != 0 ||
		p.LastRunAt != 11 || p.LastStatus != "error" || p.LastError != "boom" || p.LastSnapshot != "abcd" || p.CreatedAt != 10 {
		t.Fatalf("policy: %+v %v", p, err)
	}
	r, err := st.GetBackupRestore(ctx, 3)
	if err != nil || r.PolicyID != 7 || r.Snapshot != "abcd" || r.Volume != "forgeyard-stack-4-pgdata-x" || r.Status != "ok" || r.CreatedAt != 12 {
		t.Fatalf("restore: %+v %v", r, err)
	}
	a, _ := st.GetApp(ctx, 1)
	b, _ := st.GetApp(ctx, 2)
	if len(a.BackupKey) != 32 || a.BackupKey == b.BackupKey || a.VolumeOverrides != "{}" || a.Github != "" {
		t.Fatalf("existing apps: %+v %+v", a, b)
	}

	// The cascades still work on the rebuilt tables.
	if err := st.DeleteStack(ctx, 4); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetBackupRestore(ctx, 3); err != sql.ErrNoRows {
		t.Fatalf("restore of a deleted stack: %v", err)
	}
	var bad int
	if err := st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&bad); err != nil || bad != 0 {
		t.Fatalf("foreign keys: %d %v", bad, err)
	}
}
