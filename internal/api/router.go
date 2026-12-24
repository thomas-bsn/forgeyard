// Package api exposes the control plane's HTTP API and serves the web UI.
package api

import (
	"context"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/thomas-bsn/forgeyard/internal/auth"
	"github.com/thomas-bsn/forgeyard/internal/discord"
	"github.com/thomas-bsn/forgeyard/internal/dns"
	"github.com/thomas-bsn/forgeyard/internal/github"
	"github.com/thomas-bsn/forgeyard/internal/nodes"
	"github.com/thomas-bsn/forgeyard/internal/pki"
	"github.com/thomas-bsn/forgeyard/internal/registry"
	"github.com/thomas-bsn/forgeyard/internal/secrets"
	"github.com/thomas-bsn/forgeyard/internal/store"
)

// Deps are the services the HTTP handlers use.
type Deps struct {
	DataDir string // native server data directory, protected from local-node bind mounts
	Store   *store.Store
	Logger  *slog.Logger
	Secrets *secrets.Box
	CA      *pki.CA
	Nodes   *nodes.Hub
	// AgentPort is the port agents dial for their gRPC stream.
	AgentPort string
	// HTTPPort is the port of the API and web UI, where Forgeyard's machine's Traefik sends tunneled apps.
	HTTPPort string
	// TrustedProxies may set X-Forwarded-For and X-Forwarded-Proto.
	TrustedProxies []netip.Prefix
	// AgentImage is the agent's container image shown in join commands.
	AgentImage string
	// JoinDir is shared with the agent of the Compose project, to enable this machine as a node; empty
	// when there is no such agent (e.g. the server runs as a plain binary).
	JoinDir string
	// LocalServerURL is how that agent reaches the server, e.g. http://forgeyard:8080.
	LocalServerURL string
	// SSHPort is the SSH gateway's public port (0 without a gateway), SSHHost the host shown in ssh
	// commands (empty: the instance's public IP, else Forgeyard's own host).
	SSHPort int
	SSHHost string
}

// Server holds the dependencies of the HTTP handlers.
type Server struct {
	dataDir   string
	store     *store.Store
	logger    *slog.Logger
	limiter   *auth.LoginLimiter
	discord   *discord.Client
	secrets   *secrets.Box
	ca        *pki.CA
	nodes     *nodes.Hub
	agentPort string
	httpPort  string

	trustedProxies []netip.Prefix
	agentImage     string
	joinDir        string
	localServerURL string
	sshPort        int
	sshHost        string

	// Replaced in tests.
	newDNSProvider func(name string, creds map[string]string) (dns.Provider, error)
	lookupHost     func(ctx context.Context, host string) ([]string, error)
	httpClient     *http.Client // for Docker Hub logos
	registryClient *http.Client // for the ports images expose
	probeClient    *http.Client // requests an app's address, as a visitor would
	github         *github.Client

	mu          sync.Mutex
	setupToken  string                // empty once setup is completed
	oauthStates map[string]oauthState // pending Discord sign-ins, by state value

	crashes       map[int64][]time.Time // recent crashes, by app ID
	crashNotified map[int64]time.Time   // when the owner last heard of a crash, by app ID
	nodeGen       map[int64]int         // bumped at each connection change, to cancel a pending offline alert
	nodeReported  map[int64]bool        // nodes reported offline to the admins
	imagePorts    map[string]imagePorts // ports images expose, by image name
	// agentUpdateTried is when each node's agent was last asked to update.
	agentUpdateTried map[int64]time.Time

	tunnelMu      sync.RWMutex
	tunneledHosts map[string]int64 // tunneled apps' domains, by their nodes

	// backupMu runs one backup job at a time: restic's pruning locks the repository.
	backupMu sync.Mutex

	githubTokens    map[githubTokenKey]github.RepoToken // under mu
	githubBigBodies chan struct{}                       // bounds the big webhook bodies held in memory
	githubUserMu    sync.Mutex                          // one refresh of a user's token at a time
	githubStatusMu  sync.Mutex                          // keeps commit statuses in order
}

// NewServer returns a Server. setupToken must be non-empty while the setup wizard has not been completed.
func NewServer(d Deps, setupToken string) *Server {
	s := &Server{
		dataDir: d.DataDir, store: d.Store,
		logger:    d.Logger,
		ca:        d.CA,
		nodes:     d.Nodes,
		agentPort: d.AgentPort,
		httpPort:  d.HTTPPort,

		trustedProxies:   d.TrustedProxies,
		agentImage:       d.AgentImage,
		joinDir:          d.JoinDir,
		localServerURL:   d.LocalServerURL,
		sshPort:          d.SSHPort,
		sshHost:          d.SSHHost,
		limiter:          auth.NewLoginLimiter(10, 15*time.Minute),
		discord:          discord.NewClient(),
		secrets:          d.Secrets,
		setupToken:       setupToken,
		oauthStates:      make(map[string]oauthState),
		crashes:          make(map[int64][]time.Time),
		crashNotified:    make(map[int64]time.Time),
		nodeGen:          make(map[int64]int),
		nodeReported:     make(map[int64]bool),
		imagePorts:       make(map[string]imagePorts),
		agentUpdateTried: make(map[int64]time.Time),
		github:           github.NewClient(),
		githubTokens:     make(map[githubTokenKey]github.RepoToken),
		githubBigBodies:  make(chan struct{}, 4),

		newDNSProvider: dns.New,
		lookupHost:     net.DefaultResolver.LookupHost,
		httpClient:     &http.Client{Timeout: 10 * time.Second},
		registryClient: registry.PublicClient(),
		probeClient: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse // the app's own answer, not where it sends
		}},
	}
	d.Nodes.Desired = s.desiredState
	d.Nodes.StateChanged = s.onAppStateChange
	d.Nodes.VersionOnline = s.recordVersion
	d.Nodes.DeployFailed = s.deployFailed
	d.Nodes.ExternalChanged = s.onExternalChange
	d.Nodes.NodeChanged = s.onNodeChange
	return s
}

// Handler returns the HTTP handler for the API and the single-page web UI.
func (s *Server) Handler(webFS fs.FS) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /api/instance", s.handleInstance)
	mux.HandleFunc("GET /api/instance/icon", s.handleGetIcon)
	mux.HandleFunc("PUT /api/admin/settings/icon", s.requireSuperadmin(s.handlePutIcon))
	mux.HandleFunc("DELETE /api/admin/settings/icon", s.requireSuperadmin(s.handleDeleteIcon))
	mux.HandleFunc("POST /api/setup", s.handleSetup)
	mux.HandleFunc("POST /api/setup/discord", s.handleSetupDiscord)
	mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	mux.HandleFunc("GET /api/auth/me", s.requireUser(s.handleMe))
	mux.HandleFunc("PUT /api/me/profile", s.requireUser(s.handlePutProfile))
	mux.HandleFunc("PUT /api/me/avatar", s.requireUser(s.handlePutAvatar))
	mux.HandleFunc("DELETE /api/me/avatar", s.requireUser(s.handleDeleteAvatar))
	mux.HandleFunc("PUT /api/me/password", s.requireUser(s.handlePutPassword))
	mux.HandleFunc("GET /api/me/sessions", s.requireUser(s.handleListSessions))
	mux.HandleFunc("DELETE /api/me/sessions/{id}", s.requireUser(s.handleDeleteSession))
	mux.HandleFunc("GET /api/users/{id}/avatar", s.requireUser(s.handleGetAvatar))
	mux.HandleFunc("PUT /api/me/banner", s.requireUser(s.handlePutBanner))
	mux.HandleFunc("DELETE /api/me/banner", s.requireUser(s.handleDeleteBanner))
	mux.HandleFunc("GET /api/users/{id}/banner", s.requireUser(s.handleGetBanner))
	mux.HandleFunc("GET /api/members", s.requireUser(s.handleListMembers))
	mux.HandleFunc("GET /api/members/{id}", s.requireUser(s.handleGetMember))
	mux.HandleFunc("PUT /api/apps/{id}/public", s.requireUser(s.handleSetAppPublic))
	mux.HandleFunc("POST /api/admin/apps/{id}/move", s.requireAdmin(s.handleMoveApp))
	mux.HandleFunc("POST /api/admin/apps/{id}/bind-mounts/revoke", s.requireAdmin(s.handleRevokeAppBindMounts))
	mux.HandleFunc("POST /api/admin/stacks/{id}/bind-mounts/revoke", s.requireAdmin(s.handleRevokeStackBindMounts))
	mux.HandleFunc("PUT /api/apps/{id}/logo", s.requireUser(s.handlePutAppLogo))
	mux.HandleFunc("GET /api/apps/{id}/logo", s.requireUser(s.handleGetAppLogo))
	mux.HandleFunc("GET /api/logos", s.requireUser(s.handleImageLogo))
	mux.HandleFunc("GET /api/images/ports", s.requireUser(s.handleImagePorts))
	mux.HandleFunc("GET /api/gpus", s.requireUser(s.handleListGpus))
	mux.HandleFunc("GET /api/bind-requests/nodes", s.requireUser(s.handleBindNodeChoices))
	mux.HandleFunc("GET /api/bind-requests", s.requireUser(s.handleListBindRequests))
	mux.HandleFunc("POST /api/bind-requests", s.requireUser(s.handleCreateBindRequest))
	mux.HandleFunc("GET /api/bind-requests/{id}", s.requireUser(s.handleGetBindRequest))
	mux.HandleFunc("POST /api/bind-requests/{id}/cancel", s.requireUser(s.handleDecideBindRequest))
	mux.HandleFunc("POST /api/admin/bind-requests/{id}/validate", s.requireSuperadmin(s.handleValidateBindRequest))
	mux.HandleFunc("POST /api/admin/bind-requests/{id}/approve", s.requireSuperadmin(s.handleApproveBindRequest))
	mux.HandleFunc("POST /api/admin/bind-requests/{id}/retry", s.requireSuperadmin(s.handleApproveBindRequest))
	mux.HandleFunc("GET /api/admin/bind-requests", s.requireSuperadmin(s.handleListBindRequests))
	mux.HandleFunc("POST /api/admin/bind-requests/{id}/refuse", s.requireSuperadmin(s.handleDecideBindRequest))
	mux.HandleFunc("POST /api/admin/bind-requests/{id}/reveal", s.requireSuperadmin(s.handleRevealBindRequest))
	mux.HandleFunc("GET /api/support/tickets", s.requireUser(s.handleListTickets))
	mux.HandleFunc("POST /api/support/tickets", s.requireUser(s.handleCreateTicket))
	mux.HandleFunc("GET /api/support/tickets/{id}", s.requireUser(s.handleGetTicket))
	mux.HandleFunc("POST /api/support/tickets/{id}/messages", s.requireUser(s.handleTicketMessage))
	mux.HandleFunc("PUT /api/support/tickets/{id}/status", s.requireUser(s.handleTicketStatus))
	mux.HandleFunc("GET /api/auth/link", s.handleLoginLink)
	mux.HandleFunc("GET /api/auth/discord", s.handleDiscordStart)
	mux.HandleFunc("GET /api/auth/discord/callback", s.handleDiscordCallback)

	mux.HandleFunc("GET /api/admin/requests", s.requireAdmin(s.handleListRequests))
	mux.HandleFunc("POST /api/admin/requests/{id}/accept", s.requireAdmin(s.handleAcceptRequest))
	mux.HandleFunc("POST /api/admin/requests/{id}/refuse", s.requireAdmin(s.handleRefuseRequest))
	mux.HandleFunc("GET /api/admin/settings/discord", s.requireAdmin(s.handleGetDiscordSettings))
	mux.HandleFunc("PUT /api/admin/settings/discord", s.requireAdmin(s.handlePutDiscordSettings))
	mux.HandleFunc("GET /api/admin/settings/discord/bot", s.requireAdmin(s.handleGetDiscordBot))
	mux.HandleFunc("PUT /api/admin/settings/discord/bot", s.requireAdmin(s.handlePutDiscordBot))
	mux.HandleFunc("DELETE /api/admin/settings/discord/bot", s.requireAdmin(s.handleDeleteDiscordBot))
	mux.HandleFunc("POST /api/me/discord/refresh", s.requireUser(s.handleRefreshMyDiscord))
	mux.HandleFunc("GET /api/caddy/ask", s.handleCaddyAsk)
	mux.HandleFunc("GET /api/apps", s.requireUser(s.handleListApps))
	mux.HandleFunc("GET /api/admin/nodes/choices", s.requireAdmin(s.handleNodeChoices))
	mux.HandleFunc("POST /api/admin/nodes/{id}/update-agent", s.requireAdmin(s.handleUpdateAgent))
	mux.HandleFunc("GET /api/admin/nodes/{id}/logs", s.requireAdmin(s.handleAgentLogs))
	mux.HandleFunc("POST /api/admin/nodes/{id}/check", s.requireAdmin(s.handleCheckNode))
	mux.HandleFunc("GET /api/admin/topology", s.requireAdmin(s.handleTopology))
	mux.HandleFunc("GET /api/admin/settings/agents", s.requireAdmin(s.handleGetAgentSettings))
	mux.HandleFunc("PUT /api/admin/settings/agents", s.requireAdmin(s.handlePutAgentSettings))
	mux.HandleFunc("GET /api/admin/settings/capacity", s.requireAdmin(s.handleGetCapacitySettings))
	mux.HandleFunc("PUT /api/admin/settings/capacity", s.requireAdmin(s.handlePutCapacitySettings))
	mux.HandleFunc("POST /api/apps", s.requireUser(s.handleCreateApp))
	mux.HandleFunc("GET /api/apps/{id}", s.requireUser(s.handleGetApp))
	mux.HandleFunc("PUT /api/apps/{id}", s.requireUser(s.handleUpdateApp))
	mux.HandleFunc("POST /api/apps/{id}/{action}", s.requireUser(s.handleAppAction))
	mux.HandleFunc("DELETE /api/apps/{id}", s.requireUser(s.handleDeleteApp))
	mux.HandleFunc("GET /api/apps/{id}/logs", s.requireUser(s.handleAppLogs))
	mux.HandleFunc("GET /api/apps/{id}/versions", s.requireUser(s.handleListAppVersions))
	mux.HandleFunc("POST /api/apps/{id}/versions/{version}/restore", s.requireUser(s.handleRestoreAppVersion))
	mux.HandleFunc("GET /api/apps/{id}/events", s.requireUser(s.handleAppEvents))
	mux.HandleFunc("GET /api/apps/{id}/network", s.requireUser(s.handleAppNetwork))
	mux.HandleFunc("POST /api/apps/{id}/network/test", s.requireUser(s.handleAppProbe))
	mux.HandleFunc("GET /api/apps/{id}/terminal", s.requireUser(s.handleAppTerminal))
	mux.HandleFunc("GET /api/admin/nodes/{node}/containers/{container}/terminal", s.requireSuperadmin(s.handleContainerTerminal))
	mux.HandleFunc("GET /api/apps/{id}/usage", s.requireUser(s.handleAppUsage))
	mux.HandleFunc("GET /api/apps/{id}/env", s.requireUser(s.handleRevealAppEnv))
	mux.HandleFunc("GET /api/apps/{id}/members", s.requireUser(s.handleListAppMembers))
	mux.HandleFunc("PUT /api/apps/{id}/members/{user}", s.requireUser(s.handleSetAppMember))
	mux.HandleFunc("DELETE /api/apps/{id}/members/{user}", s.requireUser(s.handleRemoveAppMember))
	mux.HandleFunc("POST /api/apps/{id}/transfer", s.requireUser(s.handleTransferApp))
	mux.HandleFunc("GET /api/admin/containers", s.requireAdmin(s.handleListContainers))
	mux.HandleFunc("POST /api/admin/nodes/{node}/containers/{container}/{action}", s.requireSuperadmin(s.handleContainerAction))
	mux.HandleFunc("GET /api/admin/nodes/{node}/containers/{container}/logs", s.requireSuperadmin(s.handleContainerLogs))
	mux.HandleFunc("GET /api/admin/nodes/{node}/containers/{container}/usage", s.requireAdmin(s.handleContainerUsage))
	mux.HandleFunc("GET /api/admin/nodes/{node}/containers/{container}/events", s.requireAdmin(s.handleContainerEvents))
	mux.HandleFunc("GET /api/admin/settings/notifications", s.requireAdmin(s.handleGetNotifySettings))
	mux.HandleFunc("PUT /api/admin/settings/notifications", s.requireAdmin(s.handlePutNotifySettings))
	mux.HandleFunc("POST /api/admin/settings/notifications/test", s.requireAdmin(s.handleTestAdminNotify))
	mux.HandleFunc("POST /api/admin/settings/notifications/test-support", s.requireAdmin(s.handleTestSupportNotify))
	mux.HandleFunc("GET /api/me/ssh-keys", s.requireUser(s.handleListSSHKeys))
	mux.HandleFunc("POST /api/me/ssh-keys", s.requireUser(s.handleAddSSHKey))
	mux.HandleFunc("DELETE /api/me/ssh-keys/{id}", s.requireUser(s.handleDeleteSSHKey))
	mux.HandleFunc("PUT /api/me/notifications", s.requireUser(s.handlePutMyWebhook))
	mux.HandleFunc("POST /api/me/notifications/test", s.requireUser(s.handleTestMyWebhook))
	mux.HandleFunc("GET /api/admin/users", s.requireAdmin(s.handleListUsers))
	mux.HandleFunc("PUT /api/admin/users/{id}", s.requireAdmin(s.handleUpdateUser))
	mux.HandleFunc("DELETE /api/admin/users/{id}", s.requireAdmin(s.handleDeleteUser))
	mux.HandleFunc("PUT /api/admin/settings/general", s.requireSuperadmin(s.handlePutGeneralSettings))
	mux.HandleFunc("PUT /api/admin/nodes/{id}/ingress", s.requireAdmin(s.handleNodeIngress))
	mux.HandleFunc("GET /api/admin/nodes", s.requireAdmin(s.handleListNodes))
	mux.HandleFunc("GET /api/nodes", s.requireUser(s.handleListVisibleNodes))
	mux.HandleFunc("POST /api/admin/nodes", s.requireAdmin(s.handleCreateNode))
	mux.HandleFunc("POST /api/admin/nodes/{id}/join-command", s.requireAdmin(s.handleNewJoinCommand))
	mux.HandleFunc("DELETE /api/admin/nodes/{id}", s.requireAdmin(s.handleDeleteNode))
	mux.HandleFunc("GET /api/nodes/ca", s.handleCACertificate)
	mux.HandleFunc("POST /api/nodes/join", s.handleJoinNode)
	mux.HandleFunc("GET /api/admin/settings/domain", s.requireSuperadmin(s.handleGetDomainSettings))
	mux.HandleFunc("PUT /api/admin/settings/domain", s.requireSuperadmin(s.handlePutDomainSettings))
	mux.HandleFunc("POST /api/admin/settings/domain/check", s.requireSuperadmin(s.handleCheckDomain))
	mux.HandleFunc("GET /api/admin/settings/github", s.requireAdmin(s.handleGetGithubSettings))
	mux.HandleFunc("POST /api/admin/settings/github/manifest", s.requireAdmin(s.handleGithubManifest))
	mux.HandleFunc("DELETE /api/admin/settings/github", s.requireAdmin(s.handleDeleteGithubSettings))
	mux.HandleFunc("GET /api/github/manifest/callback", s.requireAdmin(s.handleGithubManifestCallback))
	mux.HandleFunc("GET /api/github", s.requireUser(s.handleGithubAccount))
	mux.HandleFunc("DELETE /api/github", s.requireUser(s.handleGithubDisconnect))
	mux.HandleFunc("GET /api/github/repos", s.requireUser(s.handleGithubRepos))
	mux.HandleFunc("GET /api/github/connect", s.requireUser(s.handleGithubConnect))
	mux.HandleFunc("GET /api/github/callback", s.requireUser(s.handleGithubCallback))
	mux.HandleFunc("POST /api/github/webhook", s.handleGithubWebhook)
	mux.HandleFunc("GET /api/stacks", s.requireUser(s.handleListStacks))
	mux.HandleFunc("POST /api/stacks", s.requireUser(s.handleCreateStack))
	mux.HandleFunc("POST /api/stacks/validate", s.requireUser(s.handleValidateStack))
	mux.HandleFunc("POST /api/stacks/adapt-ports", s.requireUser(s.handleAdaptStackPorts))
	mux.HandleFunc("GET /api/stacks/{id}", s.requireUser(s.handleGetStack))
	mux.HandleFunc("PUT /api/stacks/{id}", s.requireUser(s.handleUpdateStack))
	mux.HandleFunc("PUT /api/stacks/{id}/logo", s.requireUser(s.handlePutStackLogo))
	mux.HandleFunc("PUT /api/stacks/{id}/services/{service}/memory", s.requireUser(s.handleStackServiceMemory))
	mux.HandleFunc("GET /api/stacks/{id}/logo", s.requireUser(s.handleGetStackLogo))
	mux.HandleFunc("POST /api/stacks/{id}/{action}", s.requireUser(s.handleStackAction))
	mux.HandleFunc("DELETE /api/stacks/{id}", s.requireUser(s.handleDeleteStack))
	mux.HandleFunc("GET /api/stacks/{id}/env", s.requireUser(s.handleRevealStackEnv))
	mux.HandleFunc("GET /api/stacks/{id}/members", s.requireUser(s.handleListStackMembers))
	mux.HandleFunc("PUT /api/stacks/{id}/members/{user}", s.requireUser(s.handleSetStackMember))
	mux.HandleFunc("DELETE /api/stacks/{id}/members/{user}", s.requireUser(s.handleRemoveStackMember))
	mux.HandleFunc("POST /api/stacks/{id}/transfer", s.requireUser(s.handleTransferStack))
	mux.HandleFunc("GET /api/apps/{id}/backups", s.requireUser(s.handleAppVolumes))
	mux.HandleFunc("PUT /api/apps/{id}/backups/{volume}", s.requireUser(s.handlePutBackupPolicy))
	mux.HandleFunc("DELETE /api/apps/{id}/backups/{volume}", s.requireUser(s.handleDeleteBackupPolicy))
	mux.HandleFunc("POST /api/apps/{id}/backups/{volume}/run", s.requireUser(s.handleRunBackup))
	mux.HandleFunc("GET /api/apps/{id}/backups/{volume}/snapshots", s.requireUser(s.handleListSnapshots))
	mux.HandleFunc("POST /api/apps/{id}/backups/{volume}/restore", s.requireUser(s.handleRestoreBackup))
	mux.HandleFunc("POST /api/apps/{id}/backups/{volume}/restores/{restore}/use", s.requireUser(s.handleUseRestore))
	mux.HandleFunc("PUT /api/stacks/{id}/backups/{volume}", s.requireUser(s.handlePutBackupPolicy))
	mux.HandleFunc("DELETE /api/stacks/{id}/backups/{volume}", s.requireUser(s.handleDeleteBackupPolicy))
	mux.HandleFunc("POST /api/stacks/{id}/backups/{volume}/run", s.requireUser(s.handleRunBackup))
	mux.HandleFunc("GET /api/stacks/{id}/backups/{volume}/snapshots", s.requireUser(s.handleListSnapshots))
	mux.HandleFunc("POST /api/stacks/{id}/backups/{volume}/restore", s.requireUser(s.handleRestoreBackup))
	mux.HandleFunc("POST /api/stacks/{id}/backups/{volume}/restores/{restore}/use", s.requireUser(s.handleUseRestore))
	mux.HandleFunc("GET /api/admin/settings/backups", s.requireAdmin(s.handleGetBackupSettings))
	mux.HandleFunc("PUT /api/admin/settings/backups", s.requireAdmin(s.handlePutBackupSettings))
	mux.HandleFunc("POST /api/admin/settings/backups/test", s.requireAdmin(s.handleTestBackupSettings))
	mux.HandleFunc("GET /api/admin/settings/login", s.requireSuperadmin(s.handleGetLoginSettings))
	mux.HandleFunc("PUT /api/admin/settings/login", s.requireSuperadmin(s.handlePutLoginSettings))
	mux.Handle("/", spaHandler(webFS))
	return s.tunnelIngress(s.realClient(withLang(requireJSONForWrites(mux))))
}

// spaHandler serves static files and falls back to index.html so client-side routes work.
func spaHandler(webFS fs.FS) http.Handler {
	files := http.FileServerFS(webFS)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path != "" {
			if _, err := fs.Stat(webFS, path); err == nil {
				files.ServeHTTP(w, r)
				return
			}
		}
		index, err := fs.ReadFile(webFS, "index.html")
		if err != nil {
			http.Error(w, "web UI not built: run `make web`", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(index)
	})
}
