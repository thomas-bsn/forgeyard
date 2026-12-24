package agent

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/thomas-bsn/forgeyard/internal/agentpb"
	"github.com/thomas-bsn/forgeyard/internal/docker"
)

func TestParseIdentity(t *testing.T) {
	id, err := parseIdentity("Name:\tapp\nUid:\t0\t1000\t1000\t1001\nGid:\t0\t100\t100\t100\nGroups:\t100 2000 \nCapEff:\t0000000000000000\n")
	if err != nil || id.uid != 1001 || id.gid != 100 || !slices.Equal(id.groups, []int{100, 2000}) || !id.usual() {
		t.Fatalf("%+v %v", id, err)
	}
	for _, bad := range []string{"", "Uid:\t1\nGid:\t1 1 1 1\nCapEff:\t0", "Uid:\t1 1 1 1\nGid:\t1 1 1 1\n"} {
		if _, err := parseIdentity(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	// Rights that do not follow from the uid cannot be checked by taking it.
	if (identity{uid: 0}).usual() || (identity{uid: 1000, caps: 1 << 1}).usual() || !(identity{uid: 0, caps: 1 << 1}).usual() {
		t.Fatal("capabilities not taken into account")
	}
}

func TestBindAccessDue(t *testing.T) {
	start := time.Unix(1_000_000, 0)
	ok := []*agentpb.BindAccess{{Read: accessOK, Write: accessOK}}
	denied := []*agentpb.BindAccess{{Read: accessOK, Write: accessDenied}}
	for name, c := range map[string]struct {
		last  bindAccess
		after time.Duration
		want  bool
	}{
		"never checked":              {bindAccess{}, 0, true},
		"another container":          {bindAccess{container: "old", at: start, mounts: ok}, time.Second, true},
		"just checked":               {bindAccess{container: "c", at: start, mounts: ok}, 30 * time.Second, false},
		"checked while starting":     {bindAccess{container: "c", at: start, mounts: ok}, 61 * time.Second, true},
		"settled":                    {bindAccess{container: "c", at: start.Add(time.Hour), mounts: ok}, time.Hour + 5*time.Minute, false},
		"settled, a while ago":       {bindAccess{container: "c", at: start.Add(time.Hour), mounts: ok}, time.Hour + 10*time.Minute, true},
		"refused, maybe fixed since": {bindAccess{container: "c", at: start.Add(time.Hour), mounts: denied}, time.Hour + time.Minute, true},
	} {
		if got := c.last.due("c", start, start.Add(c.after)); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// An upgraded agent must not recreate the apps without a user of their own.
func TestAppUserInContainer(t *testing.T) {
	app := &agentpb.AppSpec{Id: 1, Name: "a", Image: "nginx", Port: 80}
	const before = "92c73500e5871b28" // computed before the user existed
	if got := appHash(app, "proxy"); got != before {
		t.Fatalf("the hash of an app without a user changed: %s", got)
	}
	if _, set := appContainerConfig(app, "h", "proxy")["User"]; set {
		t.Fatal("a user on an app without one")
	}
	app.User = "1000:100"
	if appHash(app, "proxy") == before || appContainerConfig(app, "h", "proxy")["User"] != "1000:100" {
		t.Fatal("the user is not applied")
	}
}

// The folders of an app being checked are not Forgeyard's: protecting them would stop the app.
func TestAccessProbeFoldersAreNotProtected(t *testing.T) {
	if holdsInternalData(map[string]string{labelInternal: accessProbeLabel}) || holdsInternalData(nil) {
		t.Fatal("an app's folders are protected")
	}
	if !holdsInternalData(map[string]string{labelInternal: "server"}) || !holdsInternalData(map[string]string{labelIngress: "x"}) {
		t.Fatal("Forgeyard's data is not protected")
	}
}

// Needs a Docker daemon: FORGEYARD_DOCKER_TEST=1 go test -run TestBindAccessAgainstDocker ./internal/agent/
// The folders are those of Docker volumes, mounted by path: on a Mac, shared folders have no real owner.
func TestBindAccessAgainstDocker(t *testing.T) {
	if os.Getenv("FORGEYARD_DOCKER_TEST") == "" {
		t.Skip("set FORGEYARD_DOCKER_TEST=1 to run against a real Docker")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	dc, err := docker.New(docker.DefaultHost())
	if err != nil {
		t.Fatal(err)
	}
	buildHelper(t, dc)
	info, err := dc.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const image, volume = "alpine:3.21", "forgeyard-access-test"
	for _, img := range []string{image, "traefik/whoami"} {
		if err := dc.Pull(ctx, img); err != nil {
			t.Fatal(err)
		}
	}
	if err := dc.CreateVolume(ctx, volume, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dc.RemoveVolume(context.Background(), volume) })
	// open: anyone; private: uid 1000 only; shared: read by all, written by the group 2000.
	if res, err := dc.Run(ctx, "forgeyard-access-test-setup", map[string]any{"Image": image, "HostConfig": map[string]any{"Mounts": []map[string]any{{"Type": "volume", "Source": volume, "Target": "/v"}}},
		"Cmd": []string{"sh", "-c", "cd /v && mkdir open private shared && chmod 777 open && chown 1000 private && chmod 700 private && chgrp 2000 shared && chmod 775 shared"}}, nil); err != nil || res.ExitCode != 0 {
		t.Fatalf("setup: %+v %v", res, err)
	}
	root := info.DockerRootDir + "/volumes/" + volume + "/_data/"
	mounts := []*agentpb.BindMount{{Source: root + "open", Target: "/open"}, {Source: root + "private", Target: "/private"},
		{Source: root + "shared", Target: "/shared"}, {Source: root + "shared", Target: "/shared-ro", ReadOnly: true}}

	for name, c := range map[string]struct {
		image, user string
		groups      []string
		cmd         []string
		runAs       string
		want        []string // read and write of each mount
	}{
		"root":              {image: image, cmd: []string{"sleep", "60"}, runAs: "0:0", want: []string{"ok ok", "ok ok", "ok ok", "ok "}},
		"uid":               {image: image, user: "1000", cmd: []string{"sleep", "60"}, runAs: "1000:0", want: []string{"ok ok", "ok ok", "ok denied", "ok "}},
		"group, no shell":   {image: "traefik/whoami", user: "10001:10001", groups: []string{"2000"}, runAs: "10001:10001", want: []string{"ok ok", "denied denied", "ok ok", "ok "}},
		"root dropped late": {image: image, cmd: []string{"su", "nobody", "-s", "/bin/sh", "-c", "exec sleep 60"}, runAs: "65534:65534", want: []string{"ok ok", "denied denied", "ok denied", "ok "}},
	} {
		t.Run(name, func(t *testing.T) {
			app := &agentpb.AppSpec{Id: 990002, BindMounts: mounts}
			container := containerName(app.GetId())
			dc.Remove(ctx, container)
			config := map[string]any{"Image": c.image, "User": c.user, "HostConfig": map[string]any{"GroupAdd": c.groups, "Mounts": bindDockerMounts(app)}}
			if c.cmd != nil {
				config["Cmd"] = c.cmd
			}
			if err := dc.Create(ctx, container, config); err != nil {
				t.Fatal(err)
			}
			defer dc.Remove(context.Background(), container)
			if err := dc.Start(ctx, container); err != nil {
				t.Fatal(err)
			}
			time.Sleep(500 * time.Millisecond)
			ct, err := dc.Inspect(ctx, container)
			if err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			runAs, got, err := probeBindAccess(ctx, dc, app, ct)
			t.Logf("checked in %v", time.Since(start))
			if err != nil || runAs != c.runAs {
				t.Fatalf("run as %q, want %q (%v)", runAs, c.runAs, err)
			}
			for i, m := range got {
				if m.GetTarget() != mounts[i].GetTarget() || m.GetRead()+" "+m.GetWrite() != c.want[i] {
					t.Errorf("%s: %s %s, want %s", m.GetTarget(), m.GetRead(), m.GetWrite(), c.want[i])
				}
			}
			if _, err := dc.Inspect(ctx, "forgeyard-access-990002"); err == nil {
				t.Error("the probe's container is still there")
			}
		})
	}
}
