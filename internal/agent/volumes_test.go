package agent

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/thomas-bsn/forgeyard/internal/agentpb"
	"github.com/thomas-bsn/forgeyard/internal/docker"
)

func TestVolumeName(t *testing.T) {
	a, b := docker.AppVolume(7, "/var/lib/postgresql/data"), docker.AppVolume(7, "/var/lib/postgresql-data")
	if !strings.HasPrefix(a, "forgeyard-app-7-var-lib-postgresql-data-") || a == b {
		t.Fatalf("names: %s %s", a, b)
	}
	if docker.AppVolume(7, "/data") != docker.AppVolume(7, "/data") {
		t.Fatal("not stable")
	}
}

// The hash decides whether a container is recreated: upgrading the agent must not restart every app, and
// putting a restored volume in place must restart its app.
func TestVolumeOverridesChangeTheContainer(t *testing.T) {
	app := &agentpb.AppSpec{Id: 7, Name: "db", Image: "nginx", Port: 80, Volumes: []string{"/data", "/other"}, MemoryBytes: 512 << 20, Generation: 1}
	const before = "dc0ddf3e3816bb44" // computed by the agent before volume_overrides existed
	if got := appHash(app, "traefik"); got != before {
		t.Fatalf("hash of an app without restored volume: %s, want %s", got, before)
	}
	own := volumeMounts(app)[1]["Source"]
	app.VolumeOverrides = map[string]string{"/data": "restored"}
	if appHash(app, "traefik") == before {
		t.Fatal("a restored volume put in place does not recreate the container")
	}
	if m := volumeMounts(app); m[0]["Source"] != "restored" || m[0]["Target"] != "/data" || m[1]["Source"] != own {
		t.Fatalf("mounts: %v", m)
	}

	box := &agentpb.AppSpec{Id: 8, Name: "box", Image: "debian", Sandbox: true}
	root := func() any {
		return appContainerConfig(box, "h", "traefik")["HostConfig"].(map[string]any)["Mounts"].([]map[string]any)[0]["Source"]
	}
	if got := root(); got != "forgeyard-sandbox-8" {
		t.Fatalf("sandbox volume: %v", got)
	}
	box.VolumeOverrides = map[string]string{"/root": "restored-root"}
	if got := root(); got != "restored-root" {
		t.Fatalf("restored sandbox volume: %v", got)
	}
}

// Needs a Docker daemon: FORGEYARD_DOCKER_TEST=1 go test ./internal/agent/
func TestVolumesAgainstDocker(t *testing.T) {
	if os.Getenv("FORGEYARD_DOCKER_TEST") == "" {
		t.Skip("set FORGEYARD_DOCKER_TEST=1 to run against a real Docker")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	dc, err := docker.New(docker.DefaultHost())
	if err != nil {
		t.Fatal(err)
	}
	const appID = 990001
	app := &agentpb.AppSpec{Id: appID, Name: "voltest", Image: "alpine:3.21", Volumes: []string{"/data"}}
	defer dropAppData(context.Background(), dc, appID)
	if err := dc.Pull(ctx, "alpine:3.21"); err != nil {
		t.Fatal(err)
	}
	run := func(cmd string) string {
		t.Helper()
		name := containerName(appID)
		dc.Remove(ctx, name)
		if err := dc.Create(ctx, name, map[string]any{
			"Image": "alpine:3.21", "Cmd": []string{"sh", "-c", cmd}, "Labels": map[string]string{labelApp: "990001"},
			"HostConfig": map[string]any{"Mounts": volumeMounts(app)},
		}); err != nil {
			t.Fatal(err)
		}
		if err := dc.Start(ctx, name); err != nil {
			t.Fatal(err)
		}
		dc.Wait(ctx, name)
		out, _ := dc.Output(ctx, name)
		return strings.TrimSpace(out)
	}
	run("echo kept > /data/file")
	if got := run("cat /data/file"); got != "kept" {
		t.Fatalf("a new container of the app sees %q", got)
	}
	vols, err := dc.ListVolumes(ctx, "label", labelApp+"=990001")
	if err != nil || len(vols) != 1 || vols[0].Labels[labelVolumePath] != "/data" {
		t.Fatalf("volumes: %+v %v", vols, err)
	}
	// Deleting the app deletes the volume in use, the one it replaced, and nothing of another app.
	const restored, other = "forgeyard-app-990001-data-restored", "forgeyard-app-990002-data-test"
	defer dc.RemoveVolume(context.Background(), other)
	for name, id := range map[string]string{restored: "990001", other: "990002"} {
		if err := dc.CreateVolume(ctx, name, map[string]string{labelApp: id, labelVolumePath: "/data"}); err != nil {
			t.Fatal(err)
		}
	}
	app.VolumeOverrides = map[string]string{"/data": restored}
	if got := run("cat /data/file || echo empty"); !strings.HasSuffix(got, "empty") {
		t.Fatalf("the restored volume is not the one mounted: %q", got)
	}
	if err := dropAppData(ctx, dc, appID); err != nil {
		t.Fatal(err)
	}
	if vols, err := dc.ListVolumes(ctx, "name", other); err != nil || len(vols) != 1 {
		t.Fatalf("another app's volume: %+v %v", vols, err)
	}
	if vols, _ := dc.ListVolumes(ctx, "label", labelApp+"=990001"); len(vols) != 0 {
		t.Fatalf("left after the app: %+v", vols)
	}
}
