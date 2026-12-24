package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/thomas-bsn/forgeyard/internal/auth"
	"github.com/thomas-bsn/forgeyard/internal/nodes"
	"github.com/thomas-bsn/forgeyard/internal/store/db"
)

const joinTokenTTL = time.Hour

var nodeNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

type nodeMetrics struct {
	CPUPercent        float64 `json:"cpuPercent"`
	MemoryUsedBytes   uint64  `json:"memoryUsedBytes"`
	DiskUsedBytes     uint64  `json:"diskUsedBytes"`
	ContainersRunning int32   `json:"containersRunning"`
}

type nodeResponse struct {
	ID            int64        `json:"id"`
	Name          string       `json:"name"`
	State         string       `json:"state"` // pending, online or offline
	Hostname      string       `json:"hostname"`
	OS            string       `json:"os"`
	Arch          string       `json:"arch"`
	CPUs          int64        `json:"cpus"`
	MemoryBytes   int64        `json:"memoryBytes"`
	DiskBytes     int64        `json:"diskBytes"`
	DockerVersion string       `json:"dockerVersion"`
	AgentVersion  string       `json:"agentVersion"`
	LastSeenAt    int64        `json:"lastSeenAt,omitempty"`
	IsLocal       bool         `json:"isLocal"`
	PublicIP      string       `json:"publicIp"`
	LocalIP       string       `json:"localIp"`
	DockerError   string       `json:"dockerError,omitempty"`
	IngressMode   string       `json:"ingressMode"`
	IngressPort   int64        `json:"ingressHttpPort"`
	LAN           bool         `json:"lan"` // on Forgeyard's network
	Metrics       *nodeMetrics `json:"metrics,omitempty"`
	CPUHistory    []float64    `json:"cpuHistory,omitempty"`
	// The agent's version against the server's, and its updates.
	AgentOutdated bool     `json:"agentOutdated,omitempty"`
	SelfUpdate    bool     `json:"selfUpdate,omitempty"`
	Updating      bool     `json:"updating,omitempty"`
	UpdateStep    string   `json:"updateStep,omitempty"` // download, restart
	UpdateError   string   `json:"updateError,omitempty"`
	GPUs          nodeGpus `json:"gpus"` // what Docker gives containers, as the agent last found
	// Capacity is what its apps reserve and what they can, in the list of nodes.
	Capacity *nodeCapacity `json:"capacity,omitempty"`
}

// nodes.relayed: how Forgeyard's machine passes a relayed node its visits.
const (
	relayLAN    = 1 // over the local network, to its Traefik's port
	relayTunnel = 2 // through its agent's connection to the server: the node needs no inbound port
)

// ingressMode is how a node receives its apps' visits: traefik (directly, on 80/443), proxy (behind its
// own reverse proxy), relay (through Forgeyard's machine, over the local network) or tunnel (through
// Forgeyard's machine, then its agent).
func ingressMode(n db.Node) string {
	switch n.Relayed {
	case relayLAN:
		return "relay"
	case relayTunnel:
		return "tunnel"
	}
	return n.IngressMode
}

func (s *Server) toNodeResponse(n db.Node) nodeResponse {
	resp := nodeResponse{
		ID: n.ID, Name: n.Name, State: "pending", Hostname: n.Hostname, OS: n.Os, Arch: n.Arch, CPUs: n.Cpus,
		MemoryBytes: n.MemoryBytes, DiskBytes: n.DiskBytes, DockerVersion: n.DockerVersion,
		AgentVersion: n.AgentVersion, LastSeenAt: n.LastSeenAt.Int64,
		PublicIP: n.PublicIp, LocalIP: n.LocalIp, DockerError: n.DockerError, IngressMode: ingressMode(n), IngressPort: n.IngressHttpPort, IsLocal: n.IsLocal != 0, LAN: n.Lan != 0,
		GPUs: gpusOf(n),
	}
	if n.Status != "active" {
		return resp
	}
	resp.State = "offline"
	live, ok := s.nodes.Live(n.ID)
	if !ok {
		// Right after it was asked to update, an agent away is most likely restarting with its new version.
		s.mu.Lock()
		tried := s.agentUpdateTried[n.ID]
		s.mu.Unlock()
		if !tried.IsZero() && time.Since(tried) < 10*time.Minute {
			resp.Updating, resp.UpdateStep = true, "restart"
		}
		return resp
	}
	resp.State = "online"
	resp.AgentOutdated, resp.SelfUpdate = agentOutdated(live), live.SelfUpdate
	resp.Updating = !live.UpdatingSince.IsZero() && time.Since(live.UpdatingSince) < 10*time.Minute
	resp.UpdateError = updateErrorText(live.UpdateError)
	resp.UpdateStep = live.UpdateStep
	if len(live.Metrics) > 0 {
		m := live.Metrics[len(live.Metrics)-1]
		resp.Metrics = &nodeMetrics{
			CPUPercent: m.GetCpuPercent(), MemoryUsedBytes: m.GetMemoryUsedBytes(),
			DiskUsedBytes: m.GetDiskUsedBytes(), ContainersRunning: m.GetContainersRunning(),
		}
		resp.LastSeenAt = m.GetUnixTime()
	}
	for _, m := range live.Metrics {
		resp.CPUHistory = append(resp.CPUHistory, m.GetCpuPercent())
	}
	return resp
}

func (s *Server) handleListNodes(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListNodes(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]nodeResponse, len(list))
	for i, n := range list {
		out[i] = s.toNodeResponse(n)
		c, err := s.nodeCapacity(r.Context(), s.store.Queries, n)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		out[i].Capacity = &c
	}
	writeJSON(w, http.StatusOK, out)
}

// handleListVisibleNodes exposes operational facts to signed-in members without
// exposing network addresses, ingress settings, diagnostics, or management actions.
func (s *Server) handleListVisibleNodes(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListNodes(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	type visibleNode struct {
		ID            int64        `json:"id"`
		Name          string       `json:"name"`
		State         string       `json:"state"`
		OS            string       `json:"os"`
		Arch          string       `json:"arch"`
		CPUs          int64        `json:"cpus"`
		MemoryBytes   int64        `json:"memoryBytes"`
		DiskBytes     int64        `json:"diskBytes"`
		DockerVersion string       `json:"dockerVersion"`
		AgentVersion  string       `json:"agentVersion"`
		LastSeenAt    int64        `json:"lastSeenAt,omitempty"`
		Metrics       *nodeMetrics `json:"metrics,omitempty"`
	}
	out := make([]visibleNode, 0, len(list))
	for _, n := range list {
		full := s.toNodeResponse(n)
		out = append(out, visibleNode{ID: full.ID, Name: full.Name, State: full.State, OS: full.OS, Arch: full.Arch,
			CPUs: full.CPUs, MemoryBytes: full.MemoryBytes, DiskBytes: full.DiskBytes, DockerVersion: full.DockerVersion,
			AgentVersion: full.AgentVersion, LastSeenAt: full.LastSeenAt, Metrics: full.Metrics})
	}
	writeJSON(w, http.StatusOK, out)
}

type createNodeRequest struct {
	Name string `json:"name"`
	// Local enables Forgeyard's own machine: its agent joins by itself, no command to run.
	Local bool `json:"local"`
	// LAN: the machine is on the same network as Forgeyard's: its agent joins it by its local address.
	LAN bool `json:"lan"`
	// Ingress, PublicIP and HTTPPort set how it receives its visits, as in its Réseau window.
	Ingress  string `json:"ingressMode"`
	PublicIP string `json:"publicIp"`
	HTTPPort int    `json:"ingressHttpPort"`
}

type joinCommandResponse struct {
	Node nodeResponse `json:"node"`
	// Command joins with the agent binary.
	Command string `json:"command"`
	// DockerCommand runs the agent as a container on another machine.
	DockerCommand string `json:"dockerCommand"`
	ExpiresAt     int64  `json:"expiresAt"`
	AgentServer   string `json:"agentServer"`
}

func (s *Server) handleCreateNode(w http.ResponseWriter, r *http.Request) {
	var body createNodeRequest
	if !decodeJSON(w, r, &body) {
		return
	}
	name := strings.ToLower(strings.TrimSpace(body.Name))
	if !nodeNamePattern.MatchString(name) {
		writeError(w, http.StatusBadRequest, "nom : 1 à 32 caractères parmi a-z, 0-9 et -, sans tiret au début")
		return
	}
	if body.Local {
		if !s.localNodeSupported() {
			writeError(w, http.StatusBadRequest, "cette installation ne contient pas d'agent local (Forgeyard ne tourne pas avec docker compose)")
			return
		}
		if exists, err := s.store.HasLocalNode(r.Context()); err != nil {
			s.internalError(w, r, err)
			return
		} else if exists != 0 {
			writeError(w, http.StatusConflict, "cette machine est déjà un node")
			return
		}
	}
	node, token, expires, err := s.newNode(r.Context(), s.store.Queries, name, body.Local)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		writeError(w, http.StatusConflict, "un node porte déjà ce nom")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if body.LAN || body.Local {
		if err := s.store.SetNodeLAN(r.Context(), db.SetNodeLANParams{Lan: 1, ID: node.ID}); err != nil {
			s.internalError(w, r, err)
			return
		}
		node.Lan = 1
	}
	if body.Ingress != "" {
		updated, status, msg, err := s.setIngress(r.Context(), node, nodeIngressRequest{PublicIP: body.PublicIP, Mode: body.Ingress, HTTPPort: body.HTTPPort}, currentUser(r).DisplayName)
		if err != nil || msg != "" {
			s.store.DeleteNode(r.Context(), node.ID) // nothing joined it yet
			if err != nil {
				s.internalError(w, r, err)
			} else {
				writeError(w, status, msg)
			}
			return
		}
		node = updated
	}
	s.logger.Info("node created", "node", node.Name, "local", body.Local, "lan", body.LAN, "ingress", ingressMode(node), "by", currentUser(r).DisplayName)
	if body.Local {
		if err := s.writeLocalJoin(token); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	s.writeJoinCommand(w, r, http.StatusCreated, node, token, expires)
}

// handleNewJoinCommand replaces the join token of a node that has not joined yet, e.g. after it expired.
func (s *Server) handleNewJoinCommand(w http.ResponseWriter, r *http.Request) {
	node, ok := s.nodeFromPath(w, r)
	if !ok {
		return
	}
	if node.Status != "pending" {
		writeError(w, http.StatusConflict, "ce node est déjà enregistré")
		return
	}
	token := auth.NewToken()
	expires := time.Now().Add(joinTokenTTL)
	if err := s.store.ResetNodeJoinToken(r.Context(), db.ResetNodeJoinTokenParams{
		JoinTokenHash: nullString(auth.HashToken(token)), JoinExpiresAt: nullInt(expires.Unix()), ID: node.ID,
	}); err != nil {
		s.internalError(w, r, err)
		return
	}
	if node.IsLocal != 0 && s.localNodeSupported() {
		if err := s.writeLocalJoin(token); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	s.writeJoinCommand(w, r, http.StatusOK, node, token, expires)
}

func (s *Server) writeJoinCommand(w http.ResponseWriter, r *http.Request, status int, node db.Node, token string, expires time.Time) {
	base, err := s.publicURL(r.Context(), r)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	base = strings.TrimRight(base, "/")
	joinArgs := "--token " + token + " --ca " + s.ca.Fingerprint()
	agentServer := s.agentAddress(base)
	// On Forgeyard's network, the agent reaches it directly: the public address may go through a proxy
	// (Cloudflare…) that does not carry the agents' port.
	if node.Lan != 0 && node.IsLocal == 0 {
		if ip := s.lanServerIP(r.Context()); ip != "" {
			agentServer = net.JoinHostPort(ip, s.agentPort)
			joinArgs += " --agent-server " + agentServer
		}
	}
	// --pull always: otherwise Docker reuses an agent image pulled before, which may be outdated.
	docker := "docker run -d --pull always --name forgeyard-agent --restart unless-stopped \\\n" +
		"  -v /var/run/docker.sock:/var/run/docker.sock \\\n" +
		"  -v /:/host:ro -e FORGEYARD_HOST_ROOT=/host \\\n" +
		"  -v forgeyard-agent:/state \\\n" +
		"  " + s.agentImage + " \\\n" +
		"  run --server " + base + " " + joinArgs
	writeJSON(w, status, joinCommandResponse{
		Node:          s.toNodeResponse(node),
		Command:       "forgeyard-agent join --server " + base + " " + joinArgs,
		DockerCommand: docker,
		ExpiresAt:     expires.Unix(),
		AgentServer:   agentServer,
	})
}

// lanServerIP is Forgeyard's machine's address on its local network: its node's, else what its machine
// reported at setup.
func (s *Server) lanServerIP(ctx context.Context) string {
	if local, err := s.store.GetLocalNode(ctx); err == nil && local.LocalIp != "" {
		return local.LocalIp
	}
	_, ip := s.localProbe()
	return ip
}

// agentAddress is the host:port agents dial: the public host with the agent port.
func (s *Server) agentAddress(publicURL string) string {
	host := "localhost"
	if u, err := url.Parse(publicURL); err == nil && u.Hostname() != "" {
		host = u.Hostname()
	}
	return net.JoinHostPort(host, s.agentPort)
}

func (s *Server) handleDeleteNode(w http.ResponseWriter, r *http.Request) {
	node, ok := s.nodeFromPath(w, r)
	if !ok {
		return
	}
	if apps, err := s.store.ListAppsByNode(r.Context(), node.ID); err != nil {
		s.internalError(w, r, err)
		return
	} else if len(apps) > 0 {
		writeError(w, http.StatusConflict, fmt.Sprintf("ce node héberge encore %d app(s) : supprimez-les d'abord", len(apps)))
		return
	}
	// Its agent first deletes what Forgeyard put on the machine, then its own container.
	out := nodeRemoval{}
	uctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	res, err := s.nodes.Uninstall(uctx, node.ID)
	cancel()
	switch {
	case errors.Is(err, nodes.ErrOffline):
		out.Detail = "le node est hors ligne : rien n'a été supprimé sur la machine"
	case err != nil:
		out.Detail = "l'agent n'a pas répondu à temps : la machine est peut-être à nettoyer à la main"
	case res != "":
		out.Detail = "nettoyage incomplet : " + res
	default:
		out.Cleaned = true
	}
	out.Detail = tr(requestLang(r), out.Detail)
	if err := s.store.DeleteNode(r.Context(), node.ID); err != nil {
		s.internalError(w, r, err)
		return
	}
	// Its certificate is now rejected: the hub checks every connection against the nodes table.
	s.nodes.Disconnect(node.ID)
	s.logger.Info("node removed", "node", node.Name, "cleaned", out.Cleaned, "detail", out.Detail, "by", currentUser(r).DisplayName)
	writeJSON(w, http.StatusOK, out)
}

// nodeRemoval says whether the removed node's machine was cleaned.
type nodeRemoval struct {
	Cleaned bool   `json:"cleaned"`
	Detail  string `json:"detail,omitempty"`
}

// handleAgentLogs streams a node's agent's own log.
func (s *Server) handleAgentLogs(w http.ResponseWriter, r *http.Request) {
	node, ok := s.nodeFromPath(w, r)
	if !ok {
		return
	}
	lines, err := s.nodes.AgentLogs(r.Context(), node.ID, logTail(r))
	s.streamLogs(w, r, lines, err)
}

func (s *Server) nodeFromPath(w http.ResponseWriter, r *http.Request) (db.Node, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "node introuvable")
		return db.Node{}, false
	}
	node, err := s.store.GetNode(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "node introuvable")
		return db.Node{}, false
	}
	if err != nil {
		s.internalError(w, r, err)
		return db.Node{}, false
	}
	return node, true
}

// handleCACertificate serves the CA certificate, which agents check against the fingerprint in their join
// command before sending their token.
func (s *Server) handleCACertificate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/x-pem-file")
	w.Write(s.ca.CertPEM)
}

// JoinRequest is sent by `forgeyard-agent join`.
type JoinRequest struct {
	Token string `json:"token"`
	CSR   string `json:"csr"`
}

// JoinResponse gives the agent everything it needs to connect.
type JoinResponse struct {
	NodeID        int64  `json:"nodeId"`
	NodeName      string `json:"nodeName"`
	Certificate   string `json:"certificate"`
	CACertificate string `json:"caCertificate"`
	AgentServer   string `json:"agentServer"`
}

// handleJoinNode exchanges a one-time join token for a client certificate signed by the CA.
func (s *Server) handleJoinNode(w http.ResponseWriter, r *http.Request) {
	var body JoinRequest
	if !decodeJSON(w, r, &body) {
		return
	}
	ip := clientIP(r)
	if !s.limiter.Allowed(ip) {
		writeError(w, http.StatusTooManyRequests, "trop de tentatives, réessayez dans quelques minutes")
		return
	}
	var node db.Node
	var certPEM []byte
	err := s.store.InTx(r.Context(), func(q *db.Queries) error {
		var err error
		node, err = q.GetPendingNodeByJoinToken(r.Context(), db.GetPendingNodeByJoinTokenParams{
			JoinTokenHash: nullString(auth.HashToken(body.Token)), JoinExpiresAt: nullInt(time.Now().Unix()),
		})
		if err != nil {
			return err
		}
		var serial string
		certPEM, serial, err = s.ca.SignNode([]byte(body.CSR), node.ID)
		if err != nil {
			return errBadCSR
		}
		return q.ActivateNode(r.Context(), db.ActivateNodeParams{CertSerial: nullString(serial), ID: node.ID})
	})
	if errors.Is(err, sql.ErrNoRows) {
		s.limiter.Fail(ip)
		writeError(w, http.StatusForbidden, "token invalide, expiré ou déjà utilisé : générez une nouvelle commande dans Nodes")
		return
	}
	if errors.Is(err, errBadCSR) {
		writeError(w, http.StatusBadRequest, "demande de certificat invalide")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	base, err := s.publicURL(r.Context(), r)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.logger.Info("node joined", "node", node.Name, "ip", ip)
	writeJSON(w, http.StatusOK, JoinResponse{
		NodeID: node.ID, NodeName: node.Name, Certificate: string(certPEM),
		CACertificate: string(s.ca.CertPEM), AgentServer: s.agentAddress(base),
	})
}

var errBadCSR = errors.New("invalid certificate request")

type nodeIngressRequest struct {
	PublicIP string `json:"publicIp"`
	Mode     string `json:"ingressMode"`
	HTTPPort int    `json:"ingressHttpPort"`
}

// handleNodeIngress sets a node's public IP and how it receives web traffic. When the IP changes, the DNS
// records of its apps follow.
func (s *Server) handleNodeIngress(w http.ResponseWriter, r *http.Request) {
	node, ok := s.nodeFromPath(w, r)
	if !ok {
		return
	}
	var body nodeIngressRequest
	if !decodeJSON(w, r, &body) {
		return
	}
	updated, status, msg, err := s.setIngress(r.Context(), node, body, currentUser(r).DisplayName)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if msg != "" {
		writeError(w, status, msg)
		return
	}
	writeJSON(w, http.StatusOK, s.toNodeResponse(updated))
}

// setIngress sets a node's public IP and how it receives its visits. A refused setting comes back as a
// status and a message for the user.
func (s *Server) setIngress(ctx context.Context, node db.Node, body nodeIngressRequest, by string) (db.Node, int, string, error) {
	body.PublicIP = strings.TrimSpace(body.PublicIP)
	if body.PublicIP != "" && net.ParseIP(body.PublicIP) == nil {
		return node, http.StatusBadRequest, "IP publique invalide", nil
	}
	// relay and tunnel: a node behind a proxy, Forgeyard's own machine.
	relayed := int64(0)
	switch body.Mode {
	case "traefik", "proxy":
	case "relay", "tunnel":
		if node.IsLocal != 0 {
			return node, http.StatusBadRequest, "la machine de Forgeyard ne se relaie pas elle-même : Traefik ou votre reverse proxy", nil
		}
		if _, err := s.store.GetLocalNode(ctx); err != nil {
			return node, http.StatusConflict, "pas de machine de Forgeyard pour relayer : activez-la comme node, ou choisissez un autre mode", nil
		}
		relayed = relayLAN
		if body.Mode == "tunnel" {
			relayed = relayTunnel
		}
		body.Mode, body.PublicIP = "proxy", ""
	default:
		return node, http.StatusBadRequest, "mode inconnu", nil
	}
	if body.HTTPPort == 0 {
		body.HTTPPort = int(node.IngressHttpPort)
	}
	if body.Mode == "proxy" && (body.HTTPPort < 1 || body.HTTPPort > 65535 || body.HTTPPort == 8080 || body.HTTPPort == 8081) {
		return node, http.StatusBadRequest, "port HTTP invalide (et 8080/8081 sont pris par Forgeyard)", nil
	}
	updated, err := s.store.UpdateNodeIngress(ctx, db.UpdateNodeIngressParams{
		PublicIp: body.PublicIP, IngressMode: body.Mode, IngressHttpPort: int64(body.HTTPPort), Relayed: relayed, ID: node.ID,
	})
	if err != nil {
		return node, 0, "", err
	}
	c, err := s.loadDNSConfig(ctx)
	if err != nil {
		return node, 0, "", err
	}
	// The apps' records follow the node's address; when Forgeyard's machine's changes, the relayed
	// nodes' too.
	old, oldErr := s.loadDNSConfigAt(ctx, node)
	if oldErr == nil && nodeIP(updated, c) != nodeIP(node, old) {
		if err := s.repointAppRecords(ctx, updated, c); err != nil {
			s.logger.Warn("updating DNS records after an IP change failed", "node", node.Name, "err", err)
		}
	}
	if updated.IsLocal != 0 && oldErr == nil && c.FrontIP != old.FrontIP {
		if list, err := s.store.ListNodes(ctx); err == nil {
			for _, n := range list {
				if n.Relayed != 0 {
					if err := s.repointAppRecords(ctx, n, c); err != nil {
						s.logger.Warn("updating a relayed node's DNS records failed", "node", n.Name, "err", err)
					}
				}
			}
		}
	}
	s.logger.Info("node ingress changed", "node", node.Name, "mode", ingressMode(updated), "ip", body.PublicIP, "by", by)
	s.push(ctx, node.ID)
	return updated, 0, "", nil
}

// repointAppRecords points the DNS records of a node's apps to its current IP.
// loadDNSConfigAt is the DNS configuration as it was before a node changed: c.FrontIP follows Forgeyard's
// machine, which may be the node that changed.
func (s *Server) loadDNSConfigAt(ctx context.Context, before db.Node) (dnsConfig, error) {
	c, err := s.loadDNSConfig(ctx)
	if err == nil && before.IsLocal != 0 {
		c.FrontIP = c.PublicIP
		if before.PublicIp != "" {
			c.FrontIP = before.PublicIp
		}
	}
	return c, err
}

func (s *Server) repointAppRecords(ctx context.Context, node db.Node, c dnsConfig) error {
	p, err := s.dnsProvider(c)
	if err != nil || p == nil {
		return err
	}
	apps, err := s.store.ListAppsByNode(ctx, node.ID)
	if err != nil {
		return err
	}
	for _, a := range apps {
		if a.DnsName == "" {
			continue
		}
		if err := s.setAppRecord(ctx, c, p, a.DnsName, nodeIP(node, c)); err != nil {
			return fmt.Errorf("%s: %w", a.DnsName, err)
		}
	}
	return nil
}

// traefikStartGrace is how long a node's Traefik may take to start once its agent connected, its image
// pulled for the first time.
const traefikStartGrace = 2 * time.Minute

// nodeCheck is what the last step of adding a node verifies.
type nodeCheck struct {
	Connected bool `json:"connected"`
	// Traefik: ok, down, or unknown when the agent does not describe its containers yet.
	Traefik string `json:"traefik"`
	// Reach: ok when the node's Traefik answers where visits will come from, error, or skip when
	// Forgeyard cannot try it (behind the user's proxy elsewhere).
	Reach       string `json:"reach"`
	ReachTarget string `json:"reachTarget,omitempty"`
	ReachDetail string `json:"reachDetail,omitempty"`
}

// handleCheckNode checks that a node is ready for apps: connected, Traefik up, and its Traefik reachable
// the way visits will reach it (from Forgeyard's machine over the local network for a relayed node).
func (s *Server) handleCheckNode(w http.ResponseWriter, r *http.Request) {
	node, ok := s.nodeFromPath(w, r)
	if !ok {
		return
	}
	s.nodes.ProbeGpus(node.ID) // its GPUs too: the answer comes in the background
	out := nodeCheck{Traefik: "unknown", Reach: "skip"}
	live, online := s.nodes.Live(node.ID)
	out.Connected = online
	if !online {
		writeJSON(w, http.StatusOK, out)
		return
	}
	if live.Topology != nil {
		out.Traefik = "down"
		for _, c := range live.Topology.GetContainers() {
			if c.GetRole() == "traefik" && c.GetState() == "running" {
				out.Traefik = "ok"
			}
		}
		// A freshly connected agent still pulls and starts Traefik: it is not down yet.
		if out.Traefik == "down" && time.Since(live.ConnectedAt) < traefikStartGrace {
			out.Traefik = "unknown"
		}
	}
	c, err := s.loadDNSConfig(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	port := strconv.FormatInt(node.IngressHttpPort, 10)
	switch {
	case node.IsLocal != 0:
		out.ReachDetail = "la machine de Forgeyard reçoit ses visites elle-même"
	case node.Relayed == relayTunnel:
		if out.Traefik == "ok" {
			out.ReachTarget = "tunnel"
			out.Reach, out.ReachDetail = s.checkTunnel(r.Context(), node)
		}
	case node.IngressMode == "proxy" && (node.Relayed != 0 || node.Lan != 0) && node.LocalIp != "":
		out.ReachTarget = net.JoinHostPort(node.LocalIp, port)
	case node.IngressMode == "proxy":
		out.ReachDetail = "derrière ton reverse proxy : ta règle se vérifie en ouvrant une app (onglet Réseau)"
	case node.Lan != 0 && node.LocalIp != "":
		out.ReachTarget = net.JoinHostPort(node.LocalIp, "80")
	case nodeIP(node, c) != "":
		out.ReachTarget = net.JoinHostPort(nodeIP(node, c), "80")
	default:
		out.ReachDetail = "pas d'adresse connue pour ce node"
	}
	if out.ReachTarget != "" && out.Traefik != "ok" {
		out.ReachTarget = "" // nothing to reach before Traefik runs
	}
	if out.ReachTarget != "" && out.ReachTarget != "tunnel" {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+out.ReachTarget+"/", nil)
		req.Host = "forgeyard-check.invalid" // no app answers to it: any answer of Traefik will do
		resp, err := s.probeClient.Do(req)
		if err != nil {
			out.Reach = "error"
			out.ReachDetail = "injoignable : vérifie que la machine est bien sur le réseau de Forgeyard et qu'aucun pare-feu ne bloque le port " + strings.TrimPrefix(out.ReachTarget, node.LocalIp+":")
			if node.Lan == 0 {
				out.ReachDetail = "injoignable depuis Internet : vérifie que les ports 80 et 443 de la machine sont ouverts"
			}
		} else {
			resp.Body.Close()
			out.Reach = "ok"
		}
	}
	out.ReachDetail = tr(requestLang(r), out.ReachDetail)
	writeJSON(w, http.StatusOK, out)
}
