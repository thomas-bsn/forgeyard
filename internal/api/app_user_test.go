package api

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/metadata"

	"github.com/thomas-bsn/forgeyard/internal/agentpb"
	"github.com/thomas-bsn/forgeyard/internal/version"
)

// reconnectWithUser opens a new stream for the node, as an agent that applies the user of an app.
func (f *fakeAgent) reconnectWithUser(t *testing.T, hostname string, hello ...func(*agentpb.Hello)) {
	t.Helper()
	ctx, cancel := context.WithCancel(metadata.AppendToOutgoingContext(context.Background(), version.AppUserFeature, "1"))
	t.Cleanup(cancel)
	stream, err := f.client.Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h := &agentpb.Hello{BindMounts: true, Info: &agentpb.NodeInfo{Hostname: hostname, Cpus: 2}}
	for _, f := range hello {
		f(h)
	}
	if err := stream.Send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_Hello{Hello: h}}); err != nil {
		t.Fatal(err)
	}
	if msg, err := stream.Recv(); err != nil || msg.GetWelcome() == nil {
		t.Fatalf("welcome: %v %v", msg, err)
	}
	f.stream = stream
}

func TestAppUser(t *testing.T) {
	ts, server := newTestServerWithHandle(t)
	admin := newClient()
	post(t, admin, ts.URL+"/api/setup", setupRequest{Token: testToken, InstanceName: "F", Username: "boss",
		Password: "a-long-enough-password", PublicURL: "https://forgeyard.example.com"})
	node := connectFakeAgent(t, ts.URL, server, admin, "nas")
	node.desired(t)
	in := appInput{Name: "snitch", Image: "snitch", Port: 80, User: "1000:100"}

	// An agent that would ignore the user is not given the app.
	var e errorResponse
	if code := postJSON(t, admin, ts.URL+"/api/apps", in, &e); code != http.StatusConflict || !strings.Contains(e.Error, "must be updated") {
		t.Fatalf("old agent: %d %s", code, e.Error)
	}
	node.reconnectWithUser(t, "nas")

	for _, bad := range []string{"root", "1000:", ":1000", "-1", "+1", "01", "1:2:3", "1000:users", "2147483648", "1 000"} {
		wrong := in
		wrong.User = bad
		if code := postJSON(t, admin, ts.URL+"/api/apps", wrong, nil); code != http.StatusBadRequest {
			t.Errorf("user %q accepted: %d", bad, code)
		}
	}
	any := func(*agentpb.AppSpec) bool { return true }
	var app appResponse
	if code := postJSON(t, admin, ts.URL+"/api/apps", in, &app); code != http.StatusCreated || app.User != "1000:100" {
		t.Fatalf("create: %d %+v", code, app)
	}
	if spec := node.lastSpec(t, app.ID, any); spec.GetUser() != "1000:100" || !spec.GetRunning() {
		t.Fatalf("spec: %v", spec)
	}
	// Left empty, the image's own user is back.
	in.User = ""
	id := app.ID
	app = appResponse{}
	if code := putJSON(t, admin, ts.URL+"/api/apps/"+itoa(id), in, &app); code != http.StatusOK || app.User != "" {
		t.Fatalf("reset: %d %+v", code, app)
	}
	if spec := node.lastSpec(t, app.ID, func(a *agentpb.AppSpec) bool { return a.GetUser() == "" }); !spec.GetRunning() {
		t.Fatalf("spec after reset: %v", spec)
	}

	// The node goes back to an older agent: the app is stopped with the reason, not run as someone else.
	in.User = "1000"
	if code := putJSON(t, admin, ts.URL+"/api/apps/"+itoa(app.ID), in, &app); code != http.StatusOK {
		t.Fatalf("set again: %d", code)
	}
	old, err := node.client.Connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_Hello{Hello: &agentpb.Hello{Info: &agentpb.NodeInfo{Hostname: "nas"}}}}); err != nil {
		t.Fatal(err)
	}
	node.stream = old
	if spec := node.lastSpec(t, app.ID, any); spec.GetRunning() {
		t.Fatal("an older agent was asked to run the app")
	}
	get(t, admin, ts.URL+"/api/apps/"+itoa(app.ID), &app)
	if app.State != "error" || !strings.Contains(app.Error, "mis à jour") {
		t.Fatalf("older agent: %+v", app)
	}
}

func TestAppUserWithHostFoldersIsForTheOwner(t *testing.T) {
	base, server, admin, _ := setupStackServer(t)
	node := connectFakeAgent(t, base, server, admin, "host-user", func(h *agentpb.Hello) { h.BindMounts = true })
	node.desired(t)
	node.reconnectWithUser(t, "host-user")
	states := answerBindChecks(node, func(check *agentpb.ValidateBindMounts) *agentpb.BindValidationResult {
		return &agentpb.BindValidationResult{Mounts: check.Mounts}
	})
	var row bindRequestResponse
	if code := postJSON(t, admin, base+"/api/bind-requests", map[string]any{"name": "photos", "image": "alpine:3.21", "port": 80, "user": "1000:100", "nodeId": node.nodeID,
		"bindMounts": []map[string]any{{"source": "/srv/photos", "target": "/photos", "readOnly": false}}}, &row); code != http.StatusCreated || row.Status != "created" || row.Config.User != "1000:100" {
		t.Fatalf("request: %d %+v", code, row)
	}
	<-states
	url := base + "/api/apps/" + itoa(row.AppID)
	clients := map[string]*http.Client{}
	for _, role := range []string{"viewer", "contributor"} {
		clients[role] = bindTestUser(t, server, base, "the-"+role, "user")
		u, err := server.store.GetUserByUsername(t.Context(), sql.NullString{String: "the-" + role, Valid: true})
		if err != nil {
			t.Fatal(err)
		}
		giveRole(t, server, "app", row.AppID, u, role)
	}
	edit := appInput{Image: "alpine:3.21", Port: 81, User: "1000:100"}
	if code := put(t, clients["contributor"], url, edit); code != http.StatusOK {
		t.Fatalf("contributor keeping the user: %d", code)
	}
	for _, user := range []string{"0", ""} {
		edit.User = user
		for role, c := range clients {
			if code := put(t, c, url, edit); code != http.StatusForbidden {
				t.Fatalf("%s setting the user %q: %d", role, user, code)
			}
		}
	}
	edit.User = "1001"
	if code := put(t, admin, url, edit); code != http.StatusOK {
		t.Fatalf("admin setting the user: %d", code)
	}

	// What the agent found reaches the app's page.
	if err := node.stream.Send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_AppStatuses{AppStatuses: &agentpb.AppStatuses{Apps: []*agentpb.AppStatus{{
		AppId: row.AppID, State: "running", RunAs: "1001:0", BindAccess: []*agentpb.BindAccess{{Target: "/photos", Read: "ok", Write: "denied"}}}}}}}); err != nil {
		t.Fatal(err)
	}
	var app appResponse
	for range 100 {
		if get(t, clients["viewer"], url, &app); app.RunAs != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if app.RunAs != "1001:0" || len(app.BindAccess) != 1 || app.BindAccess[0] != (bindRight{Target: "/photos", Read: "ok", Write: "denied"}) {
		t.Fatalf("access: %+v", app)
	}
}
