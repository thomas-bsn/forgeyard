package api

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thomas-bsn/forgeyard/internal/agentpb"
	"github.com/thomas-bsn/forgeyard/internal/store/db"
)

func withAppBackups(h *agentpb.Hello) { h.AppBackups = true }

// setupAppBackups is an instance with a backup storage and a node.
func setupAppBackups(t *testing.T, hello ...func(*agentpb.Hello)) (string, *Server, *http.Client, *fakeAgent) {
	t.Helper()
	ts, server := newTestServerWithHandle(t)
	admin := newClient()
	post(t, admin, ts.URL+"/api/setup", setupRequest{Token: testToken, InstanceName: "F", Username: "boss",
		Password: "a-long-enough-password", PublicURL: "https://forgeyard.example.com"})
	fa := connectFakeAgent(t, ts.URL, server, admin, "nas", hello...)
	fa.desired(t)
	if code := putJSON(t, admin, ts.URL+"/api/admin/settings/backups", backupSettings{Endpoint: "https://s3.example.com", Bucket: "backups", AccessKey: "AK", SecretKey: "SK"}, nil); code != http.StatusOK {
		t.Fatalf("storage: %d", code)
	}
	return ts.URL, server, admin, fa
}

func (f *fakeAgent) backupJob(t *testing.T) *agentpb.BackupJob {
	t.Helper()
	return f.next(t, func(m *agentpb.ServerMessage) bool { return m.GetBackupJob() != nil }).GetBackupJob()
}

func (f *fakeAgent) answer(res *agentpb.BackupResult) {
	f.stream.Send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_BackupResult{BackupResult: res}})
}

// restore asks for a restore, the node listing these snapshots under the volume's tag.
func (f *fakeAgent) restore(t *testing.T, c *http.Client, volURL, snapshot, tag string, listed ...string) int {
	t.Helper()
	code := make(chan int, 1)
	go func() { code <- post(t, c, volURL+"/restore", map[string]any{"snapshot": snapshot}).StatusCode }()
	job := f.backupJob(t)
	if job.GetOp() != "snapshots" || job.GetTag() != tag {
		t.Errorf("restoring without looking for the snapshot among the volume's: %s %s", job.GetOp(), job.GetTag())
	}
	res := &agentpb.BackupResult{Id: job.GetId()}
	for _, id := range listed {
		res.Snapshots = append(res.Snapshots, &agentpb.Snapshot{Id: id})
	}
	f.answer(res)
	return <-code
}

// readAppVolumes decodes into a fresh list: an omitted field must not keep its previous value.
func readAppVolumes(t *testing.T, c *http.Client, appURL string) []stackVolumeInfo {
	t.Helper()
	var vols []stackVolumeInfo
	if code := get(t, c, appURL+"/backups", &vols); code != http.StatusOK {
		t.Fatalf("volumes: %d", code)
	}
	return vols
}

// waitAppVolumes reads an app's volumes until ok accepts them: backups and restores run in the background.
func waitAppVolumes(t *testing.T, c *http.Client, appURL string, ok func([]stackVolumeInfo) bool) []stackVolumeInfo {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		vols := readAppVolumes(t, c, appURL)
		if ok(vols) {
			return vols
		}
		if time.Now().After(deadline) {
			t.Fatalf("volumes: %+v", vols)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

var dailyPolicy = map[string]any{"schedule": "daily", "hour": 3, "keep": 7, "enabled": true}

func TestAppBackupRestoreAndUse(t *testing.T) {
	base, server, admin, fa := setupAppBackups(t, withAppBackups)
	var app appResponse
	if code := postJSON(t, admin, base+"/api/apps", appInput{Name: "files", Image: "nginx", Port: 80, Volumes: []string{"/data", "/srv/data"}}, &app); code != http.StatusCreated {
		t.Fatalf("create: %d", code)
	}
	if o := fa.desired(t).GetApps()[0].GetVolumeOverrides(); len(o) != 0 {
		t.Fatalf("overrides of a new app: %v", o)
	}
	appURL := base + "/api/apps/" + itoa(app.ID)
	vols := readAppVolumes(t, admin, appURL)
	if len(vols) != 2 || vols[0].Name != "/data" || vols[0].Key == vols[1].Key || url.PathEscape(vols[0].Key) != vols[0].Key || vols[0].Backup != nil || vols[0].Postgres != "" {
		t.Fatalf("volumes: %+v", vols)
	}
	volURL := appURL + "/backups/" + vols[0].Key
	if code := putJSON(t, admin, appURL+"/backups/nope", dailyPolicy, nil); code != http.StatusNotFound {
		t.Fatalf("unknown volume: %d", code)
	}
	if code := putJSON(t, admin, volURL, dailyPolicy, nil); code != http.StatusOK {
		t.Fatalf("policy: %d", code)
	}
	// Saved again: the same policy changes.
	if code := putJSON(t, admin, volURL, map[string]any{"schedule": "daily", "hour": 4, "keep": 7, "enabled": true}, nil); code != http.StatusOK {
		t.Fatalf("policy again: %d", code)
	}

	if code := postJSON(t, admin, volURL+"/run", struct{}{}, nil); code != http.StatusAccepted {
		t.Fatalf("run: %d", code)
	}
	job := fa.backupJob(t)
	tag := job.GetTag()
	if job.GetOp() != "backup" || job.GetVolume() != vols[0].Docker || !strings.HasPrefix(job.GetVolume(), "forgeyard-app-"+itoa(app.ID)+"-data-") || job.GetPostgres() != nil || job.GetKeep() != 7 || !strings.HasPrefix(tag, "app-") {
		t.Fatalf("job: %+v", job)
	}
	const snapshot = "0123456789abcdef"
	fa.answer(&agentpb.BackupResult{Id: job.GetId(), Snapshot: snapshot})
	vols = waitAppVolumes(t, admin, appURL, func(v []stackVolumeInfo) bool { return v[0].Backup != nil && v[0].Backup.LastStatus == "ok" })
	if vols[0].Backup.Hour != 4 || vols[1].Backup != nil {
		t.Fatalf("policies: %+v", vols)
	}

	if code := fa.restore(t, admin, volURL, snapshot, tag, snapshot); code != http.StatusAccepted {
		t.Fatalf("restore: %d", code)
	}
	job = fa.backupJob(t)
	restored := job.GetTargetVolume()
	// The labels are what deletes it with the app.
	if job.GetOp() != "restore" || job.GetTag() != tag || !strings.HasPrefix(restored, vols[0].Docker+"-") ||
		job.GetTargetLabels()["forgeyard.app"] != itoa(app.ID) || job.GetTargetLabels()["forgeyard.volume.path"] != "/data" {
		t.Fatalf("restore job: %+v", job)
	}
	fa.answer(&agentpb.BackupResult{Id: job.GetId()})
	vols = waitAppVolumes(t, admin, appURL, func(v []stackVolumeInfo) bool {
		return len(v[0].Backup.Restores) == 1 && v[0].Backup.Restores[0].Status == "ok"
	})

	useURL := volURL + "/restores/" + itoa(vols[0].Backup.Restores[0].ID) + "/use"
	if code := postJSON(t, admin, useURL, map[string]any{}, nil); code != http.StatusConflict {
		t.Fatalf("use without confirmation: %d", code)
	}
	if code := postJSON(t, admin, useURL, map[string]any{"confirm": true}, nil); code != http.StatusOK {
		t.Fatalf("use: %d", code)
	}
	if o := fa.desired(t).GetApps()[0].GetVolumeOverrides(); len(o) != 1 || o["/data"] != restored {
		t.Fatalf("overrides: %v", o)
	}
	vols = readAppVolumes(t, admin, appURL)
	if vols[0].Docker != restored || !vols[0].Restored || !vols[0].Backup.Restores[0].InUse || vols[1].Restored {
		t.Fatalf("after use: %+v", vols)
	}

	// On another node, the app starts on a volume of its own: the restored one is not there.
	fb := connectFakeAgent(t, base, server, admin, "pi", withAppBackups)
	fb.desired(t)
	if code := postJSON(t, admin, base+"/api/admin/apps/"+itoa(app.ID)+"/move", map[string]any{"nodeId": fb.nodeID, "leaveData": true}, nil); code != http.StatusOK {
		t.Fatalf("move: %d", code)
	}
	if a := fb.desired(t).GetApps(); len(a) != 1 || len(a[0].GetVolumeOverrides()) != 0 {
		t.Fatalf("on the new node: %+v", a)
	}
	// The node it leaves keeps serving it on the restored volume.
	if a := fa.desired(t).GetApps(); len(a) != 1 || a[0].GetVolumeOverrides()["/data"] != restored {
		t.Fatalf("on the node it leaves: %+v", a)
	}
	vols = readAppVolumes(t, admin, appURL)
	if vols[0].Restored || vols[0].Backup == nil || len(vols[0].Backup.Restores) != 0 {
		t.Fatalf("after the move: %+v", vols[0])
	}
	if code := postJSON(t, admin, useURL, map[string]any{"confirm": true}, nil); code != http.StatusConflict {
		t.Fatalf("using a volume of another node: %d", code)
	}
	// Its backups follow it, under the same tag.
	if code := postJSON(t, admin, volURL+"/run", struct{}{}, nil); code != http.StatusAccepted {
		t.Fatalf("run on the new node: %d", code)
	}
	if job = fb.backupJob(t); job.GetTag() != tag || job.GetVolume() == restored {
		t.Fatalf("job on the new node: %+v", job)
	}
}

// Every volume of the instance is in one repository: a snapshot's ID, which a viewer of another app sees,
// must not restore that app's data into one's own.
func TestRestoreRefusesTheSnapshotsOfOthers(t *testing.T) {
	base, server, _, fa := setupAppBackups(t, withAppBackups)
	lea, _ := loginAs(t, base, "lea", server)
	var app appResponse
	postJSON(t, lea, base+"/api/apps", appInput{Name: "files", Image: "nginx", Port: 80, Volumes: []string{"/data"}}, &app)
	var st stackResponse
	postJSON(t, lea, base+"/api/stacks", stackInput{Name: "proj", Compose: "services:\n  db: { image: redis, volumes: [data:/data] }\nvolumes:\n  data:\n"}, &st)
	stored, err := server.store.GetApp(t.Context(), app.ID)
	if err != nil {
		t.Fatal(err)
	}
	const mine, twin, theirs = "0123456789abcdef", "0123456799999999", "fedcba9876543210"
	for name, c := range map[string]struct{ url, tag string }{
		"app":     {base + "/api/apps/" + itoa(app.ID) + "/backups/" + readAppVolumes(t, lea, base+"/api/apps/"+itoa(app.ID))[0].Key, backupOwner{App: stored}.tag("/data")},
		"project": {base + "/api/stacks/" + itoa(st.ID) + "/backups/data", "stack-" + itoa(st.ID) + "-data"},
	} {
		putJSON(t, lea, c.url, dailyPolicy, nil)
		if code := fa.restore(t, lea, c.url, theirs, c.tag, mine, twin); code != http.StatusNotFound {
			t.Errorf("%s: someone else's snapshot: %d", name, code)
		}
		if code := fa.restore(t, lea, c.url, "01234567", c.tag, mine, twin); code != http.StatusNotFound {
			t.Errorf("%s: an ambiguous snapshot: %d", name, code)
		}
		if code := fa.restore(t, lea, c.url, mine[:10], c.tag, mine, twin); code != http.StatusAccepted {
			t.Errorf("%s: its own snapshot: %d", name, code)
		}
		if job := fa.backupJob(t); job.GetOp() != "restore" || job.GetSnapshot() != mine {
			t.Errorf("%s: restored %s %s", name, job.GetOp(), job.GetSnapshot())
		} else {
			fa.answer(&agentpb.BackupResult{Id: job.GetId()})
		}
	}
}

func TestAppBackupsOfPostgresAndSandbox(t *testing.T) {
	base, _, admin, fa := setupAppBackups(t, withAppBackups)
	fa.reconnectWithUser(t, "nas", withAppBackups)
	for _, c := range []struct {
		in       appInput
		postgres []bool // by volume, in order
	}{
		{appInput{Name: "pg", Image: "postgres:17", Port: 5432, Volumes: []string{"/var/lib/postgresql/data", "/backups"}}, []bool{true, false}},
		{appInput{Name: "pg18", Image: "docker.io/library/postgres:18", Port: 5432, Volumes: []string{"/var/lib/postgresql"}}, []bool{true}},
		{appInput{Name: "pgenv", Image: "postgres", Port: 5432, Env: map[string]string{"PGDATA": "/db/main"}, User: "1234:1234", Volumes: []string{"/db", "/var/lib/postgresql/data"}}, []bool{true, false}},
		{appInput{Name: "other", Image: "bitnami/postgres", Port: 5432, Volumes: []string{"/var/lib/postgresql/data"}}, []bool{false}},
		{appInput{Name: "mysql", Image: "mysql", Port: 3306, Volumes: []string{"/var/lib/mysql"}}, []bool{false}},
		{appInput{Name: "box", Kind: "sandbox", Image: "postgres"}, []bool{false}},
	} {
		var app appResponse
		if code := postJSON(t, admin, base+"/api/apps", c.in, &app); code != http.StatusCreated {
			t.Fatalf("create %s: %d", c.in.Name, code)
		}
		vols := readAppVolumes(t, admin, base+"/api/apps/"+itoa(app.ID))
		if len(vols) != len(c.postgres) {
			t.Fatalf("%s: %+v", c.in.Name, vols)
		}
		for i, want := range c.postgres {
			if got := vols[i].Postgres != ""; got != want {
				t.Errorf("%s %s: pg_dump %v, want %v", c.in.Name, vols[i].Name, got, want)
			}
		}
		if c.in.Kind == "sandbox" && (vols[0].Name != "/root" || vols[0].Docker != "forgeyard-sandbox-"+itoa(app.ID)) {
			t.Errorf("sandbox: %+v", vols[0])
		}
		if c.in.Name != "pgenv" {
			continue
		}
		volURL := base + "/api/apps/" + itoa(app.ID) + "/backups/" + vols[0].Key
		putJSON(t, admin, volURL, dailyPolicy, nil)
		fa.stream.Send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_AppStatuses{AppStatuses: &agentpb.AppStatuses{
			Apps: []*agentpb.AppStatus{{AppId: app.ID, State: "running"}}}}})
		time.Sleep(100 * time.Millisecond)
		if code := postJSON(t, admin, volURL+"/run", struct{}{}, nil); code != http.StatusAccepted {
			t.Fatalf("run: %d", code)
		}
		if pg := fa.backupJob(t).GetPostgres(); pg.GetContainer() != "forgeyard-app-"+itoa(app.ID) || pg.GetPgdata() != "/db/main" || pg.GetDataPath() != "/db" || pg.GetImage() != "postgres" || pg.GetUser() != "postgres" || pg.GetRunAs() != "1234:1234" {
			t.Fatalf("postgres: %+v", pg)
		}
	}
}

// SQLite gives a deleted app's id to the next one, which must not see its snapshots.
func TestNewAppDoesNotGetADeletedAppsBackups(t *testing.T) {
	base, _, admin, fa := setupAppBackups(t, withAppBackups)
	tagOf := func(name string) (int64, string) {
		var app appResponse
		if code := postJSON(t, admin, base+"/api/apps", appInput{Name: name, Image: "nginx", Port: 80, Volumes: []string{"/data"}}, &app); code != http.StatusCreated {
			t.Fatalf("create: %d", code)
		}
		appURL := base + "/api/apps/" + itoa(app.ID)
		vols := readAppVolumes(t, admin, appURL)
		if vols[0].Backup != nil {
			t.Fatalf("a new app has a policy: %+v", vols[0].Backup)
		}
		putJSON(t, admin, appURL+"/backups/"+vols[0].Key, dailyPolicy, nil)
		postJSON(t, admin, appURL+"/backups/"+vols[0].Key+"/run", struct{}{}, nil)
		job := fa.backupJob(t)
		fa.answer(&agentpb.BackupResult{Id: job.GetId(), Snapshot: "abcdef0123"})
		waitAppVolumes(t, admin, appURL, func(v []stackVolumeInfo) bool { return v[0].Backup.LastStatus == "ok" })
		return app.ID, job.GetTag()
	}
	first, firstTag := tagOf("one")
	if code := del(t, admin, base+"/api/apps/"+itoa(first)); code != http.StatusNoContent {
		t.Fatalf("delete: %d", code)
	}
	second, secondTag := tagOf("two")
	if first == second {
		t.Fatalf("the new app has the id of the deleted one: %d", first)
	}
	if firstTag == secondTag {
		t.Fatalf("the new app shares the tag %s", firstTag)
	}
}

// A volume being saved cannot be deleted with its app: it goes once the backup is over.
func TestAppDeletedDuringItsBackup(t *testing.T) {
	base, _, admin, fa := setupAppBackups(t, withAppBackups)
	var app appResponse
	postJSON(t, admin, base+"/api/apps", appInput{Name: "files", Image: "nginx", Port: 80, Volumes: []string{"/data"}}, &app)
	appURL := base + "/api/apps/" + itoa(app.ID)
	vols := readAppVolumes(t, admin, appURL)
	putJSON(t, admin, appURL+"/backups/"+vols[0].Key, dailyPolicy, nil)
	postJSON(t, admin, appURL+"/backups/"+vols[0].Key+"/run", struct{}{}, nil)
	job := fa.backupJob(t)

	drops := make(chan int64, 4)
	go func() {
		for {
			msg, err := fa.stream.Recv()
			if err != nil {
				return
			}
			if d := msg.GetDropAppData(); d != nil {
				drops <- d.GetAppId()
			}
		}
	}()
	dropped := func(when string) {
		t.Helper()
		select {
		case id := <-drops:
			if id != app.ID {
				t.Fatalf("%s: app %d", when, id)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: nothing deleted", when)
		}
	}
	if code := del(t, admin, appURL); code != http.StatusNoContent {
		t.Fatalf("delete: %d", code)
	}
	dropped("with the app")
	fa.answer(&agentpb.BackupResult{Id: job.GetId(), Snapshot: "abcdef0123"})
	dropped("after the backup")
}

// An agent that does not know volume_overrides would start the app on its previous data.
func TestAppBackupsNeedARecentAgent(t *testing.T) {
	base, server, admin, fa := setupAppBackups(t)
	var app appResponse
	postJSON(t, admin, base+"/api/apps", appInput{Name: "files", Image: "nginx", Port: 80, Volumes: []string{"/data"}}, &app)
	if !fa.desired(t).GetApps()[0].GetRunning() {
		t.Fatal("an app without restored volume must keep running")
	}
	appURL := base + "/api/apps/" + itoa(app.ID)
	vols := readAppVolumes(t, admin, appURL)
	putJSON(t, admin, appURL+"/backups/"+vols[0].Key, dailyPolicy, nil)
	postJSON(t, admin, appURL+"/backups/"+vols[0].Key+"/run", struct{}{}, nil)
	vols = waitAppVolumes(t, admin, appURL, func(v []stackVolumeInfo) bool { return v[0].Backup.LastStatus == "error" })
	if !strings.Contains(vols[0].Backup.LastError, "agent") {
		t.Fatalf("error: %q", vols[0].Backup.LastError)
	}
	if _, err := server.store.SetAppVolumeOverrides(t.Context(), db.SetAppVolumeOverridesParams{VolumeOverrides: `{"` + itoa(fa.nodeID) + `":{"/data":"x"}}`, ID: app.ID}); err != nil {
		t.Fatal(err)
	}
	server.push(t.Context(), fa.nodeID)
	if fa.desired(t).GetApps()[0].GetRunning() {
		t.Fatal("an old agent must not run the app on its previous data")
	}
	get(t, admin, appURL, &app)
	if app.State != "error" || !strings.Contains(app.Error, "agent") {
		t.Fatalf("state: %s %q", app.State, app.Error)
	}
}

// A path that leaves the configuration is no longer saved, instead of failing every day. Going back to a
// version that has it brings back its backups and the restored volume it was on.
func TestAppVolumeRemovedThenBackWithAVersion(t *testing.T) {
	base, server, admin, fa := setupAppBackups(t, withAppBackups)
	var app appResponse
	in := appInput{Name: "db", Image: "postgres:17", Port: 5432, Volumes: []string{"/var/lib/postgresql/data", "/other"}}
	postJSON(t, admin, base+"/api/apps", in, &app)
	appURL := base + "/api/apps/" + itoa(app.ID)
	vols := readAppVolumes(t, admin, appURL)
	for _, v := range vols {
		putJSON(t, admin, appURL+"/backups/"+v.Key, dailyPolicy, nil)
	}
	due := func() (out []string) {
		t.Helper()
		list, err := server.dueBackups(t.Context(), time.Now().AddDate(0, 0, 2))
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range list {
			out = append(out, p.Volume)
		}
		return out
	}
	if got := due(); !slices.Equal(got, in.Volumes) {
		t.Fatalf("due: %v", got)
	}
	if _, err := server.store.SetAppVolumeOverrides(t.Context(), db.SetAppVolumeOverridesParams{VolumeOverrides: `{"` + itoa(fa.nodeID) + `":{"/var/lib/postgresql/data":"restored"}}`, ID: app.ID}); err != nil {
		t.Fatal(err)
	}
	const pinned = "postgres@sha256:1111111111111111111111111111111111111111111111111111111111111111"
	a, _ := server.store.GetApp(t.Context(), app.ID)
	server.recordVersion(fa.nodeID, app.ID, &agentpb.OnlineVersion{Generation: a.Generation, Image: pinned})
	versions, err := server.store.ListAppVersions(t.Context(), app.ID)
	if err != nil || len(versions) != 1 {
		t.Fatalf("versions: %+v %v", versions, err)
	}

	in.Volumes = []string{"/other"}
	if code := putJSON(t, admin, appURL, in, nil); code != http.StatusOK {
		t.Fatalf("update: %d", code)
	}
	if got := due(); !slices.Equal(got, []string{"/other"}) {
		t.Fatalf("due without the path: %v", got)
	}

	if code := postJSON(t, admin, appURL+"/versions/"+itoa(versions[0].AppVersion.ID)+"/restore", struct{}{}, nil); code != http.StatusOK {
		t.Fatalf("previous version: %d", code)
	}
	if got := due(); len(got) != 2 {
		t.Fatalf("due once back: %v", got)
	}
	if vols = readAppVolumes(t, admin, appURL); vols[0].Docker != "restored" || vols[0].Backup == nil || !vols[0].Backup.Enabled {
		t.Fatalf("once back: %+v", vols[0])
	}
	// Its database is restored with the image it runs, not with what the tag has become.
	list, _ := server.store.ListBackupPolicies(t.Context())
	if target, err := server.backupTarget(t.Context(), list[0]); err != nil || target.Postgres.GetImage() != pinned {
		t.Fatalf("postgres: %+v %v", target.Postgres, err)
	}
}

func TestAppBackupRoles(t *testing.T) {
	base, server, admin, fa := setupAppBackups(t, withAppBackups)
	var app appResponse
	postJSON(t, admin, base+"/api/apps", appInput{Name: "files", Image: "nginx", Port: 80, Volumes: []string{"/data"}}, &app)
	appURL := base + "/api/apps/" + itoa(app.ID)
	vols := readAppVolumes(t, admin, appURL)
	volURL := appURL + "/backups/" + vols[0].Key
	putJSON(t, admin, volURL, dailyPolicy, nil)
	list, _ := server.store.ListBackupPolicies(t.Context())
	rs, err := server.store.CreateBackupRestore(t.Context(), db.CreateBackupRestoreParams{PolicyID: list[0].ID, Snapshot: "abcdef0123", Volume: "v", NodeID: nullInt(fa.nodeID), CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		role                         string
		read, config, run, ownerOnly int
	}{
		{"", http.StatusNotFound, http.StatusNotFound, http.StatusNotFound, http.StatusNotFound},
		{"viewer", http.StatusOK, http.StatusForbidden, http.StatusForbidden, http.StatusForbidden},
		// The run is asked last: accepted, it would be running for the other roles.
		{"contributor", http.StatusOK, http.StatusOK, http.StatusAccepted, http.StatusForbidden},
	} {
		client, u := loginAs(t, base, "user"+c.role, server)
		if c.role != "" {
			giveRole(t, server, "app", app.ID, u, c.role)
		}
		for _, r := range []struct {
			what      string
			got, want int
		}{
			{"read", get(t, client, appURL+"/backups", nil), c.read},
			{"config", putJSON(t, client, volURL, dailyPolicy, nil), c.config},
			{"run", postJSON(t, client, volURL+"/run", struct{}{}, nil), c.run},
			{"restore", postJSON(t, client, volURL+"/restore", map[string]any{"snapshot": "abcdef0123"}, nil), c.ownerOnly},
			{"use", postJSON(t, client, volURL+"/restores/"+itoa(rs.ID)+"/use", map[string]any{"confirm": true}, nil), c.ownerOnly},
		} {
			if r.got != r.want {
				t.Errorf("%q %s: %d, want %d", c.role, r.what, r.got, r.want)
			}
		}
	}
	// An app of a project is saved with its project.
	if _, err := server.store.DB.ExecContext(t.Context(), `UPDATE apps SET stack_id = 99 WHERE id = ?`, app.ID); err != nil {
		t.Fatal(err)
	}
	if code := get(t, admin, appURL+"/backups", nil); code != http.StatusConflict {
		t.Errorf("volumes of a service: %d", code)
	}
	if code := putJSON(t, admin, volURL, dailyPolicy, nil); code != http.StatusConflict {
		t.Errorf("policy of a service: %d", code)
	}
}
