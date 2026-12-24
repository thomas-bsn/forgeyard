package agent

import (
	"testing"
	"time"

	"github.com/thomas-bsn/forgeyard/internal/docker"
)

func TestPulledDigest(t *testing.T) {
	digests := []string{"ghcr.io/me/app@sha256:2", "nginx@sha256:1", "reg.lan:5000/nginx@sha256:3"}
	for image, want := range map[string]string{
		"nginx":                          "nginx@sha256:1",
		"nginx:1.27":                     "nginx@sha256:1",
		"docker.io/library/nginx:latest": "nginx@sha256:1",
		"ghcr.io/me/app:main":            "ghcr.io/me/app@sha256:2",
		"reg.lan:5000/nginx":             "reg.lan:5000/nginx@sha256:3",
		"nginx@sha256:9":                 "nginx@sha256:9",
		"redis:7":                        "",
	} {
		if got := pulledDigest(image, digests); got != want {
			t.Errorf("%s: %q, want %q", image, got, want)
		}
	}
}

func TestIsReady(t *testing.T) {
	ct := func(running bool, ago time.Duration, health string) docker.Container {
		var c docker.Container
		c.State.Running = running
		c.State.StartedAt = time.Now().Add(-ago).Format(time.RFC3339Nano)
		if health != "" {
			c.State.Health = &struct {
				Status string `json:"Status"`
			}{health}
		}
		return c
	}
	for name, c := range map[string]struct {
		ct   docker.Container
		want bool
	}{
		"just started": {ct(true, time.Second, ""), false},
		"holding":      {ct(true, time.Minute, ""), true},
		"stopped":      {ct(false, time.Minute, ""), false},
		"starting":     {ct(true, time.Minute, "starting"), false},
		"healthy":      {ct(true, time.Second, "healthy"), true},
	} {
		if got := isReady(c.ct); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
