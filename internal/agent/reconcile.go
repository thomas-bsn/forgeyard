package agent

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/thomas-bsn/forgeyard/internal/agentpb"
	"github.com/thomas-bsn/forgeyard/internal/docker"
)

const (
	networkName   = "forgeyard"
	traefikName   = "forgeyard-traefik"
	traefikImage  = "traefik:v3.6"
	labelApp      = "forgeyard.app"
	labelSpec     = "forgeyard.spec"
	labelIngress  = "forgeyard.ingress"
	labelSandbox  = "forgeyard.sandbox"
	resyncEvery   = 30 * time.Second
	certResolver  = "letsencrypt"
	dockerSocket  = "/var/run/docker.sock"
	defaultMemory = 512 << 20
)

func containerName(appID int64) string {
	return "forgeyard-app-" + strconv.FormatInt(appID, 10)
}

// sandboxIdle keeps a sandbox's container running, and stops at once on docker stop.
var sandboxIdle = []string{"sh", "-c", "trap 'exit 0' TERM INT; while :; do sleep 3600 & wait $!; done"}

// Reconciler makes the node's Docker match the desired state sent by the control plane.
type Reconciler struct {
	dc             *docker.Client
	logger         *slog.Logger
	protectedPaths []string

	mu          sync.Mutex
	desired     *agentpb.DesiredState  // nil until the control plane sent one: nothing is removed before
	progress    map[int64]string       // app → "pulling" or "creating" while it happens
	lastError   map[int64]string       // app → why its last deployment failed
	errorGen    map[int64]int64        // app → the generation lastError is about
	cpuSeen     map[int64]cpuSample    // app → previous CPU counters, to compute use between two reports
	failedOut   map[int64]string       // app → spec hash of a new version that did not start, not retried
	failedBuild map[int64]buildFailure // app → its last build from GitHub, when it failed
	waiting     map[int64]waitState    // service of a stack → why it has not started yet
	ranImage    map[int64]ranImage     // app → the exact image of its container
	bindAccess  map[int64]bindAccess   // app → what it can do in its host folders
	relaysHash  string                 // the relays last written into Traefik's container
	fetches     map[int64]*imageFetch  // app → its image being pulled or built
	trigger     chan struct{}
	building    chan struct{} // held by the build that runs

	// Only used by the reconciliation itself.
	settled *agentpb.DesiredState // the state whose stops and removals are applied
	rolling string                // the container of a new version not in place yet
	pending map[int64]bool        // apps this pass left for later: what depends on them waits
}

// NewReconciler returns a Reconciler; call Run to start it.
func NewReconciler(dc *docker.Client, logger *slog.Logger) *Reconciler {
	return &Reconciler{
		dc: dc, logger: logger, trigger: make(chan struct{}, 1), building: make(chan struct{}, 1), fetches: map[int64]*imageFetch{}, pending: map[int64]bool{},
		progress: map[int64]string{}, lastError: map[int64]string{}, cpuSeen: map[int64]cpuSample{},
		failedOut: map[int64]string{}, errorGen: map[int64]int64{}, failedBuild: map[int64]buildFailure{}, waiting: map[int64]waitState{}, ranImage: map[int64]ranImage{}, bindAccess: map[int64]bindAccess{},
	}
}

// SetDesired replaces the desired state and reconciles soon.
func (r *Reconciler) SetDesired(d *agentpb.DesiredState) {
	r.mu.Lock()
	r.desired = d
	r.mu.Unlock()
	r.wake()
}

// wake makes the reconciliation look at the apps again soon.
func (r *Reconciler) wake() {
	select {
	case r.trigger <- struct{}{}:
	default:
	}
}

// changed tells whether a newer desired state has come since one was settled.
func (r *Reconciler) changed(since *agentpb.DesiredState) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.desired != since
}

// Run reconciles on every change and every 30 seconds, until ctx ends.
func (r *Reconciler) Run(ctx context.Context) {
	ticker := time.NewTicker(resyncEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.trigger:
		case <-ticker.C:
		}
		r.reconcile(ctx)
	}
}

// wantsGpu tells whether a running app of the node uses GPUs.
func (r *Reconciler) wantsGpu() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, a := range r.desired.GetApps() {
		if a.GetGpu() != nil && a.GetRunning() && !a.GetLeaving() {
			return true
		}
	}
	return false
}

func (r *Reconciler) snapshot() *agentpb.DesiredState {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.desired == nil {
		return nil
	}
	return proto.Clone(r.desired).(*agentpb.DesiredState)
}

// settle applies what must not wait: it gives up the fetches nobody wants any more, stops the apps to stop
// and removes the containers of those that are gone.
func (r *Reconciler) settle(ctx context.Context) *agentpb.DesiredState {
	r.mu.Lock()
	r.settled = r.desired
	r.mu.Unlock()
	if r.settled == nil {
		return nil
	}
	d := proto.Clone(r.settled).(*agentpb.DesiredState)
	r.dropStaleFetches(d)
	wanted := map[string]bool{r.rolling: true}
	for _, app := range orderApps(d.GetApps()) {
		wanted[containerName(app.GetId())] = true
		if !app.GetRunning() {
			r.deploy(ctx, app, d.GetIngress().GetMode())
		}
	}
	existing, err := r.dc.ListByLabel(ctx, labelApp)
	if err != nil {
		r.logger.Error("listing app containers failed", "err", err)
		return d
	}
	for _, name := range existing {
		if !wanted[name] {
			r.logger.Info("removing app container", "container", name)
			ct, inspectErr := r.dc.Inspect(ctx, name)
			if err := r.dc.Remove(ctx, name); err != nil {
				r.logger.Error("removing app container failed", "container", name, "err", err)
			} else if inspectErr == nil {
				r.dropBuiltImage(ctx, ct.Config.Image) // its volumes stay: see DropAppData
			}
		}
	}
	return d
}

// deploy brings one app in line with its spec and records how it went.
func (r *Reconciler) deploy(ctx context.Context, app *agentpb.AppSpec, ingressMode string) {
	err := r.ensureApp(ctx, app, ingressMode)
	r.pending[app.GetId()] = errors.Is(err, errLater)
	if errors.Is(err, errLater) {
		return
	}
	r.setError(app, err)
	if err != nil {
		r.logger.Error("deploying app failed", "app", app.GetName(), "err", err)
	}
}

func (r *Reconciler) setProgress(appID int64, step string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if step == "" {
		delete(r.progress, appID)
	} else {
		r.progress[appID] = step
	}
}

func (r *Reconciler) setError(app *agentpb.AppSpec, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err == nil {
		delete(r.lastError, app.GetId())
		delete(r.errorGen, app.GetId())
	} else {
		r.lastError[app.GetId()], r.errorGen[app.GetId()] = err.Error(), app.GetGeneration()
	}
}

func (r *Reconciler) reconcile(ctx context.Context) {
	d := r.settle(ctx)
	if d == nil {
		return
	}
	state := r.settled // a rollout may settle a newer one
	if err := r.dc.EnsureNetwork(ctx, networkName); err != nil {
		r.logger.Error("creating the forgeyard network failed", "err", err)
		return
	}
	// Traefik runs as soon as the node is set up, apps or not: adding a node checks that visits reach it.
	needed := d.GetIngress() != nil
	if err := r.ensureTraefik(ctx, d.GetIngress(), d.GetRelays(), needed); err != nil {
		r.logger.Error("starting Traefik failed", "err", err)
	} else if needed {
		if err := r.syncRelays(ctx, d.GetRelays(), d.GetIngress().GetMode()); err != nil {
			r.logger.Error("updating the relays failed", "err", err)
		}
	}

	r.ensureStackNetworks(ctx, d.GetApps())
	waiting := false
	for _, app := range orderApps(d.GetApps()) {
		if r.changed(state) {
			r.wake() // start again from the new state, its stops first
			return
		}
		if !app.GetRunning() {
			continue // settled
		}
		r.deploy(ctx, app, d.GetIngress().GetMode())
		r.mu.Lock()
		w, ok := r.waiting[app.GetId()]
		r.mu.Unlock()
		if ok && !w.blocked {
			waiting, r.pending[app.GetId()] = true, true
		}
	}
	if waiting {
		// A service waits for another one: look again soon rather than at the next resync.
		time.AfterFunc(waitRetry, r.wake)
	}
}

// specHash identifies what a container was created from: a different hash means it must be recreated.
func specHash(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:8])
}

func appHash(app *agentpb.AppSpec, ingressMode string) string {
	env := make([]string, 0, len(app.GetEnv()))
	for k, v := range app.GetEnv() {
		env = append(env, k+"="+v)
	}
	slices.Sort(env)
	parts := []string{app.GetImage(), strconv.Itoa(int(app.GetPort())), strings.Join(env, "\n"), app.GetHostname(),
		strconv.FormatInt(app.GetMemoryBytes(), 10), strconv.FormatInt(app.GetGeneration(), 10), ingressMode,
		strconv.FormatBool(app.GetSandbox()), strings.Join(app.GetVolumes(), "\n"), stackHash(app.GetStack())}
	// Only a GPU request adds a part: the containers of apps without one keep their hash, and are not
	// recreated when the agent is updated.
	if g := gpuHash(app.GetGpu()); g != "" {
		parts = append(parts, g)
	}
	if c := app.GetCpuMillis(); c > 0 {
		parts = append(parts, "cpu:"+strconv.FormatInt(c, 10))
	}
	if len(app.GetBindMounts()) > 0 {
		raw, _ := proto.MarshalOptions{Deterministic: true}.Marshal(&agentpb.ValidateBindMounts{Mounts: app.GetBindMounts()})
		parts = append(parts, string(raw), strconv.FormatBool(app.GetBindAuthorized()))
	}
	if o := app.GetVolumeOverrides(); len(o) > 0 {
		raw, _ := json.Marshal(o) // sorted by key
		parts = append(parts, "volumes:"+string(raw))
	}
	if app.GetUser() != "" {
		parts = append(parts, "user:"+app.GetUser())
	}
	return specHash(parts...)
}

// gpuHash covers an app's GPU request: changing it makes a new container. None adds nothing, so the
// containers of apps without GPUs keep their hash.
func gpuHash(g *agentpb.GpuRequest) string {
	if g == nil {
		return ""
	}
	return "gpu:" + g.GetVendor() + ":" + strconv.FormatBool(g.GetAll()) + ":" + strings.Join(g.GetDeviceIds(), ",")
}

// stackHash covers how a service of a stack runs; its dependencies only order its start.
func stackHash(st *agentpb.StackService) string {
	if st == nil {
		return ""
	}
	st = proto.Clone(st).(*agentpb.StackService)
	st.DependsOn = nil
	// The registry login pulls the image; it is not what the container is made of, and the hash is kept in
	// a label of the container, where the password must not go.
	st.RegistryServer, st.RegistryUsername, st.RegistryPassword = "", "", ""
	raw, _ := proto.MarshalOptions{Deterministic: true}.Marshal(st)
	return string(raw)
}

func (r *Reconciler) ensureApp(ctx context.Context, app *agentpb.AppSpec, ingressMode string) error {
	name := containerName(app.GetId())
	hash := appHash(app, ingressMode)
	if app.GetRunning() && len(app.GetBindMounts()) > 0 {
		if err := r.checkAppBinds(ctx, app); err != nil {
			r.mu.Lock()
			r.dropFetch(app.GetId())
			r.mu.Unlock()
			_ = r.dc.Stop(ctx, name)
			return fmt.Errorf("bind mounts : %w", err)
		}
	}

	ct, err := r.dc.Inspect(ctx, name)
	exists := err == nil
	if err != nil && !errors.Is(err, docker.ErrNotFound) {
		return err
	}
	// A service of a stack starts once the services it depends on are ready; until then, its previous
	// version, if any, keeps running.
	if app.GetRunning() && (!exists || ct.Config.Labels[labelSpec] != hash) && len(app.GetStack().GetDependsOn()) > 0 {
		w, err := r.waitFor(ctx, app)
		if err != nil {
			return err
		}
		r.setWaiting(app.GetId(), w)
		if w.reason != "" {
			return nil
		}
	} else {
		r.setWaiting(app.GetId(), waitState{})
	}
	if exists && ct.Config.Labels[labelSpec] != hash {
		// Without data of its own, the next version starts next to the running one. With volumes, two
		// versions must not write the same files: the running one stops first. A job runs anew.
		if app.GetRunning() && ct.State.Running && len(app.GetVolumes()) == 0 && len(app.GetBindMounts()) == 0 && len(app.GetStack().GetVolumes()) == 0 &&
			!app.GetSandbox() && !app.GetStack().GetJob() {
			return r.rollOut(ctx, app, hash, ingressMode)
		}
		// Fetching the image takes long and may fail: the running version goes once it is there. Not a job:
		// what waits for the new one must not see the previous one completed.
		if app.GetRunning() && !app.GetStack().GetJob() {
			if err := r.imageReady(ctx, app, hash); err != nil {
				return err
			}
		}
		r.logger.Info("app changed, recreating its container", "app", app.GetName())
		if err := r.dc.Remove(ctx, name); err != nil {
			return err
		}
		if ct.Config.Image != app.GetImage() {
			r.dropBuiltImage(ctx, ct.Config.Image)
		}
		exists = false
	}

	if !exists {
		if !app.GetRunning() {
			return nil // a stopped app needs no container
		}
		if err := r.imageReady(ctx, app, hash); err != nil {
			return err
		}
		defer r.setProgress(app.GetId(), "")
		r.setProgress(app.GetId(), "creating")
		if err := r.createContainer(ctx, name, app, hash, ingressMode); err != nil {
			return err
		}
		if ct, err = r.dc.Inspect(ctx, name); err != nil {
			return err
		}
		r.logger.Info("app container created", "app", app.GetName(), "image", app.GetImage())
	}

	switch {
	// Only a fresh container is started here: one that exited is a crash (Docker restarts it itself under
	// the unless-stopped policy) or was stopped on purpose; starting again goes through a new generation.
	case app.GetRunning() && ct.State.Status == "created":
		if err := r.dc.Start(ctx, name); err != nil {
			if app.GetGpu() != nil {
				err = gpuStartError(err)
			}
			return err
		}
	case !app.GetRunning() && (ct.State.Running || ct.State.Status == "restarting"):
		return r.dc.Stop(ctx, name)
	}
	return nil
}

// dropBuiltImage deletes an image the node built from an app's Dockerfile once no container uses it:
// each Dockerfile gets its own tag, which would otherwise pile up. Pulled images are left alone.
func (r *Reconciler) dropBuiltImage(ctx context.Context, image string) {
	if !strings.HasPrefix(image, "forgeyard/") {
		return
	}
	if err := r.dc.RemoveImage(ctx, image); err != nil {
		r.logger.Warn("removing a built image failed", "image", image, "err", err)
	}
}

// fetchImage gets an app's image on the node: built from its Dockerfile or its GitHub repository, or pulled.
func (r *Reconciler) fetchImage(ctx context.Context, app *agentpb.AppSpec) error {
	if app.GetGithub() != nil {
		if r.reuseBuiltImage(ctx, app) {
			return nil
		}
		return r.buildGithub(ctx, app)
	}
	if app.GetDockerfile() != "" {
		if r.reuseBuiltImage(ctx, app) {
			return nil
		}
		r.fetching(ctx, app.GetId(), "building")
		if err := r.oneBuild(ctx, func(ctx context.Context) error { return r.dc.Build(ctx, app.GetImage(), app.GetDockerfile()) }); err != nil {
			return fmt.Errorf("construction de l'image : %w", err)
		}
		return nil
	}
	// A digest always names the same image: no need for its registry, which may have dropped it.
	if strings.Contains(app.GetImage(), "@sha256:") {
		if _, err := r.dc.InspectImage(ctx, app.GetImage()); err == nil {
			return nil
		}
	}
	r.fetching(ctx, app.GetId(), "pulling")
	ctx, cancel := context.WithTimeout(ctx, pullTimeout)
	defer cancel()
	var auth *docker.RegistryAuth
	if st := app.GetStack(); st != nil && st.GetRegistryServer() != "" {
		auth = &docker.RegistryAuth{Server: st.GetRegistryServer(), Username: st.GetRegistryUsername(), Password: st.GetRegistryPassword()}
	}
	if err := r.dc.PullAs(ctx, app.GetImage(), auth); err != nil {
		return fmt.Errorf("téléchargement de l'image %s : %w", app.GetImage(), err)
	}
	return nil
}

func appContainerConfig(app *agentpb.AppSpec, hash, ingressMode string) map[string]any {
	config := appContainer(app, hash, ingressMode)
	if app.GetStack() != nil {
		stackConfig(app, config, config["HostConfig"].(map[string]any), config["Labels"].(map[string]string))
	}
	if app.GetUser() != "" {
		config["User"] = app.GetUser()
	}
	if binds := bindDockerMounts(app); len(binds) > 0 {
		host := config["HostConfig"].(map[string]any)
		existing, _ := host["Mounts"].([]map[string]any)
		host["Mounts"] = append(existing, binds...)
	}
	// Without a GPU request, the container is created exactly as before: no DeviceRequests.
	if g := app.GetGpu(); g != nil {
		config["HostConfig"].(map[string]any)["DeviceRequests"] = gpuDeviceRequests(g)
	}
	// On top of Docker's default weight (1024), which the apps without a reservation have: reserving half a
	// core must not give an app less than reserving nothing. 262144 is the most the kernel takes.
	if c := app.GetCpuMillis(); c > 0 {
		config["HostConfig"].(map[string]any)["CpuShares"] = min(1024+c*1024/1000, 262144)
	}
	return config
}

func appContainer(app *agentpb.AppSpec, hash, ingressMode string) map[string]any {
	port := strconv.Itoa(int(app.GetPort())) + "/tcp"
	env := make([]string, 0, len(app.GetEnv()))
	for k, v := range app.GetEnv() {
		env = append(env, k+"="+v)
	}
	memory := app.GetMemoryBytes()
	if memory <= 0 {
		memory = defaultMemory
	}
	labels := map[string]string{
		labelApp:  strconv.FormatInt(app.GetId(), 10),
		labelSpec: hash,
	}
	hostConfig := map[string]any{
		"NetworkMode":   networkName,
		"RestartPolicy": map[string]any{"Name": "unless-stopped"},
		"Memory":        memory,
		"MemorySwap":    memory, // no swap beyond the limit
		// No privileges or host network. Host mounts are explicitly approved and revalidated.
		"Privileged":  false,
		"SecurityOpt": []string{"no-new-privileges:true"},
		"LogConfig":   map[string]any{"Type": "json-file", "Config": map[string]string{"max-size": "10m", "max-file": "3"}},
	}
	if app.GetSandbox() {
		id := strconv.FormatInt(app.GetId(), 10)
		labels[labelSandbox] = "true"
		hostConfig["Mounts"] = append([]map[string]any{{"Type": "volume", "Source": mountedVolume(app, "/root", docker.SandboxVolume(app.GetId())), "Target": "/root",
			"VolumeOptions": map[string]any{"Labels": map[string]string{labelApp: id, labelVolumePath: "/root"}}}}, volumeMounts(app)...)
		return map[string]any{
			"Image":            app.GetImage(),
			"Hostname":         app.GetName(),
			"Entrypoint":       []string{""}, // resets the image's own: the idle command runs instead
			"Cmd":              sandboxIdle,
			"WorkingDir":       "/root",
			"Env":              env,
			"Labels":           labels,
			"HostConfig":       hostConfig,
			"NetworkingConfig": map[string]any{"EndpointsConfig": map[string]any{networkName: map[string]any{"Aliases": []string{app.GetName()}}}},
		}
	}
	if mounts := volumeMounts(app); len(mounts) > 0 {
		hostConfig["Mounts"] = mounts
	}
	if host := app.GetHostname(); host != "" {
		// Each version gets its own router, of a higher priority than the one before: Traefik sends every
		// request to the newest version as soon as it sees it, so the old one can stop without losing any.
		router := "forgeyard-app-" + strconv.FormatInt(app.GetId(), 10) + "-" + hash
		labels["traefik.enable"] = "true"
		labels["traefik.docker.network"] = networkName
		labels["traefik.http.routers."+router+".rule"] = "Host(`" + host + "`)"
		labels["traefik.http.routers."+router+".priority"] = strconv.FormatInt(time.Now().Unix(), 10)
		labels["traefik.http.routers."+router+".service"] = router
		labels["traefik.http.services."+router+".loadbalancer.server.port"] = strconv.Itoa(int(app.GetPort()))
		if ingressMode == "traefik" {
			labels["traefik.http.routers."+router+".entrypoints"] = "websecure"
			labels["traefik.http.routers."+router+".tls.certresolver"] = certResolver
		} else {
			labels["traefik.http.routers."+router+".entrypoints"] = "web"
		}
	} else if app.GetPort() > 0 {
		// No domain: publish the port on a free port of the node. A service of a stack without a port is
		// only reached by the stack.
		hostConfig["PortBindings"] = map[string]any{port: []map[string]string{{"HostPort": ""}}}
	}
	config := map[string]any{
		"Image":      app.GetImage(),
		"Env":        env,
		"Labels":     labels,
		"HostConfig": hostConfig,
		// The other containers of the node reach it by its app name, e.g. http://grafana:3000.
		"NetworkingConfig": map[string]any{"EndpointsConfig": map[string]any{networkName: map[string]any{"Aliases": []string{app.GetName()}}}},
	}
	if app.GetPort() > 0 {
		config["ExposedPorts"] = map[string]any{port: map[string]any{}}
	}
	return config
}

// ensureTraefik runs the ingress proxy that routes app domains to containers, and removes it when it is not
// needed.
func (r *Reconciler) ensureTraefik(ctx context.Context, ingress *agentpb.Ingress, relays []*agentpb.Relay, needed bool) error {
	if ingress == nil || !needed {
		return r.dc.Remove(ctx, traefikName)
	}
	// "relays" marks the Traefik that reads its relays from a file, so older ones are replaced.
	hash := specHash(ingress.GetMode(), strconv.Itoa(int(ingress.GetHttpPort())), traefikImage, "relays")
	ct, err := r.dc.Inspect(ctx, traefikName)
	if err == nil && ct.Config.Labels[labelIngress] == hash {
		if !ct.State.Running && ct.State.Status != "restarting" {
			return r.dc.Start(ctx, traefikName)
		}
		return nil
	}
	if err != nil && !errors.Is(err, docker.ErrNotFound) {
		return err
	}
	if err == nil {
		if err := r.dc.Remove(ctx, traefikName); err != nil {
			return err
		}
	}

	args := []string{
		"--providers.docker=true",
		"--providers.docker.exposedByDefault=false",
		"--providers.docker.network=" + networkName,
		// Relays to other nodes come from a file the agent writes into the container.
		"--providers.file.directory=" + relaysDir,
		"--providers.file.watch=true",
		"--entryPoints.web.address=:80",
		"--log.level=WARN",
	}
	ports := map[string]any{}
	exposed := map[string]any{"80/tcp": map[string]any{}}
	binds := []string{dockerSocket + ":" + dockerSocket + ":ro"}
	if ingress.GetMode() == "traefik" {
		args = append(args,
			"--entryPoints.websecure.address=:443",
			"--entryPoints.web.http.redirections.entryPoint.to=websecure",
			"--entryPoints.web.http.redirections.entryPoint.scheme=https",
			"--certificatesResolvers."+certResolver+".acme.tlsChallenge=true",
			"--certificatesResolvers."+certResolver+".acme.storage=/acme/acme.json",
		)
		ports["80/tcp"] = []map[string]string{{"HostPort": "80"}}
		ports["443/tcp"] = []map[string]string{{"HostPort": "443"}}
		exposed["443/tcp"] = map[string]any{}
		binds = append(binds, "forgeyard-traefik-acme:/acme")
	} else if ingress.GetMode() != "tunnel" { // a tunneled node's Traefik is reached through its agent only
		port := ingress.GetHttpPort()
		if port == 0 {
			port = 8090
		}
		ports["80/tcp"] = []map[string]string{{"HostPort": strconv.Itoa(int(port))}}
	}

	if err := r.dc.Pull(ctx, traefikImage); err != nil {
		return err
	}
	if err := r.dc.Create(ctx, traefikName, map[string]any{
		"Image":        traefikImage,
		"Cmd":          args,
		"Labels":       map[string]string{labelIngress: hash},
		"ExposedPorts": exposed,
		"HostConfig": map[string]any{
			"NetworkMode":   networkName,
			"RestartPolicy": map[string]any{"Name": "unless-stopped"},
			"PortBindings":  ports,
			"Binds":         binds,
		},
	}); err != nil {
		return err
	}
	// The relays file is there before Traefik starts, so its file provider finds its directory.
	r.mu.Lock()
	r.relaysHash = ""
	r.mu.Unlock()
	if err := r.syncRelays(ctx, relays, ingress.GetMode()); err != nil {
		return err
	}
	r.logger.Info("Traefik started", "mode", ingress.GetMode())
	return r.dc.Start(ctx, traefikName)
}

const (
	relaysDir  = "/forgeyard"
	relaysFile = "relays.yml"
)

// syncRelays writes the relays into Traefik's container when they changed; Traefik reloads the file.
func (r *Reconciler) syncRelays(ctx context.Context, relays []*agentpb.Relay, mode string) error {
	content := relaysConfig(relays, mode)
	hash := specHash(string(content))
	r.mu.Lock()
	same := r.relaysHash == hash
	r.mu.Unlock()
	if same {
		return nil
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	dir := strings.TrimPrefix(relaysDir, "/")
	tw.WriteHeader(&tar.Header{Name: dir + "/", Typeflag: tar.TypeDir, Mode: 0o755})
	tw.WriteHeader(&tar.Header{Name: dir + "/" + relaysFile, Mode: 0o644, Size: int64(len(content))})
	tw.Write(content)
	if err := tw.Close(); err != nil {
		return err
	}
	if err := r.dc.PutArchive(ctx, traefikName, "/", buf.Bytes()); err != nil {
		return err
	}
	r.mu.Lock()
	r.relaysHash = hash
	r.mu.Unlock()
	if len(relays) > 0 {
		r.logger.Info("relays updated", "count", len(relays))
	}
	return nil
}

// relaysConfig is Traefik's dynamic configuration for the relays: one router per app domain, to the
// Traefik of the app's node, keeping the Host header so that Traefik routes it.
func relaysConfig(relays []*agentpb.Relay, mode string) []byte {
	var b strings.Builder
	if len(relays) == 0 {
		return []byte("# No relay: every app of this public IP runs on this node.\n")
	}
	b.WriteString("http:\n  routers:\n")
	name := func(host string) string {
		return "relay-" + strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
				return r
			}
			return '-'
		}, host)
	}
	for _, rl := range relays {
		n := name(rl.GetHostname())
		fmt.Fprintf(&b, "    %s:\n      rule: \"Host(`%s`)\"\n      service: %s\n", n, rl.GetHostname(), n)
		if mode == "traefik" {
			fmt.Fprintf(&b, "      entryPoints: [websecure]\n      tls:\n        certResolver: %s\n", certResolver)
		} else {
			b.WriteString("      entryPoints: [web]\n")
		}
	}
	b.WriteString("  services:\n")
	for _, rl := range relays {
		fmt.Fprintf(&b, "    %s:\n      loadBalancer:\n        passHostHeader: true\n        servers:\n          - url: \"%s\"\n", name(rl.GetHostname()), rl.GetTarget())
	}
	return []byte(b.String())
}

type cpuSample struct {
	total, system uint64
}

// cpuPercent is a container's CPU use between two samples, in percent of one core, as docker stats shows
// it: the container's CPU time over the whole machine's (all its cores), times the number of cores. 908 %
// is a bit more than 9 cores busy; it can reach 100 % per core of the machine, and is never capped.
func cpuPercent(cur, prev cpuSample, onlineCPUs int) float64 {
	return float64(cur.total-prev.total) / float64(cur.system-prev.system) * float64(max(onlineCPUs, 1)) * 100
}

// sampleUsage fills the CPU and memory use of an app's running container, and what CPU it may use. CPU use
// needs a previous sample, so the first report after a (re)start has none.
func (r *Reconciler) sampleUsage(ctx context.Context, appID int64, ct docker.Container, st *agentpb.AppStatus) {
	stats, err := r.dc.Stats(ctx, containerName(appID))
	if err != nil {
		return
	}
	st.MemoryUsedBytes = stats.MemoryUsed()
	st.CpuCores, st.CpuLimit = float64(max(stats.CPUStats.OnlineCPUs, 1)), ct.HostConfig.CPULimit()
	cur := cpuSample{total: stats.CPUStats.CPUUsage.TotalUsage, system: stats.CPUStats.SystemUsage}
	r.mu.Lock()
	prev, ok := r.cpuSeen[appID]
	r.cpuSeen[appID] = cur
	r.mu.Unlock()
	if ok && cur.total >= prev.total && cur.system > prev.system {
		st.CpuPercent = cpuPercent(cur, prev, stats.CPUStats.OnlineCPUs)
	}
}

// Statuses reports the state of every desired app.
func (r *Reconciler) Statuses(ctx context.Context) []*agentpb.AppStatus {
	d := r.snapshot()
	if d == nil {
		return nil
	}
	out := make([]*agentpb.AppStatus, 0, len(d.GetApps()))
	for _, app := range d.GetApps() {
		if app.GetLeaving() {
			continue // moving to another node, which reports it
		}
		st := &agentpb.AppStatus{AppId: app.GetId()}
		r.mu.Lock()
		st.ErrorGeneration = r.errorGen[app.GetId()]
		progress, lastErr := r.progress[app.GetId()], r.lastError[app.GetId()]
		wait, waiting := r.waiting[app.GetId()]
		r.mu.Unlock()

		ct, err := r.dc.Inspect(ctx, containerName(app.GetId()))
		switch {
		case progress != "":
			st.State = progress
		case waiting && wait.blocked && (err != nil || !ct.State.Running):
			st.State, st.Error = "blocked", wait.reason
		case waiting && (err != nil || !ct.State.Running):
			st.State, st.WaitingFor = "waiting", wait.reason
		// A failed deployment with the previous version still running is reported with the version that
		// runs, and the error alongside.
		case lastErr != "" && (err != nil || !ct.State.Running):
			st.State, st.Error = "error", lastErr
		case errors.Is(err, docker.ErrNotFound):
			st.State = "stopped"
			if app.GetRunning() {
				st.State = "creating"
			}
		case err != nil:
			st.State, st.Error = "error", err.Error()
		default:
			st.Error = lastErr
			r.reportBindAccess(st, ct.ID)
			if waiting {
				// The running version stays until the next one can start.
				st.WaitingFor = wait.reason
			}
			st.ExitCode = int32(ct.State.ExitCode)
			st.OomKilled = ct.State.OOMKilled
			st.RestartCount = int32(ct.RestartCount)
			if t, err := time.Parse(time.RFC3339Nano, ct.State.StartedAt); err == nil && t.Year() > 1 {
				st.StartedAt = t.Unix()
			}
			if b := ct.NetworkSettings.Ports[strconv.Itoa(int(app.GetPort()))+"/tcp"]; len(b) > 0 {
				if p, err := strconv.Atoi(b[0].HostPort); err == nil {
					st.HostPort = int32(p)
				}
			}
			switch ct.State.Status {
			case "running":
				st.State = "running"
				st.Online = r.onlineVersion(ctx, app, ct, d.GetIngress().GetMode())
				r.sampleUsage(ctx, app.GetId(), ct, st)
				st.ListeningPorts = listeningPorts(ct.State.Pid)
			case "restarting":
				st.State = "restarting"
			case "created":
				st.State = "creating"
			default:
				st.State = "exited"
				if !app.GetRunning() {
					st.State = "stopped"
				} else if app.GetStack().GetJob() {
					st.State = jobState(ct)
				} else if ct.State.ExitCode == 0 && !ct.State.OOMKilled {
					st.State = "finished" // it ended by itself, its work done: not a crash
				}
			}
		}
		out = append(out, st)
	}
	r.mu.Lock()
	for id := range r.cpuSeen {
		if !slices.ContainsFunc(d.GetApps(), func(a *agentpb.AppSpec) bool { return a.GetId() == id }) {
			delete(r.cpuSeen, id)
		}
	}
	for id := range r.ranImage {
		if !slices.ContainsFunc(d.GetApps(), func(a *agentpb.AppSpec) bool { return a.GetId() == id }) {
			delete(r.ranImage, id)
		}
	}
	r.mu.Unlock()
	return out
}

const (
	// readyAfter is how long a new container without a health check must run without restarting before
	// it takes over; readyTimeout is how long it gets to become ready.
	readyAfter   = 5 * time.Second
	readyTimeout = 90 * time.Second
	// drainDelay lets Traefik switch to the new version's router before the old version stops (Traefik
	// applies Docker changes about every 2 seconds).
	drainDelay = 3 * time.Second
)

// rollOut replaces a running app's container without a gap: the new one starts next to the old one (both
// carry the app's Traefik router, so Traefik spreads requests over both), the old one goes once the new one
// is ready, and the new one takes the app's container name. A new version that does not start is removed
// and the old one keeps serving.
func (r *Reconciler) rollOut(ctx context.Context, app *agentpb.AppSpec, hash, ingressMode string) error {
	name := containerName(app.GetId())
	next := name + "-next"
	r.mu.Lock()
	failed := r.failedOut[app.GetId()] == hash
	r.mu.Unlock()
	if failed {
		return errors.New("la nouvelle version n'a pas démarré : l'ancienne reste en ligne (redéployez pour réessayer)")
	}
	r.dc.Remove(ctx, next) // a leftover from an interrupted rollout
	oldImage := ""
	if ct, err := r.dc.Inspect(ctx, name); err == nil {
		oldImage = ct.Config.Image
	}

	if err := r.imageReady(ctx, app, hash); err != nil {
		return err
	}
	defer r.setProgress(app.GetId(), "")
	r.setProgress(app.GetId(), "deploying")
	r.rolling = next
	defer func() { r.rolling = "" }()
	if err := r.createContainer(ctx, next, app, hash, ingressMode); err != nil {
		return err
	}
	if err := r.dc.Start(ctx, next); err != nil {
		r.dc.Remove(ctx, next)
		if app.GetGpu() != nil {
			err = gpuStartError(err)
		}
		return fmt.Errorf("démarrage de la nouvelle version : %w", err)
	}
	err := r.waitReady(ctx, next, func() bool {
		// The wait is long: the other apps' stops do not wait for it, nor does this one's.
		if !r.changed(r.settled) {
			return true
		}
		return slices.ContainsFunc(r.settle(ctx).GetApps(), func(a *agentpb.AppSpec) bool { return a.GetId() == app.GetId() && a.GetRunning() })
	})
	if errors.Is(err, errLater) {
		return errors.Join(err, r.dc.Remove(ctx, next))
	}
	if err != nil {
		r.dc.Remove(ctx, next)
		r.mu.Lock()
		r.failedOut[app.GetId()] = hash
		r.mu.Unlock()
		r.logger.Warn("new version did not start, keeping the old one", "app", app.GetName(), "err", err)
		return fmt.Errorf("la nouvelle version n'a pas démarré (%v) : l'ancienne reste en ligne", err)
	}
	// The new version's router has the higher priority: once Traefik has seen it, the old version gets no
	// more requests, and it stops with its grace period for the ones in flight.
	select {
	case <-ctx.Done():
	case <-time.After(drainDelay):
	}
	if err := r.dc.Stop(ctx, name); err != nil && !errors.Is(err, docker.ErrNotFound) {
		r.logger.Warn("stopping the old version failed", "app", app.GetName(), "err", err)
	}
	if err := r.dc.Remove(ctx, name); err != nil {
		return err
	}
	if err := r.dc.Rename(ctx, next, name); err != nil {
		return err
	}
	if oldImage != app.GetImage() {
		r.dropBuiltImage(ctx, oldImage)
	}
	r.mu.Lock()
	delete(r.failedOut, app.GetId())
	r.mu.Unlock()
	r.logger.Info("app rolled out without downtime", "app", app.GetName(), "image", app.GetImage())
	return nil
}

// waitReady waits for a container to be ready: healthy when its image has a health check, otherwise
// running for readyAfter without restarting. It gives up with errLater once wanted says no.
func (r *Reconciler) waitReady(ctx context.Context, name string, wanted func() bool) error {
	deadline := time.Now().Add(readyTimeout)
	for {
		if !wanted() {
			return errLater
		}
		ct, err := r.dc.Inspect(ctx, name)
		if err != nil {
			return err
		}
		switch {
		case ct.RestartCount > 0 || ct.State.Status == "exited" || ct.State.Status == "dead":
			if ct.State.OOMKilled {
				return errors.New("manque de mémoire")
			}
			return fmt.Errorf("elle s'est arrêtée, code %d", ct.State.ExitCode)
		case ct.State.Health != nil && ct.State.Health.Status == "healthy":
			return nil
		case ct.State.Health != nil && ct.State.Health.Status == "unhealthy":
			return errors.New("son health check échoue")
		case ct.State.Health == nil && ct.State.Running:
			if t, err := time.Parse(time.RFC3339Nano, ct.State.StartedAt); err == nil && time.Since(t) >= readyAfter {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return errors.New("elle n'est pas prête après 90 secondes")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
