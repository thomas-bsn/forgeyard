//go:build integration

package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/thomas-bsn/forgeyard/internal/agentpb"
	"github.com/thomas-bsn/forgeyard/internal/docker"
)

// TestBuiltImagesAgainstDocker checks with the local Docker that a node keeps the images of the last two
// versions replaced, that a build given up really stops, and that nothing is left of a deleted app:
//
//	go test -tags integration -run TestBuiltImagesAgainstDocker ./internal/agent/
func TestBuiltImagesAgainstDocker(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	dc, err := docker.New(docker.DefaultHost())
	if err != nil {
		t.Fatal(err)
	}
	if err := dc.EnsureNetwork(ctx, networkName); err != nil {
		t.Fatal(err)
	}
	r := NewReconciler(dc, slog.New(slog.NewTextHandler(io.Discard, nil)))
	id := time.Now().UnixNano() // no app of a real node has it
	repo := fmt.Sprintf("forgeyard/images-test-%d", id)
	t.Cleanup(func() {
		if err := dropAppData(context.Background(), dc, id); err != nil {
			t.Error(err)
		}
		if left, err := dc.ListImages(context.Background(), "label", labelImageApp+"="+fmt.Sprint(id)); err != nil || len(left) != 0 {
			t.Errorf("images of a deleted app: %v %v", left, err)
		}
	})
	version := func(n int) *agentpb.AppSpec {
		return &agentpb.AppSpec{Id: id, Name: "images-test", Image: fmt.Sprintf("%s:v%d", repo, n), Generation: int64(n), Sandbox: true, Running: true,
			Dockerfile: fmt.Sprintf("FROM alpine:3.21\nRUN echo %d-%d > /version\n", id, n)}
	}
	ids := map[int]string{}
	for n := 1; n <= 4; n++ {
		if err := ensureNow(ctx, r, version(n)); err != nil {
			t.Fatal(err)
		}
		img, err := dc.InspectImage(ctx, version(n).GetImage())
		if err != nil {
			t.Fatal(err)
		}
		ids[n] = img.ID
	}
	for ref, want := range map[string]string{repo + ":v4": ids[4], repo + ":previous-1": ids[3], repo + ":previous-2": ids[2]} {
		if img, err := dc.InspectImage(ctx, ref); err != nil || img.ID != want {
			t.Errorf("%s: %s %v, want %s", ref, img.ID, err, want)
		}
	}
	for _, gone := range []string{ids[1], repo + ":v2", repo + ":v3"} {
		if _, err := dc.InspectImage(ctx, gone); !errors.Is(err, docker.ErrNotFound) {
			t.Errorf("%s is still there: %v", gone, err)
		}
	}

	slow := version(5)
	slow.Dockerfile = version(4).GetDockerfile() + fmt.Sprintf("RUN sleep 100 && echo %d\n", id)
	if err := r.ensureApp(ctx, slow, "proxy"); !errors.Is(err, errLater) {
		t.Fatalf("slow build: %v", err)
	}
	building := func() bool {
		list, err := dc.ListAll(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, ct := range list {
			if ct.State != "running" {
				continue
			}
			raw, _ := dc.InspectRaw(ctx, ct.ID)
			if strings.Contains(fmt.Sprint(raw["Args"]), fmt.Sprintf("sleep 100 && echo %d", id)) {
				return true
			}
		}
		return false
	}
	within := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(30 * time.Second); !ok(); time.Sleep(200 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal(what)
			}
		}
	}
	within("the build did not start", building)
	r.mu.Lock()
	r.dropFetch(id)
	r.mu.Unlock()
	within("the build given up still runs", func() bool { return !building() })
	if ct, err := dc.Inspect(ctx, containerName(id)); err != nil || !ct.State.Running || ct.Config.Image != version(4).GetImage() {
		t.Errorf("the running version was touched: %+v %v", ct.State, err)
	}
}
