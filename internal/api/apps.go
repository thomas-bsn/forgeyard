package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/thomas-bsn/forgeyard/internal/agentpb"
	"github.com/thomas-bsn/forgeyard/internal/dns"
	"github.com/thomas-bsn/forgeyard/internal/nodes"
	"github.com/thomas-bsn/forgeyard/internal/store/db"
)

const settingAppEnvLabel = "app_env"

var (
	appNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)
	envKeyPattern  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

const (
	kindWeb     = "web"
	kindSandbox = "sandbox" // a Linux box reached over SSH, without a web address

	defaultSandboxImage = "debian:bookworm"
)

// appInput is what users set when creating or editing an app.
type appInput struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"` // at creation: web (default) or sandbox
	Image string `json:"image"`
	// Dockerfile, when set, is built on the node instead of pulling Image, which Forgeyard then names.
	Dockerfile string `json:"dockerfile"`
	// GitHub, when set, is the repository the node builds the image from.
	GitHub *githubSource     `json:"github,omitempty"`
	Port   int               `json:"port"`
	Env    map[string]string `json:"env"`
	// KeepEnv names the variables of the app left as they are: their values are never sent back to the form.
	KeepEnv  []string `json:"keepEnv"`
	MemoryMB int      `json:"memoryMb"`
	// CPUReservation is the CPU kept for it on its node, in cores; 0 for none.
	CPUReservation float64 `json:"cpuReservation,omitempty"`
	NodeID         int64   `json:"nodeId"` // at creation: where it runs, 0 for the recommended node
	// Volumes are the paths of the container kept across redeployments.
	Volumes []string `json:"volumes"`
	// GPU: the GPUs of its node the app may use; none without it.
	GPU *gpuRequest `json:"gpu,omitempty"`
	// User is who the container runs as, uid or uid:gid; empty for the image's own.
	User string `json:"user,omitempty"`
}

func (in *appInput) validate(creating bool) string {
	in.Name = strings.ToLower(strings.TrimSpace(in.Name))
	in.Image = strings.TrimSpace(in.Image)
	switch in.Kind {
	case "":
		in.Kind = kindWeb
	case kindWeb, kindSandbox:
	default:
		return "type d'app inconnu : web ou sandbox"
	}
	if in.Kind == kindSandbox {
		// A sandbox serves nothing: it has no port, and starts from a plain Linux image by default.
		in.Port = 0
		if in.Image == "" && strings.TrimSpace(in.Dockerfile) == "" {
			in.Image = defaultSandboxImage
		}
	}
	if creating && !appNamePattern.MatchString(in.Name) {
		return "nom : 1 à 32 caractères parmi a-z, 0-9 et -, sans tiret au début ni à la fin (il devient le sous-domaine)"
	}
	in.Dockerfile = strings.TrimSpace(strings.ReplaceAll(in.Dockerfile, "\r\n", "\n"))
	if in.GitHub != nil {
		if msg := in.GitHub.validate(); msg != "" {
			return msg
		}
		in.Image, in.Dockerfile = "", ""
	} else if in.Dockerfile != "" {
		if len(in.Dockerfile) > 64<<10 {
			return "Dockerfile trop long : 64 Ko au maximum"
		}
		if dockerfileBase(in.Dockerfile) == "" {
			return "Dockerfile invalide : il doit partir d'une image, avec une ligne FROM"
		}
		in.Image = ""
	} else if in.Image == "" || len(in.Image) > 255 || strings.ContainsAny(in.Image, " \t\n") {
		return "image invalide : par exemple nginx:latest ou ghcr.io/moi/mon-app:main"
	}
	if in.Kind == kindWeb && (in.Port < 1 || in.Port > 65535) {
		return "port invalide : le port sur lequel l'app écoute dans son conteneur, par exemple 80 ou 3000"
	}
	if in.MemoryMB == 0 {
		in.MemoryMB = 512
	}
	if in.MemoryMB < 64 || in.MemoryMB > 16384 {
		return "mémoire : entre 64 et 16384 Mo"
	}
	if _, ok := cpuMillis(in.CPUReservation); !ok {
		return "CPU réservé : entre 0.01 et 256 cœurs, ou rien"
	}
	if len(in.Volumes) > 10 {
		return "10 volumes au maximum"
	}
	seen := map[string]bool{}
	for i, v := range in.Volumes {
		v = strings.TrimSpace(v)
		clean := path.Clean(v)
		switch {
		case !strings.HasPrefix(v, "/") || len(v) > 200 || strings.ContainsAny(v, ":,\n"):
			return "volume invalide : un chemin absolu du conteneur, par exemple /var/lib/postgresql/data"
		case clean == "/" || clean == "/proc" || clean == "/sys" || clean == "/dev" || strings.HasPrefix(clean, "/proc/") || strings.HasPrefix(clean, "/sys/") || strings.HasPrefix(clean, "/dev/"):
			return "volume impossible sur " + clean + " : choisissez le dossier des données de l'app"
		case seen[clean]:
			return "volume en double : " + clean
		}
		seen[clean] = true
		in.Volumes[i] = clean
	}
	if in.Volumes == nil {
		in.Volumes = []string{}
	}
	if in.GPU != nil {
		if msg := in.GPU.validate(); msg != "" {
			return msg
		}
	}
	if in.User = strings.TrimSpace(in.User); !validAppUser(in.User) {
		return "utilisateur invalide : un uid ou uid:gid numérique, par exemple 1000 ou 1000:1000"
	}
	if len(in.Env) > 100 {
		return "100 variables d'environnement au maximum"
	}
	for k, v := range in.Env {
		if !envKeyPattern.MatchString(k) {
			return "nom de variable invalide : " + k
		}
		if len(v) > 4096 {
			return "valeur trop longue pour la variable " + k
		}
	}
	return ""
}

// dockerfileBase is the image a Dockerfile starts from, its first FROM, or "" without one.
func dockerfileBase(dockerfile string) string {
	for _, line := range strings.Split(dockerfile, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || !strings.EqualFold(f[0], "FROM") {
			continue
		}
		f = f[1:]
		for len(f) > 1 && strings.HasPrefix(f[0], "--") {
			f = f[1:] // --platform=…
		}
		return f[0]
	}
	return ""
}

// builtImage is the tag of an app's image built from its Dockerfile: a new Dockerfile gives a new tag,
// so the node rolls out the new version next to the running one.
func builtImage(name, dockerfile string) string {
	sum := sha256.Sum256([]byte(dockerfile))
	return "forgeyard/" + name + ":" + hex.EncodeToString(sum[:6])
}

// reservedNames cannot be app names: they would clash with Forgeyard's own address or common hosts.
func (s *Server) reservedNames(ctx context.Context, r *http.Request, c dnsConfig) map[string]bool {
	reserved := map[string]bool{"www": true, "forgeyard": true, "mail": true}
	if base, err := s.publicURL(ctx, r); err == nil {
		if u, err := url.Parse(base); err == nil && c.Domain != "" {
			if label, ok := strings.CutSuffix(u.Hostname(), "."+c.Domain); ok && !strings.Contains(label, ".") {
				reserved[label] = true
			}
		}
	}
	return reserved
}

// webHost is the domain an app is served at: none for a sandbox, reached over SSH, nor for a service of a
// stack that only the stack reaches.
func webHost(c dnsConfig, a db.App) string {
	if a.Kind != kindWeb {
		return ""
	}
	return appHostname(c, a.Name)
}

func appHostname(c dnsConfig, name string) string {
	if c.Mode == "none" || c.Domain == "" {
		return ""
	}
	return name + "." + c.Domain
}

// nodeIP is where a node's app domains point: Forgeyard's machine for a relayed node, else its own public
// IP, or the instance-wide one.
func nodeIP(node db.Node, c dnsConfig) string {
	if node.Relayed != 0 {
		return c.FrontIP
	}
	if node.PublicIp != "" {
		return node.PublicIp
	}
	return c.PublicIP
}

func (s *Server) sealEnv(env map[string]string) (string, error) {
	if len(env) == 0 {
		return "", nil
	}
	raw, _ := json.Marshal(env)
	return s.secrets.Encrypt(string(raw), settingAppEnvLabel)
}

func (s *Server) openEnv(sealed string) (map[string]string, error) {
	env := map[string]string{}
	if sealed == "" {
		return env, nil
	}
	plain, err := s.secrets.Decrypt(sealed, settingAppEnvLabel)
	if err != nil {
		return nil, err
	}
	return env, json.Unmarshal([]byte(plain), &env)
}

// desiredState is what must run on a node: sent to its agent on connect and after every change.
func (s *Server) desiredState(ctx context.Context, nodeID int64) (*agentpb.DesiredState, error) {
	node, err := s.store.GetNode(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	c, err := s.loadDNSConfig(ctx)
	if err != nil {
		return nil, err
	}
	apps, err := s.store.ListAppsForNode(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	stacks, err := s.stackSpecs(ctx, apps)
	if err != nil {
		return nil, err
	}
	d := &agentpb.DesiredState{Ingress: &agentpb.Ingress{Mode: node.IngressMode, HttpPort: int32(node.IngressHttpPort)}}
	if node.Relayed == relayTunnel {
		d.Ingress.Mode = "tunnel"
	}
	for _, a := range apps {
		env, err := s.openEnv(a.EnvSealed)
		if err != nil {
			return nil, fmt.Errorf("app %s: %w", a.Name, err)
		}
		binds := appBinds(a)
		running := a.Running != 0
		if len(binds) > 0 {
			live, online := s.nodes.Live(nodeID)
			if !online || !live.BindMounts || a.BindAuthorized == 0 {
				running = false
			}
		}
		overrides := appOverrides(a)[nodeID]
		if s.agentIgnoresUser(nodeID, a.RunUser) || (len(overrides) > 0 && s.checkAppBackups(nodeID) != nil) {
			running = false
		}
		if a.Github != "" && s.agentIgnoresGithub(nodeID) {
			running = false
		}
		source, err := s.githubSpec(ctx, a, nodeID, running)
		if err != nil {
			return nil, err
		}
		image, built := runImage(a)
		d.Apps = append(d.Apps, &agentpb.AppSpec{
			Id: a.ID, Name: a.Name, Image: image, BuiltImage: built, Port: int32(a.Port), Env: env,
			Hostname: webHost(c, a), Running: running, BindMounts: binds, BindAuthorized: a.BindAuthorized != 0, ProtectedHostPaths: s.protectedBindPaths(node),
			MemoryBytes: a.MemoryMb << 20, Generation: a.Generation, Leaving: a.MovingFrom == nodeID,
			Dockerfile: a.Dockerfile, Sandbox: a.Kind == kindSandbox, Volumes: appVolumes(a), Stack: stacks[a.ID], Gpu: appGpu(a).spec(),
			CpuMillis: a.CpuMillis, User: a.RunUser, Github: source, VolumeOverrides: overrides,
		})
	}
	if node.IsLocal != 0 {
		if d.Relays, err = s.relays(ctx, node, c); err != nil {
			return nil, err
		}
	}
	return d, nil
}

// relays lists the apps Forgeyard's own machine passes on to the relayed nodes: their visits reach it
// (their DNS points to it), and its Traefik sends them over the local network to the node's Traefik,
// which listens on its HTTP port, or to the server for a tunneled node.
func (s *Server) relays(ctx context.Context, front db.Node, c dnsConfig) ([]*agentpb.Relay, error) {
	if c.Mode == "none" {
		s.setTunneledHosts(nil)
		return nil, nil
	}
	nodeList, err := s.store.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	var out []*agentpb.Relay
	tunneled := map[string]int64{}
	for _, n := range nodeList {
		if n.ID == front.ID || n.Status != "active" || n.Relayed == 0 {
			continue
		}
		// A tunneled node's apps go to the server, which passes them on through the node's agent.
		target := s.tunnelTarget(front)
		if n.Relayed != relayTunnel {
			if n.LocalIp == "" {
				continue
			}
			target = "http://" + net.JoinHostPort(n.LocalIp, strconv.FormatInt(n.IngressHttpPort, 10))
		}
		apps, err := s.store.ListAppsByNode(ctx, n.ID)
		if err != nil {
			return nil, err
		}
		for _, a := range apps {
			if host := webHost(c, a); host != "" {
				out = append(out, &agentpb.Relay{Hostname: host, Target: target})
				if n.Relayed == relayTunnel {
					tunneled[host] = n.ID
				}
			}
		}
	}
	s.setTunneledHosts(tunneled)
	return out, nil
}

// push sends a node its desired state, and Forgeyard's own machine too, whose relays follow the apps of
// the other nodes.
func (s *Server) push(ctx context.Context, nodeID int64) {
	if err := s.nodes.Push(ctx, nodeID); err != nil {
		s.logger.Error("sending the desired state failed", "node_id", nodeID, "err", err)
	}
	s.pushRelays(ctx, nodeID)
}

// pushRelays sends Forgeyard's own machine its desired state again, after a change on another node.
func (s *Server) pushRelays(ctx context.Context, changedNodeID int64) {
	if local, err := s.store.GetLocalNode(ctx); err == nil && local.ID != changedNodeID {
		if err := s.nodes.Push(ctx, local.ID); err != nil {
			s.logger.Error("sending the desired state failed", "node_id", local.ID, "err", err)
		}
	}
}

// nodeChoice is a node an app can be created on, with what it has left.
type nodeChoice struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Cpus        int64  `json:"cpus"`
	MemoryBytes int64  `json:"memoryBytes"`
	FreeMemory  int64  `json:"freeMemoryBytes"`
	Apps        int64  `json:"apps"`
	Recommended bool   `json:"recommended"`
	nodeCapacity
}

// nodeChoices lists the online nodes, the recommended one first: the one with the most free memory, then
// the most CPUs, then the fewest apps. A Raspberry Pi next to a NAS gets the apps only when chosen.
func (s *Server) nodeChoices(ctx context.Context) ([]nodeChoice, error) {
	list, err := s.store.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	counts, err := s.store.CountAppsByNode(ctx)
	if err != nil {
		return nil, err
	}
	perNode := map[int64]int64{}
	for _, c := range counts {
		perNode[c.NodeID] = c.Count
	}
	var out []nodeChoice
	for _, n := range list {
		live, online := s.nodes.Live(n.ID)
		if !online || n.Status != "active" {
			continue
		}
		free := n.MemoryBytes
		if k := len(live.Metrics); k > 0 {
			free = max(0, n.MemoryBytes-int64(live.Metrics[k-1].GetMemoryUsedBytes()))
		}
		capacity, err := s.nodeCapacity(ctx, s.store.Queries, n)
		if err != nil {
			return nil, err
		}
		out = append(out, nodeChoice{ID: n.ID, Name: n.Name, Cpus: n.Cpus, MemoryBytes: n.MemoryBytes, FreeMemory: free, Apps: perNode[n.ID], nodeCapacity: capacity})
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.FreeMemory != b.FreeMemory {
			return a.FreeMemory > b.FreeMemory
		}
		if a.Cpus != b.Cpus {
			return a.Cpus > b.Cpus
		}
		return a.Apps < b.Apps
	})
	if len(out) > 0 {
		out[0].Recommended = true
	}
	return out, nil
}

// pickNode chooses where a new app runs: the chosen node if it is online, else the recommended one.
func (s *Server) pickNode(ctx context.Context, chosen int64) (db.Node, error) {
	choices, err := s.nodeChoices(ctx)
	if err != nil {
		return db.Node{}, err
	}
	if len(choices) == 0 {
		return db.Node{}, errNoNode
	}
	id := choices[0].ID
	if chosen != 0 {
		found := false
		for _, c := range choices {
			if c.ID == chosen {
				found = true
			}
		}
		if !found {
			return db.Node{}, errNodeUnavailable
		}
		id = chosen
	}
	return s.store.GetNode(ctx, id)
}

func (s *Server) handleNodeChoices(w http.ResponseWriter, r *http.Request) {
	choices, err := s.nodeChoices(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if choices == nil {
		choices = []nodeChoice{}
	}
	writeJSON(w, http.StatusOK, choices)
}

var (
	errNoNode          = errors.New("no online node")
	errNodeUnavailable = errors.New("chosen node offline or unknown")
)

// errSuspended is shown when an admin suspended the apps of the app's owner.
const errSuspended = "les apps de ce compte sont suspendues par un admin"

var errOwnerSuspended = errors.New(errSuspended)

// checkMayStart refuses to start the apps of a suspended account. It is called in the transaction that starts
// them: an admin may suspend the account while a request waits for the DNS or GitHub.
func checkMayStart(ctx context.Context, q *db.Queries, ownerID int64) error {
	owner, err := q.GetUserByID(ctx, ownerID)
	if err == nil && owner.AppsSuspended != 0 {
		return errOwnerSuspended
	}
	return err
}

func writeSuspended(w http.ResponseWriter, err error) bool {
	if !errors.Is(err, errOwnerSuspended) {
		return false
	}
	writeError(w, http.StatusForbidden, errSuspended)
	return true
}

// dnsProvider returns the configured DNS provider, or nil when records are not managed by Forgeyard.
func (s *Server) dnsProvider(c dnsConfig) (dns.Provider, error) {
	if c.Mode != "provider" {
		return nil, nil
	}
	return s.newDNSProvider(c.Provider, c.Creds)
}

func (s *Server) setAppRecord(ctx context.Context, c dnsConfig, p dns.Provider, name, ip string) error {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return fmt.Errorf("IP publique du node invalide (%q) : renseignez-la dans Nodes ou dans Réglages", ip)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return dns.SetAddress(ctx, p, c.Zone, name, addr)
}

type appResponse struct {
	ID             int64       `json:"id"`
	BindMounts     []bindMount `json:"bindMounts,omitempty"`
	BindAuthorized bool        `json:"bindAuthorized"`
	Name           string      `json:"name"`
	OwnerID        int64       `json:"ownerId"`
	OwnerName      string      `json:"ownerName"`
	NodeID         int64       `json:"nodeId"`
	NodeName       string      `json:"nodeName"`
	Image          string      `json:"image"`
	Port           int64       `json:"port"`
	MemoryMB       int64       `json:"memoryMb"`
	CPUReservation float64     `json:"cpuReservation,omitempty"` // in cores
	Running        bool        `json:"running"`
	URL            string      `json:"url,omitempty"`
	State          string      `json:"state"`
	Error          string      `json:"error,omitempty"`
	ExitCode       int32       `json:"exitCode,omitempty"`
	OOMKilled      bool        `json:"oomKilled,omitempty"`
	RestartCount   int32       `json:"restartCount,omitempty"`
	StartedAt      int64       `json:"startedAt,omitempty"`
	HostPort       int32       `json:"hostPort,omitempty"`
	CPUPercent     float64     `json:"cpuPercent,omitempty"` // in percent of one core: 250 is 2.5 cores busy
	CPUCores       float64     `json:"cpuCores,omitempty"`   // the node's cores, as its Docker sees them
	CPULimit       float64     `json:"cpuLimit,omitempty"`   // the container's CPU limit in cores, 0 without one
	MemoryUsed     uint64      `json:"memoryUsedBytes,omitempty"`
	Suspended      bool        `json:"suspended,omitempty"`
	Public         bool        `json:"public"`
	Logo           appLogo     `json:"logo"`
	CrashSuspended bool        `json:"crashSuspended,omitempty"`
	MovingFrom     int64       `json:"movingFrom,omitempty"`     // the node it leaves, while it moves
	ListeningPorts []int32     `json:"listeningPorts,omitempty"` // what it really listens on, while running
	UpdatedAt      int64       `json:"updatedAt"`
	EnvKeys        []string    `json:"envKeys,omitempty"`    // the names only: the values are shown by the reveal route
	Dockerfile     string      `json:"dockerfile,omitempty"` // with the env, for the app's owner
	Kind           string      `json:"kind"`                 // web, sandbox, or service and job in a stack
	Volumes        []appVolume `json:"volumes"`
	SSH            string      `json:"ssh,omitempty"`  // the command reaching it through the SSH gateway
	SFTP           string      `json:"sftp,omitempty"` // the same for SFTP
	GPU            *gpuRequest `json:"gpu,omitempty"`
	GPUNames       []string    `json:"gpuNames,omitempty"`   // the GPUs it may use, as its node names them
	User           string      `json:"user,omitempty"`       // who it was set to run as, uid or uid:gid
	RunAs          string      `json:"runAs,omitempty"`      // who its main process runs as, uid:gid, when it has host folders
	BindAccess     []bindRight `json:"bindAccess,omitempty"` // what it can do in them, once checked
	StackID        int64       `json:"stackId,omitempty"`
	Service        string      `json:"service,omitempty"`    // its name in its stack's compose file
	WaitingFor     string      `json:"waitingFor,omitempty"` // what a service of a stack waits for to start
	Role           string      `json:"role,omitempty"`       // the caller's role when it is given to them: viewer or contributor
	Via            string      `json:"via,omitempty"`        // "project" when an app has it from its project

	GitHub *githubSource `json:"github,omitempty"` // the repository it is built from, for who may change the app
}

// toAppResponse describes an app. localHost is the host Forgeyard is reached at, used as the address of its
// own machine when that node has no public IP set.
func (s *Server) toAppResponse(a db.App, ownerName string, ownerSuspended bool, nodeName string, c dnsConfig, node *db.Node, localHost string) appResponse {
	resp := appResponse{
		BindMounts: bindAPI(appBinds(a)), BindAuthorized: a.BindAuthorized != 0, ID: a.ID, Name: a.Name, OwnerID: a.OwnerID, OwnerName: ownerName, NodeID: a.NodeID, NodeName: nodeName,
		Image: a.Image, Port: a.Port, MemoryMB: a.MemoryMb, CPUReservation: float64(a.CpuMillis) / 1000, Running: a.Running != 0, UpdatedAt: a.UpdatedAt, StackID: a.StackID, Service: a.Service, User: a.RunUser,
		State: "pending", Suspended: ownerSuspended, Public: a.Public != 0, Logo: toAppLogo(a), CrashSuspended: a.CrashSuspended != 0, MovingFrom: a.MovingFrom,
	}
	if host := webHost(c, a); host != "" {
		resp.URL = "https://" + host
	}
	resp.Kind, resp.SSH, resp.SFTP = a.Kind, s.sshCommand(c, a.Name, localHost), s.sftpCommand(c, a.Name, localHost)
	if resp.GPU = appGpu(a); resp.GPU != nil && node != nil {
		for _, g := range gpusOf(*node).GPUs {
			if resp.GPU.All || slices.Contains(resp.GPU.IDs, g.ID) {
				resp.GPUNames = append(resp.GPUNames, g.Name)
			}
		}
	}
	sizes := s.appVolumeSizes(a)
	resp.Volumes = []appVolume{}
	if a.Kind == kindSandbox {
		resp.Volumes = append(resp.Volumes, appVolume{Path: "/root", SizeBytes: sizeOr(sizes, "/root"), Builtin: true})
	}
	for _, p := range appVolumes(a) {
		resp.Volumes = append(resp.Volumes, appVolume{Path: p, SizeBytes: sizeOr(sizes, p)})
	}
	if _, online := s.nodes.Live(a.NodeID); !online {
		resp.State = "node-offline"
	}
	if st, ok := s.nodes.AppStatus(a.ID); ok {
		if resp.State != "node-offline" {
			resp.State = st.Status.GetState()
		}
		resp.Error, resp.ExitCode, resp.OOMKilled = st.Status.GetError(), st.Status.GetExitCode(), st.Status.GetOomKilled()
		resp.RestartCount, resp.StartedAt = st.Status.GetRestartCount(), st.Status.GetStartedAt()
		resp.RunAs, resp.BindAccess = st.Status.GetRunAs(), bindAccessAPI(st.Status.GetBindAccess())
		resp.HostPort, resp.WaitingFor = st.Status.GetHostPort(), st.Status.GetWaitingFor()
		if resp.State == "running" {
			resp.CPUPercent, resp.MemoryUsed = st.Status.GetCpuPercent(), st.Status.GetMemoryUsedBytes()
			resp.CPUCores, resp.CPULimit = st.Status.GetCpuCores(), st.Status.GetCpuLimit()
			resp.ListeningPorts = st.Status.GetListeningPorts()
		}
		if resp.URL == "" && resp.HostPort > 0 && node != nil {
			host := nodeIP(*node, c)
			if host == "" && node.IsLocal != 0 {
				host = localHost
			}
			if host != "" {
				resp.URL = "http://" + net.JoinHostPort(host, strconv.Itoa(int(resp.HostPort)))
			}
		}
	}
	if len(appBinds(a)) > 0 {
		if live, online := s.nodes.Live(a.NodeID); online && !live.BindMounts {
			resp.State = "error"
			resp.Error = "l'agent doit être mis à jour pour appliquer les bind mounts approuvés"
		}
	}
	if len(appOverrides(a)[a.NodeID]) > 0 && s.checkAppBackups(a.NodeID) != nil {
		resp.State, resp.Error = "error", errOldBackupAgent
	}
	if s.agentIgnoresUser(a.NodeID, a.RunUser) {
		resp.State, resp.Error = "error", errAgentUser
	}
	if a.Github != "" && s.agentIgnoresGithub(a.NodeID) {
		resp.State, resp.Error = "error", errAgentGithub
	}
	return resp
}

// publicHost is the host name of Forgeyard's address.
func (s *Server) publicHost(ctx context.Context, r *http.Request) string {
	base, err := s.publicURL(ctx, r)
	if err != nil {
		return ""
	}
	u, err := url.Parse(base)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// syncApps brings every app in line with the current domain settings: their DNS records at the provider and
// the domains their nodes route. It runs after the domain settings change.
func (s *Server) syncApps(ctx context.Context) error {
	c, err := s.loadDNSConfig(ctx)
	if err != nil {
		return err
	}
	provider, err := s.dnsProvider(c)
	if err != nil {
		return err
	}
	nodeList, err := s.store.ListNodes(ctx)
	if err != nil {
		return err
	}
	var failed []string
	for _, node := range nodeList {
		apps, err := s.store.ListAppsByNode(ctx, node.ID)
		if err != nil {
			return err
		}
		for _, a := range apps {
			host := webHost(c, a)
			if provider != nil && host != "" {
				// A record Forgeyard did not create belongs to another site: leave it alone.
				if host != a.DnsName {
					taken, err := dns.Exists(ctx, provider, c.Zone, host)
					if err != nil {
						failed = append(failed, host+" ("+err.Error()+")")
						continue
					}
					if taken {
						failed = append(failed, host+" (existe déjà pour un autre site : renommez l'app)")
						if a.DnsName != "" {
							if err := s.store.SetAppDNSName(ctx, db.SetAppDNSNameParams{DnsName: "", ID: a.ID}); err != nil {
								return err
							}
						}
						continue
					}
				}
				if err := s.setAppRecord(ctx, c, provider, host, nodeIP(node, c)); err != nil {
					failed = append(failed, host+" ("+err.Error()+")")
					continue
				}
			} else {
				host = "" // records are not managed by Forgeyard
			}
			if host != a.DnsName {
				if err := s.store.SetAppDNSName(ctx, db.SetAppDNSNameParams{DnsName: host, ID: a.ID}); err != nil {
					return err
				}
			}
		}
		s.push(ctx, node.ID)
	}
	if len(failed) > 0 {
		return fmt.Errorf("enregistrements DNS non créés : %s", strings.Join(failed, ", "))
	}
	return nil
}

func (s *Server) handleListApps(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := currentUser(r)
	var rows []db.ListAppsRow
	var err error
	if isAdmin(user) {
		rows, err = s.store.ListApps(ctx)
	} else {
		var own []db.ListAppsByUserRow
		own, err = s.store.ListAppsByUser(ctx, user.ID)
		for _, o := range own {
			rows = append(rows, db.ListAppsRow(o))
		}
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	c, err := s.loadDNSConfig(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	nodeList, err := s.store.ListNodes(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	byID := map[int64]*db.Node{}
	for i := range nodeList {
		byID[nodeList[i].ID] = &nodeList[i]
	}
	memberships, err := s.memberships(ctx, user)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]appResponse, 0, len(rows))
	for _, row := range rows {
		resp := s.toAppResponse(row.App, row.OwnerName, row.OwnerSuspended != 0, row.NodeName, c, byID[row.App.NodeID], s.publicHost(ctx, r))
		resp.Role, resp.Via = memberships.of(appResource(row.App))
		out = append(out, resp)
	}
	writeJSON(w, http.StatusOK, out)
}

// appFromPath loads the app named in the path, if the current user may do the action on it.
func (s *Server) appFromPath(w http.ResponseWriter, r *http.Request, act action) (db.App, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "app introuvable")
		return db.App{}, false
	}
	a, err := s.store.GetApp(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "app introuvable")
		return db.App{}, false
	}
	if err != nil {
		s.internalError(w, r, err)
		return db.App{}, false
	}
	got, err := s.check(r.Context(), currentUser(r), appResource(a), act)
	if err != nil {
		s.internalError(w, r, err)
		return db.App{}, false
	}
	switch got {
	case accessHidden:
		writeError(w, http.StatusNotFound, "app introuvable")
		return db.App{}, false
	case accessForbidden:
		writeError(w, http.StatusForbidden, errRole)
		return db.App{}, false
	}
	return a, true
}

func (s *Server) writeApp(w http.ResponseWriter, r *http.Request, status int, a db.App, withEnv bool) {
	ctx := r.Context()
	c, err := s.loadDNSConfig(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	owner, err := s.store.GetUserByID(ctx, a.OwnerID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	node, err := s.store.GetNode(ctx, a.NodeID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	resp := s.toAppResponse(a, owner.DisplayName, owner.AppsSuspended != 0, node.Name, c, &node, s.publicHost(ctx, r))
	if withEnv {
		env, err := s.openEnv(a.EnvSealed)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		resp.EnvKeys = envKeys(env)
		resp.Dockerfile, resp.GitHub = a.Dockerfile, githubOf(a.Github)
	}
	writeJSON(w, status, resp)
}

func (s *Server) handleGetApp(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFromPath(w, r, actView)
	if !ok {
		return
	}
	// The Dockerfile and the variable names are for who may change them; a viewer reads the state.
	have, err := s.roleOn(r.Context(), currentUser(r), appResource(a))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.writeApp(w, r, http.StatusOK, a, have >= roleContributor)
}

func (s *Server) handleCreateApp(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var in appInput
	if !decodeJSON(w, r, &in) {
		return
	}
	if msg := in.validate(true); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if currentUser(r).AppsSuspended != 0 {
		writeError(w, http.StatusForbidden, errSuspended)
		return
	}
	c, err := s.loadDNSConfig(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if s.reservedNames(ctx, r, c)[in.Name] {
		writeError(w, http.StatusConflict, "ce nom est réservé, choisissez-en un autre")
		return
	}
	if taken, err := s.store.NameTaken(ctx, in.Name); err != nil {
		s.internalError(w, r, err)
		return
	} else if taken != 0 {
		writeError(w, http.StatusConflict, "une app ou un projet porte déjà ce nom")
		return
	}
	// A name already in the DNS zone belongs to another site: its record must not be overwritten.
	if p, err := s.dnsProvider(c); err == nil && p != nil && in.Kind == kindWeb {
		dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		taken, err := dns.Exists(dctx, p, c.Zone, appHostname(c, in.Name))
		cancel()
		if err != nil {
			writeError(w, http.StatusBadGateway, "vérification du DNS : "+err.Error())
			return
		}
		if taken {
			writeError(w, http.StatusConflict, appHostname(c, in.Name)+" existe déjà dans votre DNS (un autre site l'utilise) : choisissez un autre nom")
			return
		}
	}
	// Only admins pick the node; users' apps go to the recommended one.
	if in.NodeID != 0 && !isAdmin(currentUser(r)) {
		writeError(w, http.StatusForbidden, "seul un admin choisit la machine d'une app")
		return
	}
	candidates, err := s.candidateNodes(ctx, in.NodeID, in.GPU)
	if writeGpuError(w, err) {
		return
	}
	if errors.Is(err, errNoNode) {
		writeError(w, http.StatusServiceUnavailable, "aucun node en ligne pour accueillir l'app")
		return
	}
	if errors.Is(err, errNodeUnavailable) {
		writeError(w, http.StatusConflict, "cette machine n'est pas en ligne : choisissez-en une autre")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	candidates = slices.DeleteFunc(candidates, func(n db.Node) bool { return s.agentIgnoresUser(n.ID, in.User) })
	if len(candidates) == 0 {
		writeError(w, http.StatusConflict, errAgentUser)
		return
	}
	if in.GitHub != nil {
		candidates = slices.DeleteFunc(candidates, func(n db.Node) bool { return s.agentIgnoresGithub(n.ID) })
		if len(candidates) == 0 {
			writeError(w, http.StatusConflict, errAgentGithub)
			return
		}
		if in.GitHub, err = s.chooseGithub(ctx, currentUser(r).ID, *in.GitHub); err != nil {
			if !writeGithubError(w, err) {
				s.internalError(w, r, err)
			}
			return
		}
		in.Image = in.GitHub.image(in.Name)
	}
	sealed, err := s.sealEnv(in.Env)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if in.Dockerfile != "" {
		in.Image = builtImage(in.Name, in.Dockerfile)
	}
	now := time.Now().Unix()
	cpu, _ := cpuMillis(in.CPUReservation)
	var node db.Node
	var app db.App
	err = s.store.InTx(ctx, func(q *db.Queries) error {
		err := checkMayStart(ctx, q, currentUser(r).ID)
		if err != nil {
			return err
		}
		if node, err = s.placeOn(ctx, q, candidates, reservation{int64(in.MemoryMB), cpu}); err != nil {
			return err
		}
		app, err = q.CreateApp(ctx, db.CreateAppParams{
			Name: in.Name, OwnerID: currentUser(r).ID, NodeID: node.ID, Kind: in.Kind, Image: in.Image, Dockerfile: in.Dockerfile, Github: sealGithub(in.GitHub), Port: int64(in.Port),
			Volumes: string(must(json.Marshal(in.Volumes))), Gpu: sealGpu(in.GPU), RunUser: in.User,
			EnvSealed: sealed, MemoryMb: int64(in.MemoryMB), CpuMillis: cpu, DeployedBy: deployer(r), CreatedAt: now, UpdatedAt: now,
		})
		return err
	})
	if writeSuspended(w, err) || writeCapacityError(w, err) {
		return
	}
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		writeError(w, http.StatusConflict, "une app porte déjà ce nom")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}

	// The DNS record comes before the deployment, so the domain resolves by the time the container is up.
	// A sandbox has no domain.
	if p, err := s.dnsProvider(c); err != nil && in.Kind == kindWeb {
		s.failCreate(w, r, app, "DNS : "+err.Error())
		return
	} else if p != nil && in.Kind == kindWeb {
		host := appHostname(c, app.Name)
		if err := s.setAppRecord(ctx, c, p, host, nodeIP(node, c)); err != nil {
			s.failCreate(w, r, app, "création de l'enregistrement DNS "+host+" : "+err.Error())
			return
		}
		if err := s.store.SetAppDNSName(ctx, db.SetAppDNSNameParams{DnsName: host, ID: app.ID}); err != nil {
			s.internalError(w, r, err)
			return
		}
		s.appEvent(app.ID, eventInfo, "DNS créé : "+host)
	}

	s.appEventBy(app.ID, currentUser(r).ID, eventInfo, "Créée par "+currentUser(r).DisplayName+" sur le node "+node.Name)
	s.logger.Info("app created", "app", app.Name, "image", app.Image, "node", node.Name, "by", currentUser(r).DisplayName)
	s.githubDeploying(app)
	s.push(ctx, node.ID)
	s.writeApp(w, r, http.StatusCreated, app, true)
}

func (s *Server) failCreate(w http.ResponseWriter, r *http.Request, app db.App, msg string) {
	if err := s.store.DeleteApp(r.Context(), app.ID); err != nil {
		s.logger.Error("rolling back app creation failed", "app", app.Name, "err", err)
	}
	writeError(w, http.StatusBadGateway, msg)
}

func (s *Server) handleUpdateApp(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFromPath(w, r, actUpdate)
	if !ok {
		return
	}
	if a.StackID != 0 {
		writeError(w, http.StatusConflict, errStackApp)
		return
	}
	var in appInput
	if !decodeJSON(w, r, &in) {
		return
	}
	in.Kind = a.Kind // set at creation
	oldEnv, err := s.openEnv(a.EnvSealed)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	var msg string
	if in.Env, msg = keepEnv(in.Env, in.KeepEnv, oldEnv); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	s.deployConfig(w, r, a, in, nil)
}

// deployConfig checks a configuration and deploys it to an app: the one of its form, or the one of a
// previous version, which then runs its exact image and starts the app if it was stopped.
func (s *Server) deployConfig(w http.ResponseWriter, r *http.Request, a db.App, in appInput, version *db.AppVersion) {
	// GPUs, like host folders and nodes, are not for a contributor to hand themselves; nor is the user of an
	// app with host folders, which decides what it can do there.
	if sealGpu(in.GPU) != sealGpu(appGpu(a)) || (in.User != a.RunUser && len(appBinds(a)) > 0) {
		isOwner, err := s.can(r.Context(), currentUser(r), appResource(a), actGrantHost)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		if !isOwner {
			writeError(w, http.StatusForbidden, errRole)
			return
		}
	}
	if msg := in.validate(false); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if in.User != a.RunUser && s.agentIgnoresUser(a.NodeID, in.User) {
		writeError(w, http.StatusConflict, errAgentUser)
		return
	}
	for _, target := range in.Volumes {
		for _, m := range appBinds(a) {
			if target == m.GetTarget() || strings.HasPrefix(target, m.GetTarget()+"/") || strings.HasPrefix(m.GetTarget(), target+"/") {
				writeError(w, http.StatusConflict, "ce volume chevauche un bind mount approuvé")
				return
			}
		}
	}
	if in.NodeID != 0 && in.NodeID != a.NodeID && len(appBinds(a)) > 0 {
		writeError(w, http.StatusConflict, "le changement de node nécessite une nouvelle approbation")
		return
	}
	if in.GPU != nil {
		node, err := s.store.GetNode(r.Context(), a.NodeID)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		if writeGpuError(w, checkGpuNode(node, in.GPU)) {
			return
		}
	}
	// Editing the rest keeps the commit; another repository or branch starts from its head, for someone who
	// can read it. The one of a previous version was checked back then.
	keepGithub := version == nil && in.GitHub.same(githubOf(a.Github))
	if keepGithub && errors.Is(s.checkGithubProver(r.Context(), a, *githubOf(a.Github)), errGithubProver) {
		// Choosing the same repository again, by a new owner who can read it, takes it over.
		if allowed, err := s.can(r.Context(), currentUser(r), appResource(a), actGithub); err == nil && allowed {
			_, err = s.chooseGithub(r.Context(), currentUser(r).ID, *in.GitHub)
			keepGithub = err != nil
		}
	}
	if in.GitHub != nil && !keepGithub {
		if s.agentIgnoresGithub(a.NodeID) {
			writeError(w, http.StatusConflict, errAgentGithub)
			return
		}
		if version == nil {
			allowed, err := s.can(r.Context(), currentUser(r), appResource(a), actGithub)
			if err == nil && !allowed {
				writeError(w, http.StatusForbidden, errRole)
				return
			}
			if err == nil {
				in.GitHub, err = s.chooseGithub(r.Context(), currentUser(r).ID, *in.GitHub)
			}
			if err != nil {
				if !writeGithubError(w, err) {
					s.internalError(w, r, err)
				}
				return
			}
		}
		in.Image = in.GitHub.image(a.Name)
	}
	sealed, err := s.sealEnv(in.Env)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if in.Dockerfile != "" {
		in.Image = builtImage(a.Name, in.Dockerfile)
	}
	cpu, _ := cpuMillis(in.CPUReservation)
	err = s.store.InTx(r.Context(), func(q *db.Queries) error {
		current, err := q.GetApp(r.Context(), a.ID)
		if err != nil {
			return err
		}
		if err := s.checkGrowth(r.Context(), q, appReservation(current), reservation{int64(in.MemoryMB), cpu}, current.NodeID, current.MovingFrom); err != nil {
			return err
		}
		if keepGithub {
			// The commit is the one of now: a push may have come since.
			now := githubOf(current.Github)
			if !in.GitHub.same(now) {
				return errAppChanged
			}
			in.GitHub, in.Image = now, current.Image
		}
		pinned := ""
		if version != nil {
			pinned = version.ImageDigest
		} else if in.Image == current.Image && in.Dockerfile == current.Dockerfile {
			pinned = current.PinnedImage // still the version it went back to
		}
		a, err = q.UpdateAppConfig(r.Context(), db.UpdateAppConfigParams{
			Volumes: string(must(json.Marshal(in.Volumes))), Gpu: sealGpu(in.GPU), RunUser: in.User, Image: in.Image, Dockerfile: in.Dockerfile, Github: sealGithub(in.GitHub), Port: int64(in.Port), EnvSealed: sealed, MemoryMb: int64(in.MemoryMB),
			CpuMillis: cpu, PinnedImage: pinned, DeployedBy: deployer(r), UpdatedAt: time.Now().Unix(), ID: a.ID,
		})
		if err == nil && version != nil {
			a, err = startRestored(r.Context(), q, a)
		}
		return err
	})
	if errors.Is(err, errBindRevoked) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if writeSuspended(w, err) || writeCapacityError(w, err) || writeGithubError(w, err) {
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if version != nil {
		s.versionRestored(w, r, a)
		return
	}
	source := a.Image
	if a.Dockerfile != "" {
		source = "Dockerfile"
	}
	if in.GitHub != nil {
		source = in.GitHub.at()
	}
	s.appEventBy(a.ID, currentUser(r).ID, eventInfo, "Configuration modifiée par "+currentUser(r).DisplayName+" : "+source)
	s.logger.Info("app updated", "app", a.Name, "image", a.Image, "by", currentUser(r).DisplayName)
	if a.Running != 0 {
		s.githubDeploying(a)
	}
	s.push(r.Context(), a.NodeID)
	s.writeApp(w, r, http.StatusOK, a, true)
}

// handleAppAction starts, stops or redeploys an app. Starting and redeploying create a fresh container
// (and pull the image again), which also gets a crashed app going.
func (s *Server) handleAppAction(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFromPath(w, r, actDeploy)
	if !ok {
		return
	}
	params := db.SetAppRunningParams{UpdatedAt: time.Now().Unix(), ID: a.ID}
	action := r.PathValue("action")
	if action == "start" || action == "redeploy" {
		if len(appBinds(a)) > 0 && a.BindAuthorized == 0 {
			writeError(w, http.StatusConflict, errBindRevoked.Error())
			return
		}
		owner, err := s.store.GetUserByID(r.Context(), a.OwnerID)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		if owner.AppsSuspended != 0 {
			writeError(w, http.StatusForbidden, errSuspended)
			return
		}
	}
	switch action {
	case "start", "redeploy":
		params.Running, params.Generation = 1, 1
	case "stop":
		params.Running, params.Generation = 0, 0
	default:
		writeError(w, http.StatusNotFound, "action inconnue")
		return
	}
	var head *githubSource // redeploying an app from GitHub takes its branch's latest commit
	if src := githubOf(a.Github); src != nil && action == "redeploy" {
		var err error
		if head, err = s.githubAppHead(r.Context(), a, *src); err != nil {
			if !writeGithubError(w, err) {
				s.internalError(w, r, err)
			}
			return
		}
	}
	err := s.store.InTx(r.Context(), func(q *db.Queries) error {
		if head != nil {
			if err := useGithubHead(r.Context(), q, a, head); err != nil {
				return err
			}
		}
		current, err := q.GetApp(r.Context(), a.ID)
		if err != nil {
			return err
		}
		if params.Running == 1 && len(appBinds(current)) > 0 && current.BindAuthorized == 0 {
			return errBindRevoked
		}
		if params.Running == 1 {
			if err := checkMayStart(r.Context(), q, current.OwnerID); err != nil {
				return err
			}
			pinned := current.PinnedImage
			if action == "redeploy" {
				pinned = "" // redeploying takes the latest image again
			}
			if err := q.SetAppDeployment(r.Context(), db.SetAppDeploymentParams{PinnedImage: pinned, DeployedBy: deployer(r), ID: a.ID}); err != nil {
				return err
			}
		}
		a, err = q.SetAppRunning(r.Context(), params)
		return err
	})
	if errors.Is(err, errBindRevoked) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if writeSuspended(w, err) || writeGithubError(w, err) {
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if params.Running == 1 {
		s.githubDeploying(a)
		// Starting again gives a crash-suspended app a fresh count.
		if err := s.store.ClearCrashSuspension(r.Context(), a.ID); err != nil {
			s.internalError(w, r, err)
			return
		}
		a.CrashSuspended = 0
		s.mu.Lock()
		delete(s.crashes, a.ID)
		s.mu.Unlock()
	}
	verb := map[string]string{"start": "Démarrée", "stop": "Arrêtée", "redeploy": "Redéployée"}[action]
	s.appEventBy(a.ID, currentUser(r).ID, eventInfo, verb+" par "+currentUser(r).DisplayName)
	s.logger.Info("app "+action, "app", a.Name, "by", currentUser(r).DisplayName)
	s.push(r.Context(), a.NodeID)
	s.writeApp(w, r, http.StatusOK, a, false)
}

func (s *Server) handleDeleteApp(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFromPath(w, r, actDelete)
	if !ok {
		return
	}
	if a.StackID != 0 {
		writeError(w, http.StatusConflict, "ce service appartient à un projet : retirez-le de son docker-compose.yml, ou supprimez le projet")
		return
	}
	if err := s.removeApp(r.Context(), a); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.logger.Info("app deleted", "app", a.Name, "by", currentUser(r).DisplayName)
	w.WriteHeader(http.StatusNoContent)
}

// removeApp deletes an app, the DNS record Forgeyard created for it, and then its container.
func (s *Server) removeApp(ctx context.Context, a db.App) error {
	s.removeAppRecord(ctx, a)
	if err := s.store.DeleteApp(ctx, a.ID); err != nil {
		return err
	}
	s.nodes.ForgetApp(a.ID)
	s.push(ctx, a.NodeID)
	if a.MovingFrom != 0 {
		s.push(ctx, a.MovingFrom) // it still ran there too
	}
	s.nodes.DropAppData(a.ID)
	return nil
}

// removeAppRecord deletes the DNS record Forgeyard created for an app, if any.
func (s *Server) removeAppRecord(ctx context.Context, a db.App) {
	if a.DnsName != "" {
		c, err := s.loadDNSConfig(ctx)
		if err == nil {
			var p dns.Provider
			if p, err = s.dnsProvider(c); err == nil && p != nil {
				dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
				err = dns.DeleteAddress(dctx, p, c.Zone, a.DnsName, netip.Addr{})
				cancel()
			}
		}
		// The app goes anyway: a leftover record is harmless and can be removed by hand.
		if err != nil {
			s.logger.Warn("deleting the app's DNS record failed", "app", a.Name, "record", a.DnsName, "err", err)
		}
	}
}

// appVolume is a path kept across redeployments, with its size (-1 when not measured yet).
type appVolume struct {
	Path      string `json:"path"`
	SizeBytes int64  `json:"sizeBytes"`
	Builtin   bool   `json:"builtin,omitempty"` // a sandbox's /root, not set in the form
}

func sizeOr(sizes map[string]int64, p string) int64 {
	if v, ok := sizes[p]; ok {
		return v
	}
	return -1
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// appVolumes are the paths an app keeps across redeployments.
func appVolumes(a db.App) []string {
	var out []string
	if json.Unmarshal([]byte(a.Volumes), &out) != nil || out == nil {
		return []string{}
	}
	return out
}

// appVolumeSizes are the sizes of an app's volumes on its node, by path, as last measured.
func (s *Server) appVolumeSizes(a db.App) map[string]int64 {
	out := map[string]int64{}
	if live, ok := s.nodes.Live(a.NodeID); ok && live.Topology != nil {
		for _, v := range live.Topology.GetVolumes() {
			// A path has several volumes once a backup was restored: the one in use counts.
			if v.GetAppId() == a.ID && v.GetName() == appDockerVolume(a, v.GetPath()) {
				out[v.GetPath()] = v.GetSizeBytes()
			}
		}
	}
	return out
}

// handleAppLogs streams an app's output as server-sent events, starting with the last lines.
func (s *Server) handleAppLogs(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFromPath(w, r, actLogs)
	if !ok {
		return
	}
	lines, err := s.nodes.Logs(r.Context(), a.NodeID, a.ID, "", logTail(r))
	s.streamLogs(w, r, lines, err)
}

func logTail(r *http.Request) int {
	tail, _ := strconv.Atoi(r.URL.Query().Get("tail"))
	if tail <= 0 || tail > 2000 {
		tail = 200
	}
	return tail
}

// streamLogs relays a container's log lines as server-sent events.
func (s *Server) streamLogs(w http.ResponseWriter, r *http.Request, lines <-chan *agentpb.LogLine, err error) {
	if errors.Is(err, nodes.ErrOffline) {
		writeError(w, http.StatusServiceUnavailable, "le node de ce conteneur est hors ligne")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	flusher, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if flusher != nil {
		flusher.Flush()
	}
	type event struct {
		Text   string `json:"text"`
		Stderr bool   `json:"stderr,omitempty"`
		End    bool   `json:"end,omitempty"`
	}
	lang := requestLang(r)
	for line := range lines {
		text := line.GetText()
		if line.GetEnd() {
			text = tr(lang, text) // why the stream ended, written by the agent in French
		}
		raw, _ := json.Marshal(event{Text: text, Stderr: line.GetStderr(), End: line.GetEnd()})
		fmt.Fprintf(w, "data: %s\n\n", raw)
		if flusher != nil {
			flusher.Flush()
		}
	}
}
