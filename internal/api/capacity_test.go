package api

import (
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thomas-bsn/forgeyard/internal/agentpb"
	"github.com/thomas-bsn/forgeyard/internal/version"
)

// memory gives a fake node its RAM, in MB: 90 % of it can be reserved.
func memory(mb uint64) func(*agentpb.Hello) {
	return func(h *agentpb.Hello) { h.Info.MemoryBytes = mb << 20 }
}

// drain keeps reading a fake agent's stream, for the tests that do not look at it.
func (f *fakeAgent) drain() {
	go func() {
		for {
			if _, err := f.stream.Recv(); err != nil {
				return
			}
		}
	}()
}

func setupCapacity(t *testing.T) (string, *Server, *http.Client) {
	t.Helper()
	ts, server := newTestServerWithHandle(t)
	admin := newClient()
	post(t, admin, ts.URL+"/api/setup", setupRequest{Token: testToken, InstanceName: "F", Username: "boss",
		Password: "a-long-enough-password", PublicURL: "https://forgeyard.example.com"})
	return ts.URL, server, admin
}

func nginx(name string, mb int, node int64) appInput {
	return appInput{Name: name, Image: "nginx", Port: 80, MemoryMB: mb, NodeID: node}
}

func TestCapacityRefusesWhatDoesNotFit(t *testing.T) {
	url, server, admin := setupCapacity(t)
	node := connectFakeAgent(t, url, server, admin, "nas", memory(2000)) // 1800 MB to reserve
	node.drain()

	var a, b appResponse
	var e errorResponse
	if code := postJSON(t, admin, url+"/api/apps", nginx("a", 1000, 0), &a); code != http.StatusCreated {
		t.Fatalf("first app: %d", code)
	}
	// A stopped app keeps its reservation.
	postJSON(t, admin, url+"/api/apps/"+itoa(a.ID)+"/stop", struct{}{}, nil)
	for _, chosen := range []int64{0, node.nodeID} {
		if code := postJSON(t, admin, url+"/api/apps", nginx("b", 900, chosen), &e); code != http.StatusConflict ||
			!strings.Contains(e.Error, "nas") || !strings.Contains(e.Error, "100 MB of RAM") || !strings.Contains(e.Error, "admin") {
			t.Fatalf("app too big (chosen %d): %d %q", chosen, code, e.Error)
		}
	}
	if code := postJSON(t, admin, url+"/api/apps", nginx("b", 800, 0), &b); code != http.StatusCreated {
		t.Fatalf("app that just fits: %d", code)
	}
	var nodes []nodeResponse
	get(t, admin, url+"/api/admin/nodes", &nodes)
	if c := nodes[0].Capacity; c.MemoryReserved != 1800<<20 || c.MemoryAllocatable != 1800<<20 {
		t.Fatalf("node capacity: %+v", c)
	}
	if code := putJSON(t, admin, url+"/api/apps/"+itoa(b.ID), nginx("", 801, 0), &e); code != http.StatusConflict {
		t.Fatalf("increase on a full node: %d", code)
	}

	// An admin raises the overcommit, for the RAM only.
	if code := putJSON(t, admin, url+"/api/admin/settings/capacity", overcommit{Memory: 150, CPU: 100}, nil); code != http.StatusOK {
		t.Fatalf("overcommit: %d", code)
	}
	if code := putJSON(t, admin, url+"/api/apps/"+itoa(b.ID), nginx("", 1700, 0), &b); code != http.StatusOK || b.MemoryMB != 1700 {
		t.Fatalf("increase after the overcommit: %d %+v", code, b)
	}

	// Back over the limit, as an upgraded install may be: what exists keeps working, only growing is refused.
	putJSON(t, admin, url+"/api/admin/settings/capacity", overcommit{Memory: 100, CPU: 100}, nil)
	for _, action := range []string{"start", "redeploy"} {
		if code := postJSON(t, admin, url+"/api/apps/"+itoa(a.ID)+"/"+action, struct{}{}, nil); code != http.StatusOK {
			t.Fatalf("%s over the limit: %d", action, code)
		}
	}
	for mb, want := range map[int]int{1700: http.StatusOK, 1750: http.StatusConflict} {
		if code := putJSON(t, admin, url+"/api/apps/"+itoa(b.ID), nginx("", mb, 0), nil); code != want {
			t.Fatalf("edit to %d MB over the limit: %d, want %d", mb, code, want)
		}
	}
	if code := putJSON(t, admin, url+"/api/apps/"+itoa(b.ID), nginx("", 1600, 0), nil); code != http.StatusOK {
		t.Fatalf("decrease over the limit: %d", code)
	}
}

func TestCapacityLastRoomGoesToOne(t *testing.T) {
	url, server, admin := setupCapacity(t)
	connectFakeAgent(t, url, server, admin, "nas", memory(1000)).drain()
	var wg sync.WaitGroup
	codes := make(chan int, 8)
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes <- postJSON(t, admin, url+"/api/apps", nginx("app"+itoa(int64(i)), 600, 0), nil)
		}()
	}
	wg.Wait()
	close(codes)
	got := map[int]int{}
	for c := range codes {
		got[c]++
	}
	if got[http.StatusCreated] != 1 || got[http.StatusConflict] != 7 {
		t.Fatalf("answers: %v", got)
	}
}

func TestCapacityAcrossNodes(t *testing.T) {
	url, server, admin := setupCapacity(t)
	big := connectFakeAgent(t, url, server, admin, "big", memory(2000))
	small := connectFakeAgent(t, url, server, admin, "small", memory(1000))
	big.drain()
	small.drain()
	var a, b appResponse
	var e errorResponse
	postJSON(t, admin, url+"/api/apps", nginx("a", 1500, 0), &a)
	// The recommended node is full: another one takes it.
	if code := postJSON(t, admin, url+"/api/apps", nginx("b", 700, 0), &b); code != http.StatusCreated || a.NodeID != big.nodeID || b.NodeID != small.nodeID {
		t.Fatalf("placement: %d a on %d, b on %d", code, a.NodeID, b.NodeID)
	}
	if code := postJSON(t, admin, url+"/api/apps", nginx("c", 700, 0), &e); code != http.StatusConflict || !strings.Contains(e.Error, "no online node") {
		t.Fatalf("no room anywhere: %d %q", code, e.Error)
	}
	if code := postJSON(t, admin, url+"/api/admin/apps/"+itoa(a.ID)+"/move", map[string]any{"nodeId": small.nodeID}, &e); code != http.StatusConflict || !strings.Contains(e.Error, "MB of RAM") {
		t.Fatalf("move to a full node: %d %q", code, e.Error)
	}
	// While it moves, an app counts on both nodes.
	putJSON(t, admin, url+"/api/apps/"+itoa(a.ID), nginx("", 1000, 0), nil)
	if code := postJSON(t, admin, url+"/api/admin/apps/"+itoa(b.ID)+"/move", map[string]any{"nodeId": big.nodeID}, nil); code != http.StatusOK {
		t.Fatalf("move with room: %d", code)
	}
	var choices []nodeChoice
	get(t, admin, url+"/api/admin/nodes/choices", &choices)
	want := map[int64]int64{big.nodeID: 1700 << 20, small.nodeID: 700 << 20}
	for _, c := range choices {
		if c.MemoryReserved != want[c.ID] {
			t.Errorf("%s reserves %d MB while the app moves", c.Name, c.MemoryReserved>>20)
		}
	}
	if len(choices) != 2 {
		t.Fatalf("choices: %+v", choices)
	}
}

func TestCapacityCountsExternalContainers(t *testing.T) {
	url, server, admin := setupCapacity(t)
	node := connectFakeAgent(t, url, server, admin, "nas", memory(2000))
	node.drain()
	if err := node.stream.Send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_ExternalContainers{ExternalContainers: &agentpb.ExternalContainers{
		Containers: []*agentpb.ExternalContainer{{Id: "x", Name: "plex", State: "running", MemoryUsedBytes: 1000 << 20}}}}}); err != nil {
		t.Fatal(err)
	}
	for range 100 {
		if _, ok := server.nodes.ExternalContainer(node.nodeID, "x"); ok {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if code := postJSON(t, admin, url+"/api/apps", nginx("a", 900, 0), nil); code != http.StatusConflict {
		t.Fatalf("app over what a container uses: %d", code)
	}
	if code := postJSON(t, admin, url+"/api/apps", nginx("a", 800, 0), nil); code != http.StatusCreated {
		t.Fatalf("app beside a container: %d", code)
	}
}

func TestCapacityCPU(t *testing.T) {
	url, server, admin := setupCapacity(t)
	node := connectFakeAgent(t, url, server, admin, "nas", memory(8000)) // 2 cores: 1.8 to reserve
	node.desired(t)
	withCPU := func(name string, cores float64) appInput {
		in := nginx(name, 256, 0)
		in.CPUReservation = cores
		return in
	}
	for _, bad := range []float64{-1, 0.001, 1000} {
		if code := postJSON(t, admin, url+"/api/apps", withCPU("bad", bad), nil); code != http.StatusBadRequest {
			t.Errorf("%v cores: %d", bad, code)
		}
	}
	var a, free appResponse
	var e errorResponse
	if code := postJSON(t, admin, url+"/api/apps", withCPU("a", 1.5), &a); code != http.StatusCreated || a.CPUReservation != 1.5 {
		t.Fatalf("CPU reservation: %d %+v", code, a)
	}
	if spec := node.lastSpec(t, a.ID, func(*agentpb.AppSpec) bool { return true }); spec.GetCpuMillis() != 1500 {
		t.Fatalf("spec: %v", spec)
	}
	if code := postJSON(t, admin, url+"/api/apps", withCPU("b", 0.5), &e); code != http.StatusConflict || !strings.Contains(e.Error, "0.2 CPU") {
		t.Fatalf("too much CPU: %d %q", code, e.Error)
	}
	// Reserving no CPU always fits, and leaves the container as before.
	if code := postJSON(t, admin, url+"/api/apps", withCPU("free", 0), &free); code != http.StatusCreated {
		t.Fatalf("no CPU reserved: %d", code)
	}
	if spec := node.lastSpec(t, free.ID, func(*agentpb.AppSpec) bool { return true }); spec.GetCpuMillis() != 0 {
		t.Fatalf("spec without CPU: %v", spec)
	}
	if code := putJSON(t, admin, url+"/api/apps/"+itoa(free.ID), withCPU("", 0.4), nil); code != http.StatusConflict {
		t.Fatalf("CPU increase: %d", code)
	}
}

func TestCapacityOfProjects(t *testing.T) {
	url, server, admin := setupCapacity(t)
	node := connectFakeAgent(t, url, server, admin, "nas", memory(2000))
	node.drain()
	project := func(services ...string) stackInput {
		return stackInput{Name: "shop", Compose: "services:\n" + strings.Join(services, "")}
	}
	svc := func(name, mem string) string {
		return "  " + name + ":\n    image: nginx\n    mem_limit: " + mem + "\n"
	}
	reserving := "  worker:\n    image: nginx\n    deploy: { resources: { limits: { memory: 700m }, reservations: { cpus: '0.5' } } }\n"

	// All the services of a project count together.
	var e errorResponse
	if code := postJSON(t, admin, url+"/api/stacks", project(svc("api", "1000m"), svc("db", "1000m")), &e); code != http.StatusConflict || !strings.Contains(e.Error, "200 MB of RAM") {
		t.Fatalf("project too big: %d %q", code, e.Error)
	}
	var st stackResponse
	if code := postJSON(t, admin, url+"/api/stacks", project(svc("api", "1000m"), reserving), &st); code != http.StatusCreated {
		t.Fatalf("project: %d", code)
	}
	var nodes []nodeResponse
	get(t, admin, url+"/api/admin/nodes", &nodes)
	if c := nodes[0].Capacity; c.MemoryReserved != 1700<<20 || c.CPUReserved != 0.5 {
		t.Fatalf("reserved by the project: %+v", c)
	}

	// A refused edit leaves every service in place, also the ones it removed.
	if code := putJSON(t, admin, url+"/api/stacks/"+itoa(st.ID), project(svc("api", "1200m"), svc("db", "700m")), &e); code != http.StatusConflict {
		t.Fatalf("edit too big: %d %q", code, e.Error)
	}
	get(t, admin, url+"/api/stacks/"+itoa(st.ID), &st)
	if len(st.Services) != 2 || !strings.Contains(st.Compose, "worker") {
		t.Fatalf("a refused edit changed the project: %+v", st.Services)
	}
	if code := putJSON(t, admin, url+"/api/stacks/"+itoa(st.ID)+"/services/api/memory", map[string]int{"memoryMb": 1200}, nil); code != http.StatusConflict {
		t.Fatalf("service memory too big: %d", code)
	}
	// What a removed service frees counts for the ones that replace it.
	if code := putJSON(t, admin, url+"/api/stacks/"+itoa(st.ID), project(svc("api", "1000m"), svc("db", "800m")), &st); code != http.StatusOK || len(st.Services) != 2 {
		t.Fatalf("edit that fits: %d %+v", code, st.Services)
	}
}

func TestCapacityOfApprovedBindRequests(t *testing.T) {
	url, server, admin := setupCapacity(t)
	node := connectFakeAgent(t, url, server, admin, "nas", memory(1000), func(h *agentpb.Hello) { h.BindMounts = true })
	answerBindChecks(node, func(check *agentpb.ValidateBindMounts) *agentpb.BindValidationResult {
		return &agentpb.BindValidationResult{Mounts: check.Mounts}
	})
	request := func(name string, mb int) map[string]any {
		return map[string]any{"name": name, "image": "nginx", "port": 80, "memoryMb": mb, "nodeId": node.nodeID,
			"bindMounts": []map[string]any{{"source": "/srv/media", "target": "/media"}}}
	}
	stack := map[string]any{"nodeId": node.nodeID, "stack": map[string]any{"name": "media",
		"compose": "services:\n  media:\n    image: nginx\n    mem_limit: 600m\n    volumes: ['/srv/media:/media']\n"}}
	// A superadmin's own request is approved at once.
	var row bindRequestResponse
	postJSON(t, admin, url+"/api/bind-requests", request("first", 600), &row)
	if row.Status != "created" {
		t.Fatalf("request that fits: %+v", row)
	}
	for what, body := range map[string]any{"app": request("second", 600), "project": stack} {
		row = bindRequestResponse{}
		postJSON(t, admin, url+"/api/bind-requests", body, &row)
		if row.Status != "failed" || !strings.Contains(row.Reason, "300 M") {
			t.Errorf("%s over the capacity: %s %q", what, row.Status, row.Reason)
		}
	}
}

// An approved request moving an app or a project with host folders is checked like any move.
func TestCapacityOfApprovedBindMoves(t *testing.T) {
	url, server, admin := setupCapacity(t)
	withBinds := func(h *agentpb.Hello) { h.BindMounts = true }
	from := connectFakeAgent(t, url, server, admin, "from", memory(2000), withBinds)
	to := connectFakeAgent(t, url, server, admin, "to", memory(1000), withBinds)
	for _, n := range []*fakeAgent{from, to} {
		answerBindChecks(n, func(check *agentpb.ValidateBindMounts) *agentpb.BindValidationResult {
			return &agentpb.BindValidationResult{Mounts: check.Mounts}
		})
	}
	if code := postJSON(t, admin, url+"/api/apps", nginx("there", 500, to.nodeID), nil); code != http.StatusCreated {
		t.Fatalf("app on the target: %d", code)
	}
	binds := []map[string]any{{"source": "/srv/media", "target": "/media"}}
	source := "services:\n  media:\n    image: nginx\n    volumes: ['/srv/media:/media']\n" // 512 MB, the default
	var app, stack, row bindRequestResponse
	postJSON(t, admin, url+"/api/bind-requests", map[string]any{"name": "app", "image": "nginx", "port": 80, "memoryMb": 500, "nodeId": from.nodeID, "bindMounts": binds}, &app)
	postJSON(t, admin, url+"/api/bind-requests", map[string]any{"nodeId": from.nodeID, "stack": map[string]any{"name": "media", "compose": source}}, &stack)
	if app.AppID == 0 || stack.StackID == 0 {
		t.Fatalf("requests: %+v %+v", app, stack)
	}
	postJSON(t, admin, url+"/api/apps/"+itoa(app.AppID)+"/stop", struct{}{}, nil)
	postJSON(t, admin, url+"/api/stacks/"+itoa(stack.StackID)+"/stop", struct{}{}, nil)
	for what, change := range map[string]map[string]any{
		"100 MB": {"resourceId": app.AppID, "resourceType": "app", "nodeId": to.nodeID, "bindMounts": binds},
		"112 MB": {"resourceId": stack.StackID, "resourceType": "stack", "nodeId": to.nodeID, "stack": map[string]any{"name": "media", "compose": source}},
	} {
		row = bindRequestResponse{}
		postJSON(t, admin, url+"/api/bind-requests", map[string]any{"change": change}, &row)
		if row.Status != "failed" || !strings.Contains(strings.ReplaceAll(row.Reason, "Mo", "MB"), what) {
			t.Errorf("move of a %v to a full node: %s %q", change["resourceType"], row.Status, row.Reason)
		}
	}
}

// An agent of another version may not know CPU reservations: refused rather than silently ignored.
func TestCPUReservationNeedsAnUpToDateAgent(t *testing.T) {
	url, server, admin := setupCapacity(t)
	connectFakeAgent(t, url, server, admin, "old").drain()
	version.Commit = "newer"
	t.Cleanup(func() { version.Commit = "" })
	in := nginx("a", 256, 0)
	in.CPUReservation = 1
	var e errorResponse
	if code := postJSON(t, admin, url+"/api/apps", in, &e); code != http.StatusConflict || !strings.Contains(e.Error, "up-to-date agent") {
		t.Fatalf("CPU on an old agent: %d %q", code, e.Error)
	}
	if code := postJSON(t, admin, url+"/api/apps", nginx("a", 256, 0), nil); code != http.StatusCreated {
		t.Fatalf("app without CPU on an old agent: %d", code)
	}
}

func TestOvercommitIsForAdmins(t *testing.T) {
	url, server, superadmin := setupCapacity(t)
	path := url + "/api/admin/settings/capacity"
	var got overcommit
	if code := get(t, superadmin, path, &got); code != http.StatusOK || got != (overcommit{Memory: 100, CPU: 100}) {
		t.Fatalf("default: %d %+v", code, got)
	}
	for _, bad := range []overcommit{{}, {Memory: 99, CPU: 100}, {Memory: 100, CPU: 1001}} {
		if code := putJSON(t, superadmin, path, bad, nil); code != http.StatusBadRequest {
			t.Errorf("%+v: %d", bad, code)
		}
	}
	user, _ := loginAs(t, url, "lea", server)
	if code := putJSON(t, user, path, overcommit{Memory: 200, CPU: 200}, nil); code != http.StatusForbidden {
		t.Fatalf("a user set the overcommit: %d", code)
	}
	admin := bindTestUser(t, server, url, "staff", "admin")
	if code := putJSON(t, admin, path, overcommit{Memory: 200, CPU: 300}, &got); code != http.StatusOK || got != (overcommit{Memory: 200, CPU: 300}) {
		t.Fatalf("an admin: %d %+v", code, got)
	}
}
