package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/thomas-bsn/forgeyard/internal/agentpb"
	"github.com/thomas-bsn/forgeyard/internal/docker"
)

// An approved bind mount says what Docker lets through, not what the host's permissions allow the app's
// user. So the agent checks each mount as the app's main process: a short-lived container of the app's
// image, with the same bind mounts and the app's process namespace, runs the agent's own binary
// (`forgeyard-agent access-probe`), which takes the identity of process 1 and asks the kernel with
// access(2). Nothing is written in the folders, and nothing runs in the app's container: a helper planted
// by the image can therefore never run as root next to the app.

const (
	accessProbeLabel   = "access-probe" // the value of labelInternal on these containers
	accessProbeTimeout = 30 * time.Second
	accessCheckEvery   = 5 * time.Second // how often the apps are looked at, not probed

	accessOK      = "ok"
	accessDenied  = "denied"
	accessUnknown = "unknown"
)

// bindAccess is the last check of an app's container.
type bindAccess struct {
	container string
	at        time.Time
	runAs     string
	mounts    []*agentpb.BindAccess
}

// due tells whether a container must be checked: at first sight, a minute later while its start is recent
// (an entrypoint may drop root after a while) or a folder is refused (it may get fixed), else now and then.
func (b bindAccess) due(container string, startedAt, now time.Time) bool {
	every := 10 * time.Minute
	if b.at.Before(startedAt.Add(time.Minute)) {
		every = time.Minute
	}
	for _, m := range b.mounts {
		if m.GetRead() == accessDenied || m.GetWrite() == accessDenied {
			every = time.Minute
		}
	}
	return b.container != container || now.Sub(b.at) >= every
}

// WatchBindAccess checks the bind mounts of the running apps until ctx ends, apart from the
// reconciliation, which it never holds up.
func (r *Reconciler) WatchBindAccess(ctx context.Context) {
	// Left by an agent stopped in the middle of a check.
	if names, err := r.dc.ListByLabel(ctx, labelInternal+"="+accessProbeLabel); err == nil {
		for _, n := range names {
			r.dc.Remove(ctx, n)
		}
	}
	ticker := time.NewTicker(accessCheckEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.checkBindAccess(ctx)
		}
	}
}

func (r *Reconciler) checkBindAccess(ctx context.Context) {
	kept := map[int64]bool{}
	for _, app := range r.snapshot().GetApps() {
		if len(app.GetBindMounts()) == 0 || !app.GetRunning() {
			continue
		}
		kept[app.GetId()] = true
		ct, err := r.dc.Inspect(ctx, containerName(app.GetId()))
		if err != nil || !ct.State.Running {
			continue
		}
		r.mu.Lock()
		last := r.bindAccess[app.GetId()]
		r.mu.Unlock()
		started, _ := time.Parse(time.RFC3339Nano, ct.State.StartedAt)
		if !last.due(ct.ID, started, time.Now()) {
			continue
		}
		next := bindAccess{container: ct.ID}
		next.runAs, next.mounts, err = probeBindAccess(ctx, r.dc, app, ct)
		if err != nil {
			r.logger.Warn("checking an app's access to its host folders failed", "app", app.GetName(), "err", err)
			if last.container == ct.ID {
				next = last // an app that keeps crashing ends some checks: what one found stays
			} else {
				next.mounts = unknownAccess(app.GetBindMounts())
			}
		}
		next.at = time.Now()
		r.mu.Lock()
		r.bindAccess[app.GetId()] = next
		r.mu.Unlock()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for id := range r.bindAccess {
		if !kept[id] {
			delete(r.bindAccess, id)
		}
	}
}

// reportBindAccess adds the last check of this very container to an app's status.
func (r *Reconciler) reportBindAccess(st *agentpb.AppStatus, containerID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if b := r.bindAccess[st.GetAppId()]; b.container == containerID {
		st.BindAccess, st.RunAs = b.mounts, b.runAs
	}
}

func unknownAccess(mounts []*agentpb.BindMount) []*agentpb.BindAccess {
	out := make([]*agentpb.BindAccess, 0, len(mounts))
	for _, m := range mounts {
		a := &agentpb.BindAccess{Target: m.GetTarget(), Read: accessUnknown}
		if !m.GetReadOnly() {
			a.Write = accessUnknown
		}
		out = append(out, a)
	}
	return out
}

// accessReport is what the probe prints, its mounts in the order they were given.
type accessReport struct {
	RunAs  string                `json:"runAs"`
	Mounts []*agentpb.BindAccess `json:"mounts"`
}

// probeBindAccess checks a running container's bind mounts.
func probeBindAccess(ctx context.Context, dc *docker.Client, app *agentpb.AppSpec, ct docker.Container) (string, []*agentpb.BindAccess, error) {
	ctx, cancel := context.WithTimeout(ctx, accessProbeTimeout)
	defer cancel()
	helper, err := helperPath()
	if err != nil {
		return "", nil, err
	}
	mounts, _ := json.Marshal(unknownAccess(app.GetBindMounts()))
	name := "forgeyard-access-" + strconv.FormatInt(app.GetId(), 10)
	dc.Remove(ctx, name) // a leftover of an interrupted check
	if err := dc.Create(ctx, name, map[string]any{
		"Image":       ct.Config.Image,
		"Entrypoint":  []string{helper},
		"Cmd":         []string{"access-probe", string(mounts)},
		"User":        "0:0", // to take the identity of the app's process
		"WorkingDir":  "/",
		"Healthcheck": map[string]any{"Test": []string{"NONE"}},
		"Labels":      map[string]string{labelInternal: accessProbeLabel},
		"HostConfig": map[string]any{
			"NetworkMode": "none",
			"PidMode":     "container:" + ct.ID,
			"Mounts":      bindDockerMounts(app),
			"SecurityOpt": []string{"no-new-privileges:true"},
			"Memory":      128 << 20,
			"LogConfig":   map[string]any{"Type": "json-file"},
		},
	}); err != nil {
		return "", nil, err
	}
	defer dc.Remove(context.WithoutCancel(ctx), name)
	// Copied even if the image has a file there: that one is not the agent's.
	if err := copyHelper(ctx, dc, name); err != nil {
		return "", nil, err
	}
	if err := dc.Start(ctx, name); err != nil {
		return "", nil, err
	}
	if err := dc.Wait(ctx, name); err != nil {
		return "", nil, err
	}
	out, err := dc.Output(ctx, name)
	if err != nil {
		return "", nil, err
	}
	var report accessReport
	if err := json.Unmarshal([]byte(out), &report); err != nil || len(report.Mounts) != len(app.GetBindMounts()) {
		return "", nil, fmt.Errorf("the check gave no result: %q", out)
	}
	return report.RunAs, report.Mounts, nil
}

// identity is who a process is for the kernel's file permissions.
type identity struct {
	uid, gid int
	groups   []int
	caps     uint64 // its effective capabilities
}

// parseIdentity reads a /proc/<pid>/status.
func parseIdentity(status string) (identity, error) {
	id := identity{uid: -1, gid: -1}
	caps := false
	for _, line := range strings.Split(status, "\n") {
		key, rest, _ := strings.Cut(line, ":")
		f := strings.Fields(rest)
		var err error
		switch key {
		case "Uid", "Gid": // real, effective, saved, filesystem: the last one opens files
			if len(f) != 4 {
				return id, errors.New("unexpected " + line)
			}
			dst := &id.uid
			if key == "Gid" {
				dst = &id.gid
			}
			*dst, err = strconv.Atoi(f[3])
		case "Groups":
			for _, g := range f {
				n, gerr := strconv.Atoi(g)
				if gerr != nil {
					return id, gerr
				}
				id.groups = append(id.groups, n)
			}
		case "CapEff":
			if len(f) != 1 {
				return id, errors.New("unexpected " + line)
			}
			id.caps, err = strconv.ParseUint(f[0], 16, 64)
			caps = true
		}
		if err != nil {
			return id, err
		}
	}
	if id.uid < 0 || id.gid < 0 || !caps {
		return id, errors.New("no identity in the process status")
	}
	return id, nil
}

// usual tells whether taking the uid gives the same rights: root passes over file permissions and others do
// not, unless their capabilities (CAP_DAC_OVERRIDE, CAP_DAC_READ_SEARCH) say otherwise.
func (id identity) usual() bool {
	const override, readSearch = 1 << 1, 1 << 2
	if id.uid == 0 {
		return id.caps&override != 0
	}
	return id.caps&(override|readSearch) == 0
}

// AccessProbe is the probe's side: it takes the identity of process 1 and prints what it may do with each
// mount, given as a JSON list with an empty write for the read-only ones.
func AccessProbe(mounts string, w io.Writer) error {
	var report accessReport
	if err := json.Unmarshal([]byte(mounts), &report.Mounts); err != nil {
		return err
	}
	status, err := os.ReadFile("/proc/1/status")
	if err != nil {
		return err
	}
	id, err := parseIdentity(string(status))
	if err != nil {
		return err
	}
	report.RunAs = fmt.Sprintf("%d:%d", id.uid, id.gid)
	if id.usual() {
		dirs := make([]bool, len(report.Mounts))
		for i, m := range report.Mounts {
			info, err := os.Stat(m.Target)
			dirs[i] = err == nil && info.IsDir()
		}
		if err := errors.Join(syscall.Setgroups(id.groups), syscall.Setgid(id.gid), syscall.Setuid(id.uid)); err != nil {
			return err
		}
		for i, m := range report.Mounts {
			enter := uint32(0)
			if dirs[i] {
				enter = 1 // X_OK: a folder is of no use without going through it
			}
			m.Read = accessTo(m.Target, 4|enter)
			if m.Write != "" {
				m.Write = accessTo(m.Target, 2|enter)
			}
		}
	}
	return json.NewEncoder(w).Encode(report)
}

// accessTo asks the kernel, which applies ACLs and read-only filesystems too.
func accessTo(path string, mode uint32) string {
	switch err := syscall.Access(path, mode); {
	case err == nil:
		return accessOK
	case errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM), errors.Is(err, syscall.EROFS):
		return accessDenied
	}
	return accessUnknown
}
