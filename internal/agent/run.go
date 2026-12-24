package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/thomas-bsn/forgeyard/internal/agentpb"
	"github.com/thomas-bsn/forgeyard/internal/docker"
	"github.com/thomas-bsn/forgeyard/internal/version"
)

const (
	metricsInterval   = 5 * time.Second
	statusInterval    = 3 * time.Second
	externalsInterval = 10 * time.Second
	maxBackoff        = 30 * time.Second
)

// ErrRemoved means the control plane no longer accepts this node; retrying is pointless.
var ErrRemoved = errors.New("this node was removed from the server: join again with a new command from the Nodes page")

// Run keeps a stream open to the control plane until ctx ends, reconnecting with backoff. Containers keep
// running while the stream is down, and the last desired state keeps being enforced.
func Run(ctx context.Context, st *State, dc *docker.Client, logger *slog.Logger) error {
	conn, err := grpc.NewClient(st.AgentServer,
		grpc.WithTransportCredentials(credentials.NewTLS(st.TLS)),
		grpc.WithKeepaliveParams(keepalive.ClientParameters{Time: 30 * time.Second, Timeout: 10 * time.Second, PermitWithoutStream: true}),
	)
	if err != nil {
		return err
	}
	defer conn.Close()
	client := agentpb.NewAgentServiceClient(conn)

	var rec *Reconciler
	if dc != nil {
		rec = NewReconciler(dc, logger)
		if os.Getenv("FORGEYARD_HOST_ROOT") == "" && st.Directory != "" {
			if p, err := filepath.Abs(st.Directory); err == nil {
				rec.protectedPaths = []string{p}
			}
		}
		go rec.Run(ctx)
		go rec.WatchBindAccess(ctx)
	}

	// GPUs are checked once per agent, and again when the server asks: each connection sends the last check.
	gpus := &gpuState{}
	var mon *gpuMonitor
	if dc != nil {
		mon = newGpuMonitor(dc, logger)
	}
	backoff := time.Second
	for {
		connected, err := session(ctx, client, dc, rec, gpus, mon, logger)
		if ctx.Err() != nil {
			return nil
		}
		if status.Code(err) == codes.PermissionDenied {
			return fmt.Errorf("%w (%v)", ErrRemoved, status.Convert(err).Message())
		}
		if connected {
			backoff = time.Second
		}
		logger.Warn("connection to the server lost, retrying", "server", st.AgentServer, "in", backoff, "err", err)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

// session runs one stream. connected reports whether the server accepted it, to reset the backoff.
func session(ctx context.Context, client agentpb.AgentServiceClient, dc *docker.Client, rec *Reconciler, gpus *gpuState, mon *gpuMonitor, logger *slog.Logger) (connected bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := client.Connect(metadata.AppendToOutgoingContext(ctx, version.AppUserFeature, "1"))
	if err != nil {
		return false, err
	}
	// A failed Send only says io.EOF; the reason (e.g. PermissionDenied for a removed node) comes from
	// Recv, so the error is always read there.
	_ = stream.Send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_Hello{
		Hello: &agentpb.Hello{BindMounts: true, AppBackups: true, Github: true, AgentVersion: version.Commit, SelfUpdate: canSelfUpdate(ctx, dc), Info: nodeInfo(ctx, dc, logger)},
	}})
	msg, err := stream.Recv()
	if err != nil {
		return false, err
	}
	welcome := msg.GetWelcome()
	if welcome == nil {
		return false, errors.New("unexpected first message from the server")
	}
	logger.Info("connected to the server", "node", welcome.GetNodeName())

	// gRPC streams allow one sender at a time: everything goes through out.
	out := make(chan *agentpb.AgentMessage, 64)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case m := <-out:
				if err := stream.Send(m); err != nil {
					return // the stream is broken: Recv below reports why
				}
			}
		}
	}()
	send := func(m *agentpb.AgentMessage) {
		select {
		case out <- m:
		case <-ctx.Done():
		}
	}

	sendGpus := func(g *agentpb.NodeGpus) {
		if g.GetStatus() == "ok" {
			logger.Info("GPUs available to containers", "count", len(g.GetGpus()))
		}
		send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_NodeGpus{NodeGpus: g}})
	}

	var ext *externals
	if dc != nil {
		ext = newExternals(dc)
	}
	sendExternals := func() {
		if ext == nil {
			return
		}
		list, err := ext.list(ctx)
		if err != nil {
			logger.Warn("listing external containers failed", "err", err)
			return
		}
		send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_ExternalContainers{
			ExternalContainers: &agentpb.ExternalContainers{Containers: list},
		}})
	}
	sizes := &volumeSizes{}
	sendTopology := func() {
		if dc == nil {
			return
		}
		t, err := topology(ctx, dc, sizes)
		if err != nil {
			logger.Warn("describing the node's networks failed", "err", err)
			return
		}
		send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_Topology{Topology: t}})
	}

	go func() {
		metrics := time.NewTicker(metricsInterval)
		statuses := time.NewTicker(statusInterval)
		externalsTick := time.NewTicker(externalsInterval)
		defer metrics.Stop()
		defer statuses.Stop()
		defer externalsTick.Stop()
		sendExternals()
		sendTopology()
		send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_Metrics{Metrics: sampleMetrics(ctx, dc)}})
		if dc != nil {
			if last := gpus.get(); last != nil {
				sendGpus(last)
			} else {
				go gpus.check(ctx, dc, sendGpus)
			}
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-metrics.C:
				m := sampleMetrics(ctx, dc)
				if mon != nil {
					// GPUs are measured while an app uses them, on a node whose Docker gives them.
					mon.sync(ctx, rec != nil && rec.wantsGpu() && gpus.get().GetStatus() == "ok")
					m.Gpus = mon.metrics()
				}
				send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_Metrics{Metrics: m}})
			case <-externalsTick.C:
				sendExternals()
				sendTopology()
			case <-statuses.C:
				if rec != nil {
					send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_AppStatuses{
						AppStatuses: &agentpb.AppStatuses{Apps: rec.Statuses(ctx)},
					}})
				}
			}
		}
	}()

	logs := newLogStreams()
	defer logs.stopAll()
	execs := newExecSessions()
	defer execs.closeAll()
	for {
		msg, err := stream.Recv()
		if err != nil {
			return true, err
		}
		switch m := msg.GetMsg().(type) {
		case *agentpb.ServerMessage_DesiredState:
			if rec != nil {
				rec.SetDesired(m.DesiredState)
			}
		case *agentpb.ServerMessage_StartLogs:
			if dc != nil {
				logs.start(ctx, dc, ext, m.StartLogs, send)
			}
		case *agentpb.ServerMessage_StopLogs:
			logs.stop(m.StopLogs.GetStreamId())
		case *agentpb.ServerMessage_ExecStart:
			if dc != nil {
				execs.start(ctx, dc, ext, m.ExecStart, send)
			}
		case *agentpb.ServerMessage_ExecInput:
			execs.input(m.ExecInput)
		case *agentpb.ServerMessage_ExecResize:
			execs.resize(ctx, m.ExecResize)
		case *agentpb.ServerMessage_ExecClose:
			execs.close(m.ExecClose.GetSessionId())
		case *agentpb.ServerMessage_Uninstall:
			if dc == nil {
				// Nothing of Forgeyard's on a machine without Docker.
				send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_Uninstalled{Uninstalled: &agentpb.Uninstalled{}}})
			} else {
				go func() {
					// The server disconnects the agent as soon as it answers, which ends the session's context:
					// the cleanup must not end with it.
					uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
					defer cancel()
					logger.Info("node removed: deleting what Forgeyard put on it")
					res := ""
					if err := uninstall(uctx, dc); err != nil {
						logger.Warn("uninstalling left some things", "err", err)
						res = err.Error()
					}
					// The remover starts before the answer, as the agent stops once disconnected; it waits a
					// little before deleting the agent's container, so the answer goes out.
					stateDir := os.Getenv("FORGEYARD_AGENT_STATE")
					if stateDir == "" {
						stateDir = "/state"
					}
					if err := removeSelf(uctx, dc, stateDir); err != nil {
						logger.Warn("removing the agent's own container failed", "err", err)
					}
					send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_Uninstalled{Uninstalled: &agentpb.Uninstalled{Error: res}}})
				}()
			}
		case *agentpb.ServerMessage_TunnelOpen:
			if dc != nil && m.TunnelOpen.GetSftpAppId() != 0 {
				go openSFTP(ctx, client, dc, m.TunnelOpen.GetTunnelId(), m.TunnelOpen.GetSftpAppId(), logger)
			} else if dc != nil {
				go openTunnel(ctx, client, dc, m.TunnelOpen.GetTunnelId(), logger)
			}
		case *agentpb.ServerMessage_DropAppData:
			if dc != nil {
				go func(appID int64) {
					dctx, cancel := context.WithTimeout(ctx, time.Minute)
					defer cancel()
					if err := dropAppData(dctx, dc, appID); err != nil {
						logger.Warn("deleting a deleted app's data failed", "app_id", appID, "err", err)
						return
					}
					logger.Info("deleted app's data removed", "app_id", appID)
				}(m.DropAppData.GetAppId())
			}
		case *agentpb.ServerMessage_ValidateBindMounts:
			go func(check *agentpb.ValidateBindMounts) {
				result := &agentpb.BindValidationResult{Id: check.GetId()}
				protected := append([]string(nil), check.GetProtectedHostPaths()...)
				if rec != nil {
					protected = append(protected, rec.protectedPaths...)
				}
				mounts, err := validateHostMounts(ctx, dc, check.GetMounts(), protected...)
				if err != nil {
					result.Error = err.Error()
				} else {
					result.Mounts = mounts
				}
				send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_BindValidationResult{BindValidationResult: result}})
			}(m.ValidateBindMounts)
		case *agentpb.ServerMessage_ProbeGpus:
			if dc != nil {
				go gpus.check(ctx, dc, sendGpus)
			}
		case *agentpb.ServerMessage_BackupJob:
			go func(job *agentpb.BackupJob) {
				bctx, cancel := context.WithTimeout(ctx, 6*time.Hour)
				defer cancel()
				if dc == nil {
					send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_BackupResult{BackupResult: &agentpb.BackupResult{Id: job.GetId(), Error: "Docker n'est pas joignable sur ce node"}}})
					return
				}
				logger.Info("backup job", "op", job.GetOp(), "volume", job.GetVolume(), "tag", job.GetTag())
				res := runBackupJob(bctx, dc, job)
				if res.GetError() != "" {
					logger.Warn("backup job failed", "op", job.GetOp(), "tag", job.GetTag(), "err", res.GetError())
				}
				send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_BackupResult{BackupResult: res}})
			}(m.BackupJob)
		case *agentpb.ServerMessage_DropStack:
			if dc != nil {
				go func(m *agentpb.DropStack) {
					dctx, cancel := context.WithTimeout(ctx, time.Minute)
					defer cancel()
					if err := dropStack(dctx, dc, m.GetStackId(), m.GetVolumes()); err != nil {
						logger.Warn("deleting a deleted stack's containers failed", "stack_id", m.GetStackId(), "err", err)
						return
					}
					logger.Info("deleted stack removed", "stack_id", m.GetStackId(), "volumes", m.GetVolumes())
				}(m.DropStack)
			}
		case *agentpb.ServerMessage_UpdateAgent:
			go func(image string) {
				logger.Info("updating the agent", "image", image)
				uctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
				defer cancel()
				if dc == nil {
					return
				}
				progress := func(step string) {
					send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_UpdateProgress{UpdateProgress: &agentpb.UpdateProgress{Step: step}}})
				}
				if err := startUpdate(uctx, dc, image, progress); err != nil {
					logger.Warn("agent update failed", "image", image, "err", err)
					send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_UpdateFailed{UpdateFailed: &agentpb.UpdateFailed{Error: err.Error()}}})
				}
			}(m.UpdateAgent.GetImage())
		case *agentpb.ServerMessage_ContainerAction:
			if ext != nil {
				go func(a *agentpb.ContainerAction) {
					if err := ext.act(ctx, a); err != nil {
						logger.Warn("container action failed", "container", a.GetContainerId(), "action", a.GetAction(), "err", err)
					}
					sendExternals() // show the new state right away
				}(m.ContainerAction)
			}
		}
	}
}

// logStreams are the container log streams the control plane is watching.
type logStreams struct {
	mu      sync.Mutex
	cancels map[string]context.CancelFunc
}

func newLogStreams() *logStreams {
	return &logStreams{cancels: map[string]context.CancelFunc{}}
}

func (l *logStreams) start(ctx context.Context, dc *docker.Client, ext *externals, req *agentpb.StartLogs, send func(*agentpb.AgentMessage)) {
	ctx, cancel := context.WithCancel(ctx)
	id := req.GetStreamId()
	l.mu.Lock()
	l.cancels[id] = cancel
	l.mu.Unlock()
	go func() {
		defer l.stop(id)
		line := func(text string, stderr, end bool) {
			send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_LogLine{LogLine: &agentpb.LogLine{
				StreamId: id, Text: text, Stderr: stderr, End: end,
			}}})
		}
		if req.GetAgent() {
			past, next, stop := Logs.follow(int(req.GetTail()))
			defer stop()
			for _, l := range past {
				line(l, false, false)
			}
			for {
				select {
				case <-ctx.Done():
					return
				case l := <-next:
					line(l, false, false)
				}
			}
		}
		name := containerName(req.GetAppId())
		if req.GetAppId() == 0 {
			// An external container: only those, never Forgeyard's own containers.
			c, err := ext.external(ctx, req.GetContainerId())
			if err != nil {
				line("Conteneur introuvable sur ce node.", true, true)
				return
			}
			name = c.ID
		}
		err := dc.Logs(ctx, name, int(req.GetTail()), func(l docker.LogLine) {
			line(l.Text, l.Stderr, false)
		})
		if ctx.Err() != nil {
			return // stopped by the control plane
		}
		switch {
		case errors.Is(err, docker.ErrNotFound):
			line("Aucun conteneur pour cette app : elle n'a pas encore démarré.", true, true)
		case err != nil:
			line(err.Error(), true, true)
		default:
			line("", false, true)
		}
	}()
}

func (l *logStreams) stop(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if cancel, ok := l.cancels[id]; ok {
		cancel()
		delete(l.cancels, id)
	}
}

func (l *logStreams) stopAll() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for id, cancel := range l.cancels {
		cancel()
		delete(l.cancels, id)
	}
}
