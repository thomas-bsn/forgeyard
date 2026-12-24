package agent

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/thomas-bsn/forgeyard/internal/agentpb"
)

// Pulling and building take minutes: they are done aside, so that the reconciliation goes on and stops,
// removals and the other apps do not wait for them. Containers are only touched by the reconciliation, which
// looks again once the image is there.

// buildTimeout is the longest a build may take: only one runs at a time, and one that hangs holds the others.
const (
	buildTimeout = 30 * time.Minute
	pullTimeout  = 30 * time.Minute
)

// errLater is returned for an app whose deployment goes on in a later pass: its image is being fetched, or it
// is no longer wanted.
var errLater = errors.New("later")

// imageFetch is an app's image being fetched, or fetched a moment ago.
type imageFetch struct {
	hash   string // the spec it is for
	cancel context.CancelFunc
	done   bool
	used   bool // the reconciliation has seen how it ended
	err    error
	at     time.Time // when it ended
}

// imageReady returns nil once the image of an app's version is on the node, errLater while it is being
// fetched, or why it could not be. An outcome holds until the next resync, however often the apps are looked
// at in between: a failing pull is not repeated in a loop.
func (r *Reconciler) imageReady(ctx context.Context, app *agentpb.AppSpec, hash string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := app.GetId()
	if f := r.fetches[id]; f != nil && f.hash == hash {
		if !f.done {
			return errLater
		}
		if !f.used || time.Since(f.at) < resyncEvery {
			f.used = true
			delete(r.progress, id)
			return f.err
		}
	}
	r.dropFetch(id)
	ctx, cancel := context.WithCancel(ctx)
	f := &imageFetch{hash: hash, cancel: cancel}
	r.fetches[id] = f
	go func() {
		err := r.fetchImage(ctx, app)
		r.mu.Lock()
		f.done, f.err, f.at = true, err, time.Now()
		r.mu.Unlock()
		cancel()
		r.wake()
	}()
	return errLater
}

// dropFetch forgets an app's fetch, stopping it if it still runs: Docker gives up a build or a pull nobody
// waits for. r.mu is held.
func (r *Reconciler) dropFetch(appID int64) {
	if f := r.fetches[appID]; f != nil {
		f.cancel()
		if !f.used {
			delete(r.progress, appID)
		}
		delete(r.fetches, appID)
	}
}

// dropStaleFetches stops the fetches whose app was stopped, revoked, deleted or given another version.
func (r *Reconciler) dropStaleFetches(d *agentpb.DesiredState) {
	wanted := map[int64]string{}
	for _, app := range d.GetApps() {
		if app.GetRunning() {
			wanted[app.GetId()] = appHash(app, d.GetIngress().GetMode())
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, f := range r.fetches {
		if wanted[id] != f.hash {
			r.dropFetch(id)
		}
	}
}

// fetching shows what a fetch does, unless it was given up.
func (r *Reconciler) fetching(ctx context.Context, appID int64, step string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ctx.Err() == nil {
		r.progress[appID] = step
	}
}

// oneBuild runs a build once the previous one is over: several at once would starve the apps of a small node.
func (r *Reconciler) oneBuild(ctx context.Context, build func(ctx context.Context) error) error {
	select {
	case r.building <- struct{}{}:
		defer func() { <-r.building }()
	case <-ctx.Done():
		return ctx.Err()
	}
	bctx, cancel := context.WithTimeout(ctx, buildTimeout)
	defer cancel()
	err := build(bctx)
	if err != nil && ctx.Err() == nil && bctx.Err() != nil {
		return fmt.Errorf("arrêtée après %d minutes", int(buildTimeout.Minutes()))
	}
	return err
}
