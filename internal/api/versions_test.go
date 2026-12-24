package api

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thomas-bsn/forgeyard/internal/agentpb"
	"github.com/thomas-bsn/forgeyard/internal/version"
)

// online reports an app's current spec as online with an image, and waits until its versions match ok.
func (f *fakeAgent) online(t *testing.T, c *http.Client, base string, spec *agentpb.AppSpec, image string, ok func([]appVersionResponse) bool) []appVersionResponse {
	t.Helper()
	if err := f.stream.Send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_AppStatuses{AppStatuses: &agentpb.AppStatuses{
		Apps: []*agentpb.AppStatus{{AppId: spec.GetId(), State: "running", Online: &agentpb.OnlineVersion{Generation: spec.GetGeneration(), Image: image}}},
	}}}); err != nil {
		t.Fatal(err)
	}
	var list []appVersionResponse
	for range 100 {
		if code := get(t, c, base+"/versions", &list); code != http.StatusOK {
			t.Fatalf("versions: %d", code)
		}
		if ok(list) {
			return list
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("versions never as expected: %+v", list)
	return nil
}

func count(n int) func([]appVersionResponse) bool {
	return func(l []appVersionResponse) bool { return len(l) == n }
}

func anySpec(*agentpb.AppSpec) bool { return true }

func TestRestoreVersion(t *testing.T) {
	ts, server := newTestServerWithHandle(t)
	admin := newClient()
	post(t, admin, ts.URL+"/api/setup", setupRequest{Token: testToken, InstanceName: "F", Username: "boss",
		Password: "a-long-enough-password", PublicURL: "https://forgeyard.example.com"})
	fa := connectFakeAgent(t, ts.URL, server, admin, "node-a")
	lea, _ := loginAs(t, ts.URL, "lea", server)

	var app appResponse
	if code := postJSON(t, lea, ts.URL+"/api/apps", appInput{Name: "shop", Image: "nginx:latest", Port: 80,
		Env: map[string]string{"KEPT": "same", "CHANGED": "old", "REMOVED": "x"}}, &app); code != http.StatusCreated {
		t.Fatalf("create: %d", code)
	}
	base := ts.URL + "/api/apps/" + itoa(app.ID)
	first := fa.lastSpec(t, app.ID, anySpec)
	if first.GetImage() != "nginx:latest" || first.GetBuiltImage() != "" {
		t.Fatalf("first spec: %v", first)
	}
	v1 := fa.online(t, lea, base, first, "nginx@sha256:aaa", count(1))[0]
	if !v1.Current || v1.Restorable || v1.By != "lea" || v1.Image != "nginx:latest" || v1.ImageDigest != "nginx@sha256:aaa" {
		t.Fatalf("first version: %+v", v1)
	}
	if code := postJSON(t, lea, base+"/versions/"+itoa(v1.ID)+"/restore", struct{}{}, nil); code != http.StatusConflict {
		t.Fatalf("restoring what runs: %d", code)
	}

	// Restarting the same image is the same version; an edit that never went online is not one, but the
	// version still serving can be restored.
	postJSON(t, lea, base+"/redeploy", struct{}{}, nil)
	again := fa.lastSpec(t, app.ID, func(s *agentpb.AppSpec) bool { return s.GetGeneration() == first.GetGeneration()+1 })
	fa.online(t, lea, base, again, "nginx@sha256:aaa", func(l []appVersionResponse) bool { return len(l) == 1 && !l[0].Restorable })
	if code := putJSON(t, lea, base, appInput{Image: "nginx:latest", Port: 8080, MemoryMB: 256, Volumes: []string{"/data"},
		Env: map[string]string{"KEPT": "same", "CHANGED": "new", "ADDED": "y"}}, nil); code != http.StatusOK {
		t.Fatalf("edit: %d", code)
	}
	second := fa.lastSpec(t, app.ID, func(s *agentpb.AppSpec) bool { return s.GetPort() == 8080 })
	list := fa.online(t, lea, base, again, "nginx@sha256:aaa", count(1)) // the previous version still serves
	if !list[0].Restorable {
		t.Fatalf("version kept online after a failed edit: %+v", list[0])
	}
	if e := list[0].Env; e == nil || !slices.Equal(e.Added, []string{"REMOVED"}) || !slices.Equal(e.Changed, []string{"CHANGED"}) || !slices.Equal(e.Removed, []string{"ADDED"}) {
		t.Fatalf("variables that would change: %+v", e)
	}
	list = fa.online(t, lea, base, second, "nginx@sha256:bbb", count(2))
	if !list[0].Current || list[1].Current || !list[1].Restorable {
		t.Fatalf("two versions: %+v", list)
	}

	// Going back runs the digest of the time, not the tag, with its whole configuration, even when stopped.
	postJSON(t, lea, base+"/stop", struct{}{}, nil)
	var back appResponse
	if code := postJSON(t, lea, base+"/versions/"+itoa(v1.ID)+"/restore", struct{}{}, &back); code != http.StatusOK {
		t.Fatalf("restore: %d", code)
	}
	if back.Image != "nginx:latest" || !back.Running {
		t.Fatalf("restored app: %+v", back)
	}
	restored := fa.lastSpec(t, app.ID, func(s *agentpb.AppSpec) bool { return s.GetGeneration() == second.GetGeneration()+1 })
	if restored.GetImage() != "nginx@sha256:aaa" || restored.GetPort() != 80 || !restored.GetRunning() || len(restored.GetVolumes()) != 0 ||
		restored.GetMemoryBytes() != 512<<20 || restored.GetEnv()["CHANGED"] != "old" || restored.GetEnv()["REMOVED"] != "x" || len(restored.GetEnv()) != 3 {
		t.Fatalf("restored spec: %v", restored)
	}
	fa.online(t, lea, base, restored, "nginx@sha256:aaa", count(3))
	var events []appEventResponse
	get(t, lea, base+"/events", &events)
	if !slices.ContainsFunc(events, func(e appEventResponse) bool {
		return e.Message == "Retour à une version précédente par lea : nginx@sha256:aaa"
	}) {
		t.Fatalf("no event: %+v", events)
	}

	// The digest holds through a restart and an edit of the rest; redeploying takes the tag again.
	postJSON(t, lea, base+"/start", struct{}{}, nil)
	if s := fa.lastSpec(t, app.ID, func(s *agentpb.AppSpec) bool { return s.GetGeneration() == restored.GetGeneration()+1 }); s.GetImage() != "nginx@sha256:aaa" {
		t.Fatalf("after start: %v", s)
	}
	putJSON(t, lea, base, appInput{Image: "nginx:latest", Port: 81}, nil)
	if s := fa.lastSpec(t, app.ID, func(s *agentpb.AppSpec) bool { return s.GetPort() == 81 }); s.GetImage() != "nginx@sha256:aaa" {
		t.Fatalf("after an edit: %v", s)
	}
	postJSON(t, lea, base+"/redeploy", struct{}{}, nil)
	if s := fa.lastSpec(t, app.ID, func(s *agentpb.AppSpec) bool { return s.GetGeneration() == restored.GetGeneration()+3 }); s.GetImage() != "nginx:latest" {
		t.Fatalf("after redeploy: %v", s)
	}
}

func TestRestoreDockerfileVersion(t *testing.T) {
	ts, server := newTestServerWithHandle(t)
	admin := newClient()
	post(t, admin, ts.URL+"/api/setup", setupRequest{Token: testToken, InstanceName: "F", Username: "boss",
		Password: "a-long-enough-password", PublicURL: "https://forgeyard.example.com"})
	fa := connectFakeAgent(t, ts.URL, server, admin, "node-a")
	var app appResponse
	postJSON(t, admin, ts.URL+"/api/apps", appInput{Name: "site", Dockerfile: "FROM nginx\nRUN one", Port: 80}, &app)
	base := ts.URL + "/api/apps/" + itoa(app.ID)
	first := fa.lastSpec(t, app.ID, anySpec)
	v1 := fa.online(t, admin, base, first, "sha256:111", count(1))[0]
	if !v1.Built {
		t.Fatalf("version: %+v", v1)
	}
	putJSON(t, admin, base, appInput{Dockerfile: "FROM nginx\nRUN two", Port: 80}, nil)
	if code := postJSON(t, admin, base+"/versions/"+itoa(v1.ID)+"/restore", struct{}{}, nil); code != http.StatusOK {
		t.Fatalf("restore: %d", code)
	}
	s := fa.lastSpec(t, app.ID, func(s *agentpb.AppSpec) bool { return s.GetGeneration() == first.GetGeneration()+2 })
	if s.GetImage() != first.GetImage() || s.GetDockerfile() != first.GetDockerfile() || s.GetBuiltImage() != "sha256:111" {
		t.Fatalf("restored spec: %v", s)
	}
}

func TestVersionsKeepTheLastTen(t *testing.T) {
	ts, server := newTestServerWithHandle(t)
	admin := newClient()
	post(t, admin, ts.URL+"/api/setup", setupRequest{Token: testToken, InstanceName: "F", Username: "boss",
		Password: "a-long-enough-password", PublicURL: "https://forgeyard.example.com"})
	fa := connectFakeAgent(t, ts.URL, server, admin, "node-a")
	var app appResponse
	postJSON(t, admin, ts.URL+"/api/apps", appInput{Name: "shop", Image: "nginx", Port: 80}, &app)
	base := ts.URL + "/api/apps/" + itoa(app.ID)
	for i := range 12 {
		if i > 0 {
			postJSON(t, admin, base+"/redeploy", struct{}{}, nil)
		}
		spec := fa.lastSpec(t, app.ID, func(s *agentpb.AppSpec) bool { return s.GetGeneration() == int64(i+1) })
		digest := "nginx@sha256:" + itoa(int64(i))
		fa.online(t, admin, base, spec, digest, func(l []appVersionResponse) bool {
			return len(l) == min(i+1, 10) && l[0].ImageDigest == digest
		})
	}
	// A node only speaks for the apps it runs.
	server.recordVersion(fa.nodeID+1, app.ID, &agentpb.OnlineVersion{Generation: 12, Image: "evil@sha256:0"})
	var list []appVersionResponse
	get(t, admin, base+"/versions", &list)
	if list[0].ImageDigest != "nginx@sha256:11" {
		t.Fatalf("version recorded for another node: %+v", list[0])
	}
}

func TestRestoreVersionAccess(t *testing.T) {
	ts, server := newTestServerWithHandle(t)
	admin := newClient()
	post(t, admin, ts.URL+"/api/setup", setupRequest{Token: testToken, InstanceName: "F", Username: "boss",
		Password: "a-long-enough-password", PublicURL: "https://forgeyard.example.com"})
	fa := connectFakeAgent(t, ts.URL, server, admin, "node-a")
	fa.reconnectWithUser(t, "node-a")
	lea, leaUser := loginAs(t, ts.URL, "lea", server)
	bob, bobUser := loginAs(t, ts.URL, "bob", server)
	eve, eveUser := loginAs(t, ts.URL, "eve", server)
	mallory, _ := loginAs(t, ts.URL, "mallory", server)
	var app, other appResponse
	postJSON(t, lea, ts.URL+"/api/apps", appInput{Name: "shop", Image: "nginx", Port: 80, Env: map[string]string{"SECRET": "s"}}, &app)
	postJSON(t, mallory, ts.URL+"/api/apps", appInput{Name: "other", Image: "nginx", Port: 80}, &other)
	giveRole(t, server, "app", app.ID, bobUser, "contributor")
	giveRole(t, server, "app", app.ID, eveUser, "viewer")
	base := ts.URL + "/api/apps/" + itoa(app.ID)
	v1 := fa.online(t, lea, base, fa.lastSpec(t, app.ID, anySpec), "nginx@sha256:aaa", count(1))[0]
	restore := "/versions/" + itoa(v1.ID) + "/restore"
	putJSON(t, lea, base, appInput{Image: "nginx:2", Port: 80}, nil)

	var seen []appVersionResponse
	if code := get(t, eve, base+"/versions", &seen); code != http.StatusOK || len(seen) != 1 || seen[0].Env != nil {
		t.Fatalf("viewer list: %d %+v", code, seen)
	}
	for name, c := range map[string]struct {
		client *http.Client
		url    string
		want   int
	}{
		"viewer":      {eve, base + restore, http.StatusForbidden},
		"stranger":    {mallory, base + restore, http.StatusNotFound},
		"another app": {mallory, ts.URL + "/api/apps/" + itoa(other.ID) + restore, http.StatusNotFound},
	} {
		if code := postJSON(t, c.client, c.url, struct{}{}, nil); code != c.want {
			t.Errorf("%s: %d, want %d", name, code, c.want)
		}
	}
	if code := get(t, mallory, base+"/versions", nil); code != http.StatusNotFound {
		t.Errorf("stranger list: %d", code)
	}

	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := server.store.DB.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	// A suspended account runs nothing.
	exec(`UPDATE users SET apps_suspended = 1 WHERE id = ?`, leaUser.ID)
	if code := postJSON(t, lea, base+restore, struct{}{}, nil); code != http.StatusForbidden {
		t.Errorf("suspended: %d", code)
	}
	exec(`UPDATE users SET apps_suspended = 0`)
	// Revoked host folders stay revoked.
	exec(`UPDATE apps SET bind_mounts = '[{"source":"/srv","target":"/srv"}]', bind_authorized = 0 WHERE id = ?`, app.ID)
	if code := postJSON(t, lea, base+restore, struct{}{}, nil); code != http.StatusConflict {
		t.Errorf("revoked bind mounts: %d", code)
	}
	exec(`UPDATE apps SET bind_mounts = '[]' WHERE id = ?`, app.ID)
	// GPUs taken from the app since do not come back through a contributor, nor on a node without them.
	exec(`UPDATE app_versions SET gpu = ? WHERE id = ?`, sealGpu(&gpuRequest{Vendor: "nvidia", All: true}), v1.ID)
	if code := postJSON(t, bob, base+restore, struct{}{}, nil); code != http.StatusForbidden {
		t.Errorf("contributor restoring GPUs: %d", code)
	}
	if code := postJSON(t, lea, base+restore, struct{}{}, nil); code != http.StatusConflict {
		t.Errorf("GPUs the node has not: %d", code)
	}
	exec(`UPDATE app_versions SET gpu = '' WHERE id = ?`, v1.ID)
	// Nor does another user of the container reach approved host folders through a contributor.
	exec(`UPDATE app_versions SET run_user = '1000:1000' WHERE id = ?`, v1.ID)
	exec(`UPDATE apps SET bind_mounts = '[{"source":"/srv","target":"/srv"}]', bind_authorized = 1 WHERE id = ?`, app.ID)
	if code := postJSON(t, bob, base+restore, struct{}{}, nil); code != http.StatusForbidden {
		t.Errorf("contributor changing the user of an app with host folders: %d", code)
	}
	exec(`UPDATE apps SET bind_mounts = '[]' WHERE id = ?`, app.ID)
	if code := postJSON(t, bob, base+restore, struct{}{}, &app); code != http.StatusOK || app.User != "1000:1000" {
		t.Errorf("contributor: %d %+v", code, app)
	}
}

func TestRestoreVersionOnAFullNode(t *testing.T) {
	url, server, admin := setupCapacity(t)
	fa := connectFakeAgent(t, url, server, admin, "nas", memory(2000), func(h *agentpb.Hello) { h.AgentVersion = version.Commit }) // 1800 MB and 1.8 CPU to reserve
	var app, other appResponse
	in := nginx("a", 1000, 0)
	in.CPUReservation = 1.5
	if code := postJSON(t, admin, url+"/api/apps", in, &app); code != http.StatusCreated {
		t.Fatalf("create: %d", code)
	}
	base := url + "/api/apps/" + itoa(app.ID)
	v1 := fa.online(t, admin, base, fa.lastSpec(t, app.ID, anySpec), "nginx@sha256:aaa", count(1))[0]
	putJSON(t, admin, base, nginx("", 500, 0), nil)
	restore := base + "/versions/" + itoa(v1.ID) + "/restore"

	refused := func(in appInput, missing string) {
		t.Helper()
		if code := postJSON(t, admin, url+"/api/apps", in, &other); code != http.StatusCreated {
			t.Fatalf("other app: %d", code)
		}
		var e errorResponse
		if code := postJSON(t, admin, restore, struct{}{}, &e); code != http.StatusConflict || !strings.Contains(e.Error, missing) {
			t.Fatalf("restore on a full node: %d %q", code, e.Error)
		}
		var now appResponse
		get(t, admin, base, &now)
		if now.MemoryMB != 500 || now.CPUReservation != 0 {
			t.Fatalf("a refused rollback changed the app: %+v", now)
		}
		req, _ := http.NewRequest(http.MethodDelete, url+"/api/apps/"+itoa(other.ID), strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		if resp, err := admin.Do(req); err != nil || resp.StatusCode != http.StatusNoContent {
			t.Fatalf("delete: %v %v", resp, err)
		}
	}
	refused(nginx("ram", 1200, 0), "400 MB of RAM")
	busy := nginx("cpu", 100, 0)
	busy.CPUReservation = 1
	refused(busy, "0.7 CPU")

	var back appResponse
	if code := postJSON(t, admin, restore, struct{}{}, &back); code != http.StatusOK || back.MemoryMB != 1000 || back.CPUReservation != 1.5 {
		t.Fatalf("restore with room: %d %+v", code, back)
	}
}
