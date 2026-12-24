package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"testing"

	"github.com/libdns/libdns"
	"github.com/thomas-bsn/forgeyard/internal/agentpb"
	"github.com/thomas-bsn/forgeyard/internal/dns"
	"github.com/thomas-bsn/forgeyard/internal/dns/dnstest"
	"github.com/thomas-bsn/forgeyard/internal/store/db"
)

// slowDNS runs a function during each call to the provider: what happens while a request waits for it.
type slowDNS struct {
	dns.Provider
	during func()
}

func (p slowDNS) GetRecords(ctx context.Context, zone string) ([]libdns.Record, error) {
	p.during()
	return p.Provider.GetRecords(ctx, zone)
}

func (p slowDNS) SetRecords(ctx context.Context, zone string, records []libdns.Record) ([]libdns.Record, error) {
	p.during()
	return p.Provider.SetRecords(ctx, zone, records)
}

// An account suspended while a request starts one of its apps gets nothing started.
func TestSuspensionDuringAStart(t *testing.T) {
	base, server, admin, _ := setupStackServer(t)
	lea, leaUser := loginAs(t, base, "lea", server)
	during := func() {}
	mem := dnstest.New("example.com.")
	server.newDNSProvider = func(string, map[string]string) (dns.Provider, error) {
		return slowDNS{mem, func() { during() }}, nil
	}
	setSuspended := func(on int) {
		t.Helper()
		if _, err := server.store.DB.Exec(`UPDATE users SET apps_suspended = ? WHERE id = ?`, on, leaUser.ID); err != nil {
			t.Fatal(err)
		}
	}
	suspend := func() {
		setSuspended(1)
		if _, err := server.store.DB.Exec(`UPDATE apps SET running = 0 WHERE owner_id = ?`, leaUser.ID); err != nil {
			t.Fatal(err)
		}
	}
	noneRuns := func(what string) {
		t.Helper()
		var n int
		if err := server.store.DB.QueryRow(`SELECT COUNT(*) FROM apps WHERE owner_id = ? AND running = 1`, leaUser.ID).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s: %d apps of a suspended account run (%v)", what, n, err)
		}
		during = func() {}
		setSuspended(0)
	}
	project := func(image string) string {
		return "services:\n  web:\n    image: " + image + "\n    x-forgeyard: { expose: { port: 80 } }\n"
	}

	var app appResponse
	if code := postJSON(t, lea, base+"/api/apps", appInput{Name: "one", Image: "nginx", Port: 80}, &app); code != http.StatusCreated {
		t.Fatalf("create: %d", code)
	}
	var st stackResponse
	if code := postJSON(t, lea, base+"/api/stacks", stackInput{Name: "blog", Compose: project("nginx")}, &st); code != http.StatusCreated {
		t.Fatalf("create: %d", code)
	}

	during = suspend
	if code := postJSON(t, lea, base+"/api/apps", appInput{Name: "two", Image: "nginx", Port: 80}, nil); code != http.StatusForbidden {
		t.Errorf("creating an app: %d", code)
	}
	noneRuns("creating an app")
	during = suspend
	if code := postJSON(t, lea, base+"/api/stacks", stackInput{Name: "wiki", Compose: project("nginx")}, nil); code != http.StatusForbidden {
		t.Errorf("creating a project: %d", code)
	}
	noneRuns("creating a project")

	stackURL := base + "/api/stacks/" + itoa(st.ID)
	suspend()
	if code := putJSON(t, lea, stackURL, stackInput{Compose: project("nginx:alpine")}, nil); code != http.StatusForbidden {
		t.Errorf("editing a project: %d", code)
	}
	noneRuns("editing a project")
	suspend()
	if code := postJSON(t, lea, stackURL+"/start", struct{}{}, nil); code != http.StatusForbidden {
		t.Errorf("starting a project: %d", code)
	}
	noneRuns("starting a project")

	suspend()
	err := server.store.InTx(t.Context(), func(q *db.Queries) error {
		a, err := q.GetApp(t.Context(), app.ID)
		if err == nil {
			_, err = startRestored(t.Context(), q, a)
		}
		return err
	})
	if !errors.Is(err, errOwnerSuspended) {
		t.Errorf("going back to a version: %v", err)
	}
	noneRuns("going back to a version")

	// Given to a suspended account, running apps stop.
	if code := postJSON(t, admin, base+"/api/apps", appInput{Name: "gift", Image: "nginx", Port: 80}, &app); code != http.StatusCreated {
		t.Fatalf("create: %d", code)
	}
	if code := postJSON(t, admin, base+"/api/stacks", stackInput{Name: "gifts", Compose: project("nginx")}, &st); code != http.StatusCreated {
		t.Fatalf("create: %d", code)
	}
	suspend()
	for _, url := range []string{"/api/apps/" + itoa(app.ID), "/api/stacks/" + itoa(st.ID)} {
		if code := postJSON(t, admin, base+url+"/transfer", transferInput{UserID: leaUser.ID}, nil); code != http.StatusOK {
			t.Errorf("transfer: %d", code)
		}
	}
	noneRuns("transfer")
}

// The same while a superadmin approves host folders, for an app and for a project.
func TestSuspensionDuringABindApproval(t *testing.T) {
	base, server, superadmin, _ := setupStackServer(t)
	node := connectFakeAgent(t, base, server, superadmin, "media-node", func(h *agentpb.Hello) { h.BindMounts = true })
	node.desired(t)
	states := answerBindChecks(node, func(check *agentpb.ValidateBindMounts) *agentpb.BindValidationResult {
		return &agentpb.BindValidationResult{Mounts: check.Mounts}
	})
	go func() {
		for range states {
		}
	}()
	lea, leaUser := loginAs(t, base, "lea", server)
	mem := dnstest.New("example.com.")
	server.newDNSProvider = func(string, map[string]string) (dns.Provider, error) {
		return slowDNS{mem, func() {
			if _, err := server.store.DB.Exec(`UPDATE users SET apps_suspended = 1 WHERE id = ?`, leaUser.ID); err != nil {
				t.Error(err)
			}
		}}, nil
	}
	for name, input := range map[string]map[string]any{
		"app":     {"name": "media", "image": "nginx", "port": 80, "nodeId": node.nodeID, "bindMounts": []map[string]any{{"source": "/srv/media", "target": "/media"}}},
		"project": {"nodeId": node.nodeID, "stack": map[string]any{"name": "blog", "compose": "services:\n  web:\n    image: nginx\n    volumes: [\"/srv/web:/site:ro\"]\n    x-forgeyard: { expose: { port: 80 } }\n"}},
	} {
		if _, err := server.store.DB.Exec(`UPDATE users SET apps_suspended = 0`); err != nil {
			t.Fatal(err)
		}
		var row bindRequestResponse
		if code := postJSON(t, lea, base+"/api/bind-requests", input, &row); code != http.StatusCreated {
			t.Fatalf("%s: %d", name, code)
		}
		if code := postJSON(t, superadmin, base+"/api/admin/bind-requests/"+itoa(row.ID)+"/approve", struct{}{}, nil); code != http.StatusConflict {
			t.Errorf("%s: %d", name, code)
		}
		var running sql.NullInt64
		if err := server.store.DB.QueryRow(`SELECT SUM(running) FROM apps WHERE owner_id = ?`, leaUser.ID).Scan(&running); err != nil || !running.Valid || running.Int64 != 0 {
			t.Errorf("%s: running %v (%v)", name, running, err)
		}
	}
}
