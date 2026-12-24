//go:build integration

package agent

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/thomas-bsn/forgeyard/internal/agentpb"
	"github.com/thomas-bsn/forgeyard/internal/docker"
)

// TestVersionImages checks with the local Docker that a version's image is run again as it was: a built
// one by its ID, without building, and a pulled one by its digest. It needs Docker:
//
//	go test -tags integration -run TestVersionImages ./internal/agent/
func TestVersionImages(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	dc, err := docker.New(docker.DefaultHost())
	if err != nil {
		t.Fatal(err)
	}
	r := NewReconciler(dc, slog.New(slog.NewTextHandler(io.Discard, nil)))
	id := time.Now().UnixNano() // no app of a real node has it
	name := fmt.Sprintf("forgeyard-version-test-%d", id)
	run := func(app *agentpb.AppSpec) *agentpb.OnlineVersion {
		t.Helper()
		if err := r.fetchImage(ctx, app); err != nil {
			t.Fatal(err)
		}
		if err := dc.Create(ctx, name, map[string]any{"Image": app.GetImage(), "Cmd": []string{"sleep", "60"},
			"Labels": map[string]string{labelSpec: appHash(app, "proxy")}}); err != nil {
			t.Fatal(err)
		}
		defer dc.Remove(context.Background(), name)
		if err := dc.Start(ctx, name); err != nil {
			t.Fatal(err)
		}
		if err := r.waitReady(ctx, name, func() bool { return true }); err != nil {
			t.Fatal(err)
		}
		ct, err := dc.Inspect(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		stale := &agentpb.AppSpec{Id: app.GetId(), Image: app.GetImage(), Generation: app.GetGeneration() + 1}
		if v := r.onlineVersion(ctx, stale, ct, "proxy"); v != nil {
			t.Fatalf("another version reported online: %v", v)
		}
		return r.onlineVersion(ctx, app, ct, "proxy")
	}

	app := &agentpb.AppSpec{Id: id, Name: name, Image: "forgeyard/" + name + ":v", Generation: 1,
		Dockerfile: "FROM alpine:3.21\nARG AT=" + fmt.Sprint(id) + "\nRUN echo $AT > /built\n"}
	first := run(app)
	t.Cleanup(func() {
		_ = dc.RemoveImage(context.Background(), app.GetImage())
		_ = dc.RemoveImage(context.Background(), first.GetImage()) // untagged by the last build
	})
	if !strings.HasPrefix(first.GetImage(), "sha256:") || first.GetGeneration() != 1 {
		t.Fatalf("built version: %v", first)
	}
	// Redeployed since: the next build took its tag.
	app.Generation, app.Dockerfile = 2, app.Dockerfile+"RUN true > /second\n"
	second := run(app)
	t.Cleanup(func() { _ = dc.RemoveImage(context.Background(), second.GetImage()) })
	if second.GetImage() == first.GetImage() {
		t.Fatal("the two builds are the same image: the test proves nothing")
	}
	app.Generation, app.BuiltImage = 3, first.GetImage()
	if again := run(app); again.GetImage() != first.GetImage() {
		t.Fatalf("not the image built first: %v, want %v", again, first)
	}
	// Gone from the node: built again.
	app.Generation, app.BuiltImage = 4, "sha256:"+strings.Repeat("0", 64)
	if again := run(app); again.GetImage() == "" {
		t.Fatal("no version after building again")
	}

	pulled := run(&agentpb.AppSpec{Id: id + 1, Name: name, Image: "alpine:3.21", Generation: 1})
	if !strings.HasPrefix(pulled.GetImage(), "alpine@sha256:") {
		t.Fatalf("pulled version: %v", pulled)
	}
	if back := run(&agentpb.AppSpec{Id: id + 1, Name: name, Image: pulled.GetImage(), Generation: 2}); back.GetImage() != pulled.GetImage() {
		t.Fatalf("by digest: %v, want %v", back, pulled)
	}
}
