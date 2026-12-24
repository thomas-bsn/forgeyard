package api

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/thomas-bsn/forgeyard/internal/agentpb"
	"github.com/thomas-bsn/forgeyard/internal/store/db"
)

// The versions of a standalone app: what really went online, to go back to. An edit whose deployment
// failed is not one.

func deployer(r *http.Request) sql.NullInt64 {
	return sql.NullInt64{Int64: currentUser(r).ID, Valid: true}
}

// runImage is the image a node runs for an app, and the one it built earlier when there is one to reuse.
// After going back to a version, a pulled image is its digest: its tag may have moved since.
func runImage(a db.App) (image, built string) {
	if a.PinnedImage != "" && a.Dockerfile == "" && a.Github == "" {
		return a.PinnedImage, ""
	}
	return a.Image, a.PinnedImage
}

// recordVersion keeps the version of an app its node reports online.
func (s *Server) recordVersion(nodeID, appID int64, v *agentpb.OnlineVersion) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	online := false
	err := s.store.InTx(ctx, func(q *db.Queries) error {
		a, err := q.GetApp(ctx, appID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		// Changed since: the row no longer tells what runs, and the current version is reported next.
		if a.NodeID != nodeID || a.StackID != 0 || a.Generation != v.GetGeneration() || v.GetImage() == "" {
			return nil
		}
		online = true
		last, err := q.LatestAppVersion(ctx, appID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil {
			if last.Generation == a.Generation && last.NodeID == nodeID {
				return nil
			}
			same, err := s.sameVersion(last, a, v.GetImage())
			if err != nil {
				return err
			}
			if same {
				return q.SetAppVersionOnline(ctx, db.SetAppVersionOnlineParams{Generation: a.Generation, NodeID: nodeID, ID: last.ID})
			}
		}
		if err := q.AddAppVersion(ctx, db.AddAppVersionParams{
			AppID: a.ID, Generation: a.Generation, NodeID: nodeID, Image: a.Image, Dockerfile: a.Dockerfile, Github: a.Github, ImageDigest: v.GetImage(),
			Port: a.Port, EnvSealed: a.EnvSealed, MemoryMb: a.MemoryMb, CpuMillis: a.CpuMillis, Volumes: a.Volumes, Gpu: a.Gpu, RunUser: a.RunUser, DeployedBy: a.DeployedBy, OnlineAt: time.Now().Unix(),
		}); err != nil {
			return err
		}
		return q.PruneAppVersions(ctx, a.ID)
	})
	if err != nil {
		s.logger.Error("recording an app version failed", "app_id", appID, "err", err)
	} else if online {
		s.setGithubState(appID, v.GetGeneration(), "success")
	}
}

func (s *Server) sameVersion(v db.AppVersion, a db.App, digest string) (bool, error) {
	if v.ImageDigest != digest || v.Image != a.Image || v.Dockerfile != a.Dockerfile || v.Github != a.Github || v.Port != a.Port || v.MemoryMb != a.MemoryMb || v.CpuMillis != a.CpuMillis || v.Volumes != a.Volumes || v.Gpu != a.Gpu || v.RunUser != a.RunUser {
		return false, nil
	}
	was, err := s.openEnv(v.EnvSealed)
	if err != nil {
		return false, err
	}
	is, err := s.openEnv(a.EnvSealed)
	return maps.Equal(was, is), err
}

// envChange names the variables that going back to a version changes, never their values.
type envChange struct {
	Added   []string `json:"added,omitempty"`
	Changed []string `json:"changed,omitempty"`
	Removed []string `json:"removed,omitempty"`
}

func envChanges(from, to map[string]string) *envChange {
	c := &envChange{}
	for _, k := range slices.Sorted(maps.Keys(to)) {
		if v, ok := from[k]; !ok {
			c.Added = append(c.Added, k)
		} else if v != to[k] {
			c.Changed = append(c.Changed, k)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(from)) {
		if _, ok := to[k]; !ok {
			c.Removed = append(c.Removed, k)
		}
	}
	return c
}

type appVersionResponse struct {
	ID          int64       `json:"id"`
	OnlineAt    int64       `json:"onlineAt"`
	By          string      `json:"by,omitempty"`
	Image       string      `json:"image"`
	Built       bool        `json:"built"` // from a Dockerfile or GitHub: going back may build it again
	ImageDigest string      `json:"imageDigest"`
	Port        int64       `json:"port"`
	MemoryMB    int64       `json:"memoryMb"`
	CPU         float64     `json:"cpuReservation,omitempty"` // in cores
	Volumes     []string    `json:"volumes"`
	GPU         *gpuRequest `json:"gpu,omitempty"`
	User        string      `json:"user,omitempty"` // the container's, '' for the image's own
	Current     bool        `json:"current"`        // the last one that went online
	Restorable  bool        `json:"restorable"`     // not what the app is already set to run
	Env         *envChange  `json:"env,omitempty"`  // for who may change the variables

	GitHub *githubSource `json:"github,omitempty"` // with the env
}

func (s *Server) handleListAppVersions(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFromPath(w, r, actView)
	if !ok {
		return
	}
	canUpdate, err := s.can(r.Context(), currentUser(r), appResource(a), actUpdate)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	rows, err := s.store.ListAppVersions(r.Context(), a.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	env, err := s.openEnv(a.EnvSealed)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]appVersionResponse, 0, len(rows))
	for i, row := range rows {
		v := row.AppVersion
		as := db.App{Volumes: v.Volumes, Gpu: v.Gpu}
		resp := appVersionResponse{
			ID: v.ID, OnlineAt: v.OnlineAt, By: row.DeployedByName, Image: v.Image, Built: v.Dockerfile != "" || v.Github != "", ImageDigest: v.ImageDigest,
			Port: v.Port, MemoryMB: v.MemoryMb, CPU: float64(v.CpuMillis) / 1000, Volumes: appVolumes(as), GPU: appGpu(as), User: v.RunUser,
			Current: i == 0, Restorable: i != 0 || v.Generation != a.Generation,
		}
		if canUpdate {
			was, err := s.openEnv(v.EnvSealed)
			if err != nil {
				s.internalError(w, r, err)
				return
			}
			resp.Env, resp.GitHub = envChanges(env, was), githubOf(v.Github)
		}
		out = append(out, resp)
	}
	writeJSON(w, http.StatusOK, out)
}

// handleRestoreAppVersion goes back to a previous version: an ordinary deployment of its configuration
// and its image, under the same checks as an edit and a start. The data of the volumes is left alone.
func (s *Server) handleRestoreAppVersion(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a, ok := s.appFromPath(w, r, actUpdate)
	if !ok {
		return
	}
	if canDeploy, err := s.can(ctx, currentUser(r), appResource(a), actDeploy); err != nil {
		s.internalError(w, r, err)
		return
	} else if !canDeploy {
		writeError(w, http.StatusForbidden, errRole)
		return
	}
	if a.StackID != 0 {
		writeError(w, http.StatusConflict, errStackApp)
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("version"), 10, 64)
	v, err := s.store.GetAppVersion(ctx, db.GetAppVersionParams{ID: id, AppID: a.ID})
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "cette version n'est plus gardée")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if v.Generation == a.Generation {
		writeError(w, http.StatusConflict, "l'app est déjà sur cette version")
		return
	}
	if len(appBinds(a)) > 0 && a.BindAuthorized == 0 {
		writeError(w, http.StatusConflict, errBindRevoked.Error())
		return
	}
	owner, err := s.store.GetUserByID(ctx, a.OwnerID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if owner.AppsSuspended != 0 {
		writeError(w, http.StatusForbidden, errSuspended)
		return
	}
	env, err := s.openEnv(v.EnvSealed)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	as := db.App{Volumes: v.Volumes, Gpu: v.Gpu}
	s.deployConfig(w, r, a, appInput{
		Kind: a.Kind, Image: v.Image, Dockerfile: v.Dockerfile, GitHub: githubOf(v.Github), Port: int(v.Port), Env: env,
		MemoryMB: int(v.MemoryMb), CPUReservation: float64(v.CpuMillis) / 1000, Volumes: appVolumes(as), GPU: appGpu(as), User: v.RunUser,
	}, &v)
}

// startRestored starts an app on the version just restored, like starting it by hand.
func startRestored(ctx context.Context, q *db.Queries, a db.App) (db.App, error) {
	if len(appBinds(a)) > 0 && a.BindAuthorized == 0 {
		return a, errBindRevoked // revoked meanwhile
	}
	if err := checkMayStart(ctx, q, a.OwnerID); err != nil {
		return a, err
	}
	if err := q.ClearCrashSuspension(ctx, a.ID); err != nil {
		return a, err
	}
	return q.SetAppRunning(ctx, db.SetAppRunningParams{Running: 1, UpdatedAt: a.UpdatedAt, ID: a.ID})
}

// versionRestored finishes a rollback once it is saved.
func (s *Server) versionRestored(w http.ResponseWriter, r *http.Request, a db.App) {
	s.mu.Lock()
	delete(s.crashes, a.ID) // a crash-suspended app gets a fresh count
	s.mu.Unlock()
	source, built := runImage(a)
	if built != "" {
		source = "Dockerfile (" + a.Image + ")"
	}
	if src := githubOf(a.Github); src != nil {
		source = src.at()
	}
	s.appEventBy(a.ID, currentUser(r).ID, eventInfo, "Retour à une version précédente par "+currentUser(r).DisplayName+" : "+source)
	s.logger.Info("app version restored", "app", a.Name, "image", source, "by", currentUser(r).DisplayName)
	s.githubDeploying(a)
	s.push(r.Context(), a.NodeID)
	s.writeApp(w, r, http.StatusOK, a, true)
}
