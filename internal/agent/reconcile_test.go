package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thomas-bsn/forgeyard/internal/agentpb"
	"github.com/thomas-bsn/forgeyard/internal/docker"
)

// nodeDocker answers as the Docker of a node, with its containers and images. A build or a pull lasts until
// release gives its image, or until whoever asked goes away.
type nodeDocker struct {
	mu         sync.Mutex
	containers map[string]*docker.Container
	images     map[string]string // tag → ID
	apps       map[string]string // image ID → the app it was built for
	fetching   map[string]chan struct{}
	fetched    []string // every build and pull asked
	cancelled  []string
	health     string // of the containers started from now on
	pullFails  bool
}

func newNodeDocker(t *testing.T) (*nodeDocker, *Reconciler) {
	t.Helper()
	d := &nodeDocker{containers: map[string]*docker.Container{}, images: map[string]string{}, apps: map[string]string{}, fetching: map[string]chan struct{}{}}
	return d, serveDocker(t, d)
}

func (d *nodeDocker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	path := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case path[0] == "build":
		io.Copy(io.Discard, r.Body)
		d.fetch(w, r, r.URL.Query().Get("t"))
	case r.URL.Path == "/images/create":
		image := r.URL.Query().Get("fromImage")
		if d.pullFails {
			d.fetched = append(d.fetched, image)
			io.WriteString(w, `{"error":"no such image"}`)
			return
		}
		d.fetch(w, r, image)
	case r.URL.Path == "/images/json":
		var filters map[string][]string
		json.Unmarshal([]byte(r.URL.Query().Get("filters")), &filters)
		out := []docker.Image{}
		for id, app := range d.apps {
			img := docker.Image{ID: id}
			for tag, of := range d.images {
				if of == id && (filters["reference"] == nil || strings.HasPrefix(tag, filters["reference"][0]+":")) {
					img.RepoTags = append(img.RepoTags, tag)
				}
			}
			if len(img.RepoTags) > 0 || slices.Contains(filters["label"], labelImageApp+"="+app) {
				out = append(out, img)
			}
		}
		json.NewEncoder(w).Encode(out)
	case path[0] == "images" && path[len(path)-1] == "tag":
		d.images[r.URL.Query().Get("repo")+":"+r.URL.Query().Get("tag")] = path[1]
	case path[0] == "images" && r.Method == http.MethodGet:
		ref := strings.Join(path[1:len(path)-1], "/")
		id := d.images[ref]
		if _, ok := d.apps[ref]; ok {
			id = ref
		}
		if id != "" {
			json.NewEncoder(w).Encode(map[string]string{"Id": id})
			return
		}
		http.NotFound(w, r)
	case path[0] == "images" && r.Method == http.MethodDelete:
		ref := strings.Join(path[1:], "/")
		id := cmp.Or(d.images[ref], ref)
		delete(d.images, ref)
		if !slices.Contains(slices.Collect(maps.Values(d.images)), id) {
			delete(d.apps, id)
		}
	case r.URL.Path == "/containers/json":
		type summary struct{ Names []string }
		out := []summary{}
		for name := range d.containers {
			out = append(out, summary{[]string{"/" + name}})
		}
		json.NewEncoder(w).Encode(out)
	case r.URL.Path == "/containers/create":
		ct := &docker.Container{}
		if err := json.NewDecoder(r.Body).Decode(&ct.Config); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		ct.State.Status, ct.Image = "created", d.images[ct.Config.Image]
		d.containers[r.URL.Query().Get("name")] = ct
	case path[0] == "networks" && len(path) > 1:
		io.WriteString(w, "{}")
	case path[0] == "containers":
		ct := d.containers[path[1]]
		if ct == nil {
			http.NotFound(w, r)
			return
		}
		switch {
		case r.Method == http.MethodDelete:
			delete(d.containers, path[1])
		case path[2] == "json":
			json.NewEncoder(w).Encode(ct)
		case path[2] == "start":
			ct.State.Status, ct.State.Running, ct.State.StartedAt = "running", true, time.Now().Add(-time.Minute).Format(time.RFC3339Nano)
			if d.health != "" {
				json.Unmarshal([]byte(`{"Health":{"Status":"`+d.health+`"}}`), &ct.State)
			}
		case path[2] == "stop":
			ct.State.Status, ct.State.Running = "exited", false
		case path[2] == "rename":
			delete(d.containers, path[1])
			d.containers[r.URL.Query().Get("name")] = ct
		}
	default:
		io.WriteString(w, "[]")
	}
}

// fetch waits outside the lock.
func (d *nodeDocker) fetch(w http.ResponseWriter, r *http.Request, image string) {
	released := make(chan struct{})
	d.fetching[image] = released
	d.fetched = append(d.fetched, image)
	d.mu.Unlock()
	w.WriteHeader(http.StatusOK)
	w.(http.Flusher).Flush()
	select {
	case <-released:
		d.mu.Lock()
		id := fmt.Sprintf("sha256:%d", len(d.fetched))
		var labels map[string]string
		json.Unmarshal([]byte(r.URL.Query().Get("labels")), &labels)
		d.images[image], d.apps[id] = id, labels[labelImageApp]
	case <-r.Context().Done():
		d.mu.Lock()
		d.cancelled = append(d.cancelled, image)
	}
	delete(d.fetching, image)
}

func (d *nodeDocker) release(image string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if c := d.fetching[image]; c != nil {
		close(c)
		delete(d.fetching, image)
	}
}

// run adds a container that already runs an app as it is asked.
func (d *nodeDocker) run(app *agentpb.AppSpec) {
	d.mu.Lock()
	defer d.mu.Unlock()
	ct := &docker.Container{}
	ct.Config.Image, ct.Config.Labels = app.GetImage(), map[string]string{labelSpec: appHash(app, "")}
	ct.State.Status, ct.State.Running = "running", true
	d.containers[containerName(app.GetId())] = ct
}

func (d *nodeDocker) state(name string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if ct := d.containers[name]; ct != nil {
		return ct.Config.Image + " " + ct.State.Status
	}
	return ""
}

// soon waits a moment, much less than a build or a rollout may take.
func (d *nodeDocker) soon(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 250 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	t.Fatalf("%s: not done. Containers %v, fetched %v, cancelled %v", what, d.containers, d.fetched, d.cancelled)
}

func (d *nodeDocker) isFetching(image string) func() bool {
	return func() bool { d.mu.Lock(); defer d.mu.Unlock(); return d.fetching[image] != nil }
}

func (d *nodeDocker) wasCancelled(image string) func() bool {
	return func() bool { d.mu.Lock(); defer d.mu.Unlock(); return slices.Contains(d.cancelled, image) }
}

func (d *nodeDocker) is(name, state string) func() bool {
	return func() bool { return d.state(name) == state }
}

func dockerfileApp(id int64, image string) *agentpb.AppSpec {
	return &agentpb.AppSpec{Id: id, Name: "a", Image: image, Dockerfile: "FROM " + image, Running: true}
}

func stopped(app *agentpb.AppSpec) *agentpb.AppSpec {
	return &agentpb.AppSpec{Id: app.Id, Name: app.Name, Image: app.Image, Dockerfile: app.Dockerfile}
}

func desire(r *Reconciler, apps ...*agentpb.AppSpec) {
	r.SetDesired(&agentpb.DesiredState{Apps: apps})
}

func startReconciler(t *testing.T, r *Reconciler) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { r.Run(ctx); close(ended) }()
	t.Cleanup(func() { cancel(); <-ended })
}

// A build that lasts holds neither the stops nor the removals of the node, and one nobody wants is given up.
func TestLongBuildHoldsNothing(t *testing.T) {
	d, r := newNodeDocker(t)
	slow, two, three := dockerfileApp(1, "forgeyard/slow:1"), dockerfileApp(2, "forgeyard/two:1"), dockerfileApp(3, "forgeyard/three:1")
	d.run(two)
	d.run(three)
	startReconciler(t, r)
	desire(r, slow, two, three)
	d.soon(t, "building", d.isFetching("forgeyard/slow:1"))
	if st := r.Statuses(t.Context()); st[0].GetState() != "building" || st[1].GetState() != "running" {
		t.Fatalf("statuses: %v", st)
	}

	desire(r, slow, stopped(two)) // and three is deleted
	d.soon(t, "stopping an app", d.is(containerName(2), "forgeyard/two:1 exited"))
	d.soon(t, "removing an app", d.is(containerName(3), ""))
	if !d.isFetching("forgeyard/slow:1")() {
		t.Fatal("the build of another app was given up")
	}

	next := dockerfileApp(1, "forgeyard/slow:2")
	desire(r, next)
	d.soon(t, "giving up the replaced build", d.wasCancelled("forgeyard/slow:1"))
	d.soon(t, "building the next version", d.isFetching("forgeyard/slow:2"))
	d.release("forgeyard/slow:2")
	d.soon(t, "starting it", d.is(containerName(1), "forgeyard/slow:2 running"))

	last := dockerfileApp(1, "forgeyard/slow:3")
	desire(r, last)
	d.soon(t, "building", d.isFetching("forgeyard/slow:3"))
	desire(r, stopped(last))
	d.soon(t, "giving up the build of a stopped app", d.wasCancelled("forgeyard/slow:3"))
	d.soon(t, "stopping it", func() bool { return !strings.HasSuffix(d.state(containerName(1)), "running") })
	desire(r, dockerfileApp(4, "forgeyard/four:1"))
	d.soon(t, "building", d.isFetching("forgeyard/four:1"))
	desire(r)
	d.soon(t, "giving up the build of a deleted app", d.wasCancelled("forgeyard/four:1"))
	if st := d.state(containerName(4)); st != "" {
		t.Fatalf("a deleted app has a container: %s", st)
	}
}

// The wait for a new version to be ready does not hold them either.
func TestRolloutHoldsNoStop(t *testing.T) {
	d, r := newNodeDocker(t)
	one, two := dockerfileApp(1, "forgeyard/one:1"), dockerfileApp(2, "forgeyard/two:1")
	d.run(one)
	d.run(two)
	d.health = "starting"
	startReconciler(t, r)
	next := containerName(1) + "-next"
	desire(r, dockerfileApp(1, "forgeyard/one:2"), two)
	d.soon(t, "building", d.isFetching("forgeyard/one:2"))
	d.release("forgeyard/one:2")
	d.soon(t, "starting next to the old version", d.is(next, "forgeyard/one:2 running"))

	desire(r, dockerfileApp(1, "forgeyard/one:2"), stopped(two))
	d.soon(t, "stopping another app", d.is(containerName(2), "forgeyard/two:1 exited"))
	if d.state(next) == "" || d.state(containerName(1)) != "forgeyard/one:1 running" {
		t.Fatal("the rollout did not go on")
	}
	desire(r)
	d.soon(t, "removing the app", func() bool { return d.state(containerName(1)) == "" && d.state(next) == "" })
}

// While the next version of a service is fetched, what depends on it does not start on the previous one.
func TestDependentsWaitForTheVersionBeingFetched(t *testing.T) {
	d, r := newNodeDocker(t)
	service := func(id int64, image string, gen int64, st *agentpb.StackService) *agentpb.AppSpec {
		return &agentpb.AppSpec{Id: id, Name: image, Image: image, Generation: gen, Running: true, Stack: st}
	}
	spec := func(gen int64) []*agentpb.AppSpec {
		vol := []*agentpb.NamedVolume{{Name: "v", Target: "/v"}} // replaced, not rolled out: shorter
		return []*agentpb.AppSpec{
			service(1, "db:1", gen, &agentpb.StackService{Service: "db", Volumes: vol}),
			service(2, "web:1", gen, &agentpb.StackService{Service: "web", Volumes: vol, DependsOn: []*agentpb.Dependency{{AppId: 1, Service: "db", Condition: condStarted}}}),
		}
	}
	for _, app := range spec(1) {
		d.run(app)
	}
	startReconciler(t, r)
	desire(r, spec(2)...)
	d.soon(t, "pulling", d.isFetching("db:1"))
	time.Sleep(100 * time.Millisecond)
	if d.isFetching("web:1")() || d.state(containerName(1)) != "db:1 running" || d.state(containerName(2)) != "web:1 running" {
		t.Fatal("web did not wait for db, or a running version went before the next one was there")
	}
	d.release("db:1")
	d.soon(t, "then web", d.isFetching("web:1"))
	d.release("web:1")
	hash := appHash(spec(2)[1], "")
	d.soon(t, "web replaced", func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		ct := d.containers[containerName(2)]
		return ct != nil && ct.State.Running && ct.Config.Labels[labelSpec] == hash
	})
}

// Pulls that fail wait for the next resync: each one's end does not start the others again.
func TestFailedPullsAreNotRepeatedInALoop(t *testing.T) {
	d, r := newNodeDocker(t)
	d.pullFails = true
	startReconciler(t, r)
	desire(r, &agentpb.AppSpec{Id: 1, Image: "one:1", Running: true}, &agentpb.AppSpec{Id: 2, Image: "two:1", Running: true})
	d.soon(t, "both fail", func() bool {
		st := r.Statuses(t.Context())
		return st[0].GetState() == "error" && st[1].GetState() == "error"
	})
	time.Sleep(200 * time.Millisecond)
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.fetched) != 2 {
		t.Fatalf("%d pulls: %v", len(d.fetched), d.fetched)
	}
}

// The node keeps the images of the last two versions replaced, whichever they are, and none of a deleted app.
func TestReplacedImagesAreKept(t *testing.T) {
	d, r := newNodeDocker(t)
	startReconciler(t, r)
	gen := int64(0)
	online := func(image, built string) {
		t.Helper()
		gen++
		app := dockerfileApp(1, image)
		app.Generation, app.BuiltImage, app.Volumes = gen, built, []string{"/data"} // replaced, not rolled out: shorter
		desire(r, app)
		if built == "" {
			d.soon(t, "building", d.isFetching(image))
			d.release(image)
		}
		hash := appHash(app, "")
		d.soon(t, "running "+image, func() bool {
			d.mu.Lock()
			defer d.mu.Unlock()
			ct := d.containers[containerName(1)]
			return ct != nil && ct.State.Running && ct.Config.Labels[labelSpec] == hash
		})
	}
	left := func(want string) {
		t.Helper()
		d.mu.Lock()
		defer d.mu.Unlock()
		if got := fmt.Sprint(d.images); got != want || len(d.apps) != len(d.images) {
			t.Fatalf("images %s, want %s (%v)", got, want, d.apps)
		}
	}
	online("forgeyard/a:x", "") // sha256:1
	online("forgeyard/a:y", "") // sha256:2
	online("forgeyard/a:y", "") // sha256:3, the same Dockerfile built again
	left("map[forgeyard/a:previous-1:sha256:2 forgeyard/a:previous-2:sha256:1 forgeyard/a:y:sha256:3]")
	online("forgeyard/a:z", "") // sha256:4
	left("map[forgeyard/a:previous-1:sha256:3 forgeyard/a:previous-2:sha256:2 forgeyard/a:z:sha256:4]")
	// Back to the oldest: nothing is built, and the version it replaces is kept.
	online("forgeyard/a:y", "sha256:2")
	left("map[forgeyard/a:previous-1:sha256:4 forgeyard/a:previous-2:sha256:3 forgeyard/a:y:sha256:2]")

	desire(r)
	d.soon(t, "removing the app", func() bool { d.mu.Lock(); defer d.mu.Unlock(); return len(d.containers)+len(d.images)+len(d.apps) == 0 })
}
