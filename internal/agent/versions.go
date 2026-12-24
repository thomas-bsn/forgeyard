package agent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/thomas-bsn/forgeyard/internal/agentpb"
	"github.com/thomas-bsn/forgeyard/internal/docker"
)

// ranImage is the exact image of a container, looked up once: its digest may leave the node's list when
// its tag moves on.
type ranImage struct{ container, image string }

// onlineVersion tells which version of a standalone app its running container is, once it is as ready as
// a rollout asks; nil while the container is not the current spec's.
func (r *Reconciler) onlineVersion(ctx context.Context, app *agentpb.AppSpec, ct docker.Container, ingressMode string) *agentpb.OnlineVersion {
	if app.GetStack() != nil || !isReady(ct) || ct.Config.Labels[labelSpec] != appHash(app, ingressMode) {
		return nil
	}
	r.mu.Lock()
	ran := r.ranImage[app.GetId()]
	r.mu.Unlock()
	if ran.container != ct.ID {
		image := ct.Image
		if app.GetDockerfile() == "" && app.GetGithub() == nil {
			img, err := r.dc.InspectImage(ctx, ct.Image)
			if err != nil {
				r.logger.Warn("reading an app's image failed", "app", app.GetName(), "err", err)
				return nil
			}
			image = pulledDigest(app.GetImage(), img.RepoDigests)
		}
		ran = ranImage{ct.ID, image}
		r.mu.Lock()
		r.ranImage[app.GetId()] = ran
		r.mu.Unlock()
	}
	if ran.image == "" {
		return nil // no digest to run it again by
	}
	return &agentpb.OnlineVersion{Generation: app.GetGeneration(), Image: ran.image}
}

// isReady tells whether a container is healthy, or without a health check has run for readyAfter.
func isReady(ct docker.Container) bool {
	if !ct.State.Running {
		return false
	}
	if ct.State.Health != nil {
		return ct.State.Health.Status == "healthy"
	}
	t, err := time.Parse(time.RFC3339Nano, ct.State.StartedAt)
	return err == nil && time.Since(t) >= readyAfter
}

// pulledDigest is the repo@sha256:… an image name was pulled as, among the digests of the image, or "".
func pulledDigest(image string, digests []string) string {
	if strings.Contains(image, "@") {
		return image
	}
	// Docker Hub's images go by several names: nginx, library/nginx, docker.io/library/nginx.
	repo := func(ref string) string {
		ref, _, _ = strings.Cut(ref, "@")
		if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
			ref = ref[:i]
		}
		for _, prefix := range []string{"index.docker.io/", "docker.io/", "library/"} {
			ref = strings.TrimPrefix(ref, prefix)
		}
		return ref
	}
	for _, d := range slices.Sorted(slices.Values(digests)) {
		if repo(d) == repo(image) {
			return d
		}
	}
	return ""
}

// reuseBuiltImage names the image built earlier for a version the app goes back to, if the node still has
// it. It then runs like one just built.
func (r *Reconciler) reuseBuiltImage(ctx context.Context, app *agentpb.AppSpec) bool {
	if app.GetBuiltImage() == "" {
		return false
	}
	err := r.dc.TagImage(ctx, app.GetBuiltImage(), app.GetImage())
	if err != nil && !errors.Is(err, docker.ErrNotFound) {
		r.logger.Warn("reusing a built image failed, building it again", "app", app.GetName(), "err", err)
	}
	return err == nil
}
