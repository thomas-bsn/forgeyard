// Package docker is a minimal client for the Docker Engine API over its Unix socket.
package docker

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// DefaultHost is $DOCKER_HOST, the standard socket, or the first socket found among the usual desktop
// installations (OrbStack, Docker Desktop, Colima), which do not always link the standard path.
func DefaultHost() string {
	if h := os.Getenv("DOCKER_HOST"); h != "" {
		return h
	}
	candidates := []string{"/var/run/docker.sock"}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates,
			home+"/.orbstack/run/docker.sock",
			home+"/.docker/run/docker.sock",
			home+"/.colima/default/docker.sock",
		)
	}
	for _, path := range candidates {
		if _, err := os.Stat(path); err == nil {
			return "unix://" + path
		}
	}
	return "unix:///var/run/docker.sock"
}

// Client talks to one Docker daemon.
type Client struct {
	http *http.Client
	path string // the Unix socket, dialed directly for interactive sessions
}

// New returns a client for a unix:// Docker host.
func New(host string) (*Client, error) {
	path, ok := strings.CutPrefix(host, "unix://")
	if !ok {
		return nil, fmt.Errorf("unsupported Docker host %q: only unix:// sockets are supported", host)
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		},
	}
	// No client timeout: pulls and log streams last long; callers bound requests with their context.
	return &Client{http: &http.Client{Transport: transport}, path: path}, nil
}

// SocketPath is the configured daemon control socket, which must never be exposed to an app.
func (c *Client) SocketPath() string { return c.path }

// Info is the part of GET /info the agent reports.
type Info struct {
	ServerVersion     string `json:"ServerVersion"`
	ContainersRunning int    `json:"ContainersRunning"`
	Name              string `json:"Name"`            // the host's name
	OperatingSystem   string `json:"OperatingSystem"` // the host's OS, even when asked from a container
	Architecture      string `json:"Architecture"`
	NCPU              int    `json:"NCPU"`
	MemTotal          uint64 `json:"MemTotal"`
	DockerRootDir     string `json:"DockerRootDir"` // where images and containers are stored on the host
}

// Info returns the daemon's version and container counts.
func (c *Client) Info(ctx context.Context) (Info, error) {
	var info Info
	return info, c.get(ctx, "/info", &info)
}

// ErrNotFound is returned for a missing container, image or network.
var ErrNotFound = errors.New("not found")

// apiError is the body of a Docker error response.
type apiError struct {
	Message string `json:"message"`
}

func (c *Client) do(ctx context.Context, method, path string, body any) (*http.Response, error) {
	if body == nil {
		return c.doRaw(ctx, method, path, "", nil)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return c.doRaw(ctx, method, path, "application/json", bytes.NewReader(raw))
}

func (c *Client) doRaw(ctx context.Context, method, path, contentType string, body io.Reader) (*http.Response, error) {
	return c.doWithHeaders(ctx, method, path, contentType, body, nil)
}

func (c *Client) doWithHeaders(ctx context.Context, method, path, contentType string, body io.Reader, headers map[string]string) (*http.Response, error) {
	// The host part is ignored by the Unix dialer.
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+path, body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotModified {
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		var e apiError
		json.Unmarshal(raw, &e)
		if e.Message == "" {
			e.Message = strings.TrimSpace(string(raw))
		}
		if resp.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, e.Message)
		}
		return nil, fmt.Errorf("docker %s %s: %d %s", method, strings.SplitN(path, "?", 2)[0], resp.StatusCode, e.Message)
	}
	return resp, nil
}

func (c *Client) call(ctx context.Context, method, path string, body, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	resp, err := c.do(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *Client) get(ctx context.Context, path string, out any) error {
	return c.call(ctx, http.MethodGet, path, nil, out)
}

// EnsureNetwork creates a bridge network if it does not exist.
func (c *Client) EnsureNetwork(ctx context.Context, name string) error {
	err := c.get(ctx, "/networks/"+url.PathEscape(name), &struct{}{})
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	return c.call(ctx, http.MethodPost, "/networks/create", map[string]any{
		"Name": name, "Driver": "bridge", "CheckDuplicate": true,
	}, nil)
}

// ConnectNetwork adds a container to a network, where the other containers reach it by its aliases.
func (c *Client) ConnectNetwork(ctx context.Context, network, container string, aliases ...string) error {
	return c.call(ctx, http.MethodPost, "/networks/"+url.PathEscape(network)+"/connect", map[string]any{
		"Container": container, "EndpointConfig": map[string]any{"Aliases": aliases},
	}, nil)
}

// CreateVolume creates a named volume with labels; an existing one is kept as it is.
func (c *Client) CreateVolume(ctx context.Context, name string, labels map[string]string) error {
	return c.call(ctx, http.MethodPost, "/volumes/create", map[string]any{"Name": name, "Labels": labels}, nil)
}

// Pull downloads an image, e.g. "nginx:1.27" or "ghcr.io/org/app:main". It returns once the pull is over.
func (c *Client) Pull(ctx context.Context, image string) error {
	return c.PullAs(ctx, image, nil)
}

// RegistryAuth is the login of a private registry.
type RegistryAuth struct {
	Server, Username, Password string
}

// ImageRegistry is the registry an image comes from: its first path segment when that looks like a host,
// Docker Hub otherwise.
func ImageRegistry(image string) string {
	first, rest, ok := strings.Cut(image, "/")
	if ok && rest != "" && (strings.ContainsAny(first, ".:") || first == "localhost") {
		return strings.ToLower(first)
	}
	return "docker.io"
}

// SameRegistry tells whether two registry names are the same one; Docker Hub goes by several names.
func SameRegistry(a, b string) bool {
	norm := func(s string) string {
		s = strings.ToLower(strings.TrimSuffix(s, "/"))
		if s == "index.docker.io" || s == "registry-1.docker.io" {
			return "docker.io"
		}
		return s
	}
	return norm(a) == norm(b)
}

// PullAs is Pull with the login of a private registry, used when the image comes from that registry.
func (c *Client) PullAs(ctx context.Context, image string, auth *RegistryAuth) error {
	var headers map[string]string
	if auth != nil && auth.Server != "" && SameRegistry(ImageRegistry(image), auth.Server) {
		raw, _ := json.Marshal(map[string]string{"username": auth.Username, "password": auth.Password, "serveraddress": auth.Server})
		headers = map[string]string{"X-Registry-Auth": base64.URLEncoding.EncodeToString(raw)}
	}
	ref := image
	if !strings.Contains(lastSegment(ref), ":") && !strings.Contains(ref, "@") {
		ref += ":latest" // without a tag Docker would pull every tag
	}
	resp, err := c.doWithHeaders(ctx, http.MethodPost, "/images/create?fromImage="+url.QueryEscape(ref), "", nil, headers)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// The body is a stream of JSON progress messages; failures arrive as an "error" message.
	dec := json.NewDecoder(resp.Body)
	for {
		var msg struct {
			Error string `json:"error"`
		}
		if err := dec.Decode(&msg); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		if msg.Error != "" {
			return errors.New(msg.Error)
		}
	}
}

// Build builds an image from a Dockerfile alone, without other files: COPY and ADD of local files fail, the
// Dockerfile fetches what it needs (RUN git clone, ADD of a URL…). The base images are pulled again so
// that a rebuild picks up their updates. A failed build's error ends with the last lines of its output.
func (c *Client) Build(ctx context.Context, tag, dockerfile string, labels map[string]string) error {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Name: "Dockerfile", Mode: 0o644, Size: int64(len(dockerfile)), ModTime: time.Unix(0, 0)}); err != nil {
		return err
	}
	if _, err := io.WriteString(tw, dockerfile); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return c.BuildContext(ctx, tag, "Dockerfile", &buf, labels)
}

// BuildContext is Build with other files: a tar archive holding them and the Dockerfile, at that path.
func (c *Client) BuildContext(ctx context.Context, tag, dockerfile string, archive io.Reader, labels map[string]string) error {
	rawLabels, _ := json.Marshal(labels)
	q := url.Values{"t": {tag}, "dockerfile": {dockerfile}, "pull": {"1"}, "rm": {"1"}, "forcerm": {"1"}, "labels": {string(rawLabels)}}
	resp, err := c.doRaw(ctx, http.MethodPost, "/build?"+q.Encode(), "application/x-tar", archive)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// The body is a stream of JSON messages: output lines in "stream", failures in "error".
	var tail []string
	dec := json.NewDecoder(resp.Body)
	for {
		var msg struct {
			Stream string `json:"stream"`
			Error  string `json:"error"`
		}
		if err := dec.Decode(&msg); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		for _, line := range strings.Split(msg.Stream, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				tail = append(tail, line)
			}
		}
		if len(tail) > 8 {
			tail = tail[len(tail)-8:]
		}
		if msg.Error != "" {
			if len(tail) == 0 {
				return errors.New(msg.Error)
			}
			return fmt.Errorf("%s\n%s", msg.Error, strings.Join(tail, "\n"))
		}
	}
}

func lastSegment(image string) string {
	if i := strings.LastIndex(image, "/"); i >= 0 {
		return image[i+1:]
	}
	return image
}

// Container is the part of a container's inspection the agent uses.
type Container struct {
	ID     string `json:"Id"`
	Name   string `json:"Name"`
	Image  string `json:"Image"` // the ID of its image; Config.Image is the name it was created with
	Config struct {
		Image  string            `json:"Image"`
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	Mounts []struct {
		Type        string `json:"Type"`
		Name        string `json:"Name"`
		Destination string `json:"Destination"`
	} `json:"Mounts"`
	State struct {
		Status    string `json:"Status"` // created, running, paused, restarting, removing, exited, dead
		Running   bool   `json:"Running"`
		Pid       int    `json:"Pid"` // the main process on the host, while running
		OOMKilled bool   `json:"OOMKilled"`
		ExitCode  int    `json:"ExitCode"`
		Error     string `json:"Error"`
		StartedAt string `json:"StartedAt"`
		// Health is set when the image declares a HEALTHCHECK.
		Health *struct {
			Status string `json:"Status"` // starting, healthy, unhealthy
		} `json:"Health"`
	} `json:"State"`
	RestartCount    int        `json:"RestartCount"`
	HostConfig      HostConfig `json:"HostConfig"`
	NetworkSettings struct {
		Ports map[string][]struct {
			HostPort string `json:"HostPort"`
		} `json:"Ports"`
		Networks map[string]struct {
			IPAddress string   `json:"IPAddress"`
			Aliases   []string `json:"Aliases"`
			DNSNames  []string `json:"DNSNames"`
		} `json:"Networks"`
	} `json:"NetworkSettings"`
}

// HostConfig is the part of a container's settings the agent reads: its mounts and its CPU limits.
type HostConfig struct {
	Binds      []string `json:"Binds"`
	NanoCpus   int64    `json:"NanoCpus"`   // --cpus, in billionths of a core
	CpuQuota   int64    `json:"CpuQuota"`   // µs of CPU per CpuPeriod
	CpuPeriod  int64    `json:"CpuPeriod"`  // µs, 100000 when 0
	CpusetCpus string   `json:"CpusetCpus"` // the cores it may run on, e.g. "0-3,6"
}

// CPULimit is how many cores a container may use, 0 without a limit: --cpus, else its quota, else the
// number of cores it is pinned to.
func (h HostConfig) CPULimit() float64 {
	switch {
	case h.NanoCpus > 0:
		return float64(h.NanoCpus) / 1e9
	case h.CpuQuota > 0:
		period := h.CpuPeriod
		if period <= 0 {
			period = 100000
		}
		return float64(h.CpuQuota) / float64(period)
	case h.CpusetCpus != "":
		n := 0
		for _, part := range strings.Split(h.CpusetCpus, ",") {
			lo, hi, isRange := strings.Cut(strings.TrimSpace(part), "-")
			a, err1 := strconv.Atoi(lo)
			b, err2 := strconv.Atoi(hi)
			switch {
			case !isRange && err1 == nil:
				n++
			case isRange && err1 == nil && err2 == nil && b >= a:
				n += b - a + 1
			}
		}
		return float64(n)
	}
	return 0
}

// Inspect returns a container by name or ID.
func (c *Client) Inspect(ctx context.Context, name string) (Container, error) {
	var ct Container
	return ct, c.get(ctx, "/containers/"+url.PathEscape(name)+"/json", &ct)
}

// RemoveVolume deletes a named volume; a missing one is not an error.
func (c *Client) RemoveVolume(ctx context.Context, name string) error {
	err := c.call(ctx, http.MethodDelete, "/volumes/"+url.PathEscape(name), nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// InspectRaw returns a container's whole inspection, to recreate it with the same settings.
func (c *Client) InspectRaw(ctx context.Context, name string) (map[string]any, error) {
	var raw map[string]any
	return raw, c.get(ctx, "/containers/"+url.PathEscape(name)+"/json", &raw)
}

// Stats is a one-shot sample of a running container's resource use.
type Stats struct {
	CPUStats struct {
		CPUUsage struct {
			TotalUsage uint64 `json:"total_usage"`
		} `json:"cpu_usage"`
		SystemUsage uint64 `json:"system_cpu_usage"`
		OnlineCPUs  int    `json:"online_cpus"`
	} `json:"cpu_stats"`
	MemoryStats struct {
		Usage uint64            `json:"usage"`
		Stats map[string]uint64 `json:"stats"`
	} `json:"memory_stats"`
}

// MemoryUsed is the memory used without the page cache, as `docker stats` shows it.
func (s Stats) MemoryUsed() uint64 {
	cache := s.MemoryStats.Stats["inactive_file"] // cgroup v2
	if cache == 0 {
		cache = s.MemoryStats.Stats["total_inactive_file"] // cgroup v1
	}
	if cache > s.MemoryStats.Usage {
		return 0
	}
	return s.MemoryStats.Usage - cache
}

// Stats samples a container's resource use without waiting for a second sample: CPU use is a counter, so
// callers compare two samples.
func (c *Client) Stats(ctx context.Context, name string) (Stats, error) {
	var st Stats
	return st, c.get(ctx, "/containers/"+url.PathEscape(name)+"/stats?stream=false&one-shot=true", &st)
}

// Summary is a container as GET /containers/json lists it.
type Summary struct {
	ID      string            `json:"Id"`
	Names   []string          `json:"Names"`
	Image   string            `json:"Image"`
	State   string            `json:"State"`
	Status  string            `json:"Status"`
	Created int64             `json:"Created"`
	Labels  map[string]string `json:"Labels"`
	Ports   []struct {
		IP          string `json:"IP"`
		PrivatePort int    `json:"PrivatePort"`
		PublicPort  int    `json:"PublicPort"`
		Type        string `json:"Type"`
	} `json:"Ports"`
	NetworkSettings struct {
		Networks map[string]struct {
			IPAddress string   `json:"IPAddress"`
			Aliases   []string `json:"Aliases"`
			DNSNames  []string `json:"DNSNames"` // API 1.44+: the names it answers to on this network
		} `json:"Networks"`
	} `json:"NetworkSettings"`
}

// Network is a Docker network, as listed.
type Network struct {
	ID       string `json:"Id"`
	Name     string `json:"Name"`
	Driver   string `json:"Driver"`
	Internal bool   `json:"Internal"`
	IPAM     struct {
		Config []struct {
			Subnet string `json:"Subnet"`
		} `json:"Config"`
	} `json:"IPAM"`
}

// DisconnectNetwork detaches a container from a network; a missing network is not an error.
func (c *Client) DisconnectNetwork(ctx context.Context, network, container string) error {
	err := c.call(ctx, http.MethodPost, "/networks/"+url.PathEscape(network)+"/disconnect", map[string]any{"Container": container, "Force": true}, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// RemoveNetwork deletes a network; a missing one is not an error.
func (c *Client) RemoveNetwork(ctx context.Context, name string) error {
	err := c.call(ctx, http.MethodDelete, "/networks/"+url.PathEscape(name), nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// Volume is a Docker volume, with its size when measured.
type Volume struct {
	Name      string            `json:"Name"`
	Labels    map[string]string `json:"Labels"`
	UsageData *struct {
		Size int64 `json:"Size"` // -1 when unknown
	} `json:"UsageData"`
}

// ListVolumes returns the volumes matching a filter: "label" with key=value, or "name" with a part of it.
func (c *Client) ListVolumes(ctx context.Context, filter, value string) ([]Volume, error) {
	filters, _ := json.Marshal(map[string][]string{filter: {value}})
	var out struct {
		Volumes []Volume `json:"Volumes"`
	}
	return out.Volumes, c.get(ctx, "/volumes?filters="+url.QueryEscape(string(filters)), &out)
}

// VolumeSizes measures the node's volumes: slow on a big disk, so called sparingly.
func (c *Client) VolumeSizes(ctx context.Context) ([]Volume, error) {
	var out struct {
		Volumes []Volume `json:"Volumes"`
	}
	return out.Volumes, c.get(ctx, "/system/df?type=volume", &out)
}

// ListNetworks returns the Docker networks of the node.
func (c *Client) ListNetworks(ctx context.Context) ([]Network, error) {
	var list []Network
	return list, c.get(ctx, "/networks", &list)
}

// Name is the container's name without the leading slash.
func (s Summary) Name() string {
	if len(s.Names) == 0 {
		return s.ID
	}
	return strings.TrimPrefix(s.Names[0], "/")
}

// ListAll returns every container, running or not.
func (c *Client) ListAll(ctx context.Context) ([]Summary, error) {
	var list []Summary
	return list, c.get(ctx, "/containers/json?all=1", &list)
}

// Wait blocks until a container stops.
func (c *Client) Wait(ctx context.Context, name string) error {
	return c.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(name)+"/wait", nil, nil)
}

// Output returns everything a stopped container wrote to stdout.
func (c *Client) Output(ctx context.Context, name string) (string, error) {
	resp, err := c.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(name)+"/logs?stdout=1", nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.Header.Get("Content-Type") == "application/vnd.docker.raw-stream" {
		raw, err := io.ReadAll(resp.Body)
		return string(raw), err
	}
	var out bytes.Buffer
	if err := demux(resp.Body, &out, io.Discard); err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return out.String(), nil
}

// PutArchive extracts a tar archive into a container's filesystem at path; the container may be created
// but not started yet.
func (c *Client) PutArchive(ctx context.Context, container, path string, archive []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut,
		"http://docker/containers/"+url.PathEscape(container)+"/archive?path="+url.QueryEscape(path), bytes.NewReader(archive))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-tar")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("docker put archive: %d %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return nil
}

// Rename gives a container another name.
func (c *Client) Rename(ctx context.Context, name, newName string) error {
	return c.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(name)+"/rename?name="+url.QueryEscape(newName), nil, nil)
}

// Restart restarts a container.
func (c *Client) Restart(ctx context.Context, name string) error {
	return c.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(name)+"/restart?t=10", nil, nil)
}

// ListByLabel returns the names of all containers, running or not, carrying the label key.
func (c *Client) ListByLabel(ctx context.Context, key string) ([]string, error) {
	filters, _ := json.Marshal(map[string][]string{"label": {key}})
	var list []struct {
		Names []string `json:"Names"`
	}
	if err := c.get(ctx, "/containers/json?all=1&filters="+url.QueryEscape(string(filters)), &list); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(list))
	for _, ct := range list {
		if len(ct.Names) > 0 {
			names = append(names, strings.TrimPrefix(ct.Names[0], "/"))
		}
	}
	return names, nil
}

// Create creates a container from a Docker Engine API container config.
func (c *Client) Create(ctx context.Context, name string, config map[string]any) error {
	return c.call(ctx, http.MethodPost, "/containers/create?name="+url.QueryEscape(name), config, nil)
}

// Start starts a container; starting a running one is not an error.
func (c *Client) Start(ctx context.Context, name string) error {
	return c.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(name)+"/start", nil, nil)
}

// Stop stops a container, giving it 10 seconds to exit; stopping a stopped one is not an error.
func (c *Client) Stop(ctx context.Context, name string) error {
	return c.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(name)+"/stop?t=10", nil, nil)
}

// Remove force-removes a container and its anonymous volumes. A missing container is not an error.
func (c *Client) Remove(ctx context.Context, name string) error {
	err := c.call(ctx, http.MethodDelete, "/containers/"+url.PathEscape(name)+"?force=1&v=1", nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// PathExists reports whether a file exists in a container, without running anything in it.
func (c *Client) PathExists(ctx context.Context, container, path string) (bool, error) {
	resp, err := c.do(ctx, http.MethodHead, "/containers/"+url.PathEscape(container)+"/archive?path="+url.QueryEscape(path), nil)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	resp.Body.Close()
	return true, nil
}

// Image is the part of an image's inspection the agent uses.
type Image struct {
	ID          string   `json:"Id"`
	RepoTags    []string `json:"RepoTags"`
	RepoDigests []string `json:"RepoDigests"` // repo@sha256:…, for the registries it was pulled from
}

// ListImages lists the images matching a filter: "reference" (a name) or "label" (key=value).
func (c *Client) ListImages(ctx context.Context, filter, value string) ([]Image, error) {
	filters, _ := json.Marshal(map[string][]string{filter: {value}})
	var list []Image
	err := c.get(ctx, "/images/json?filters="+url.QueryEscape(string(filters)), &list)
	return list, err
}

// InspectImage returns an image by ID, tag or digest.
func (c *Client) InspectImage(ctx context.Context, ref string) (Image, error) {
	var img Image
	return img, c.get(ctx, "/images/"+ref+"/json", &img)
}

// TagImage gives an image, by its ID, a repo:tag name, taken from the image that had it.
func (c *Client) TagImage(ctx context.Context, id, name string) error {
	repo, tag, _ := strings.Cut(name, ":")
	return c.call(ctx, http.MethodPost, "/images/"+id+"/tag?"+url.Values{"repo": {repo}, "tag": {tag}}.Encode(), nil, nil)
}

// RemoveImage deletes an image tag; Docker refuses while a container still uses it.
func (c *Client) RemoveImage(ctx context.Context, ref string) error {
	err := c.call(ctx, http.MethodDelete, "/images/"+ref, nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// LogLine is one line of a container's output.
type LogLine struct {
	Text   string
	Stderr bool
}

// Logs streams a container's output, starting with the last tail lines, until ctx ends or the container
// is removed. It calls fn for each line.
func (c *Client) Logs(ctx context.Context, name string, tail int, fn func(LogLine)) error {
	resp, err := c.do(ctx, http.MethodGet, fmt.Sprintf("/containers/%s/logs?follow=1&stdout=1&stderr=1&timestamps=1&tail=%d",
		url.PathEscape(name), tail), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// Containers without a TTY multiplex stdout and stderr: each frame has an 8-byte header
	// (stream type, 3 zero bytes, big-endian payload size).
	if resp.Header.Get("Content-Type") == "application/vnd.docker.raw-stream" {
		return scanLines(resp.Body, false, fn)
	}
	stdoutR, stdoutW := io.Pipe()
	stderrR, stderrW := io.Pipe()
	done := make(chan error, 2)
	go func() { done <- scanLines(stdoutR, false, fn) }()
	go func() { done <- scanLines(stderrR, true, fn) }()
	err = demux(resp.Body, stdoutW, stderrW)
	stdoutW.Close()
	stderrW.Close()
	<-done
	<-done
	if errors.Is(err, io.EOF) || ctx.Err() != nil {
		return nil
	}
	return err
}

func demux(r io.Reader, stdout, stderr io.Writer) error {
	header := make([]byte, 8)
	for {
		if _, err := io.ReadFull(r, header); err != nil {
			return err
		}
		size := int64(binary.BigEndian.Uint32(header[4:]))
		dst := stdout
		if header[0] == 2 {
			dst = stderr
		}
		if _, err := io.CopyN(dst, r, size); err != nil {
			return err
		}
	}
}

func scanLines(r io.Reader, stderr bool, fn func(LogLine)) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		fn(LogLine{Text: sc.Text(), Stderr: stderr})
	}
	return sc.Err()
}

// Exec is an interactive shell session in a container, with a TTY: what is written to it is typed in the
// shell, what is read from it is the terminal's output.
type Exec struct {
	c    *Client
	id   string
	conn net.Conn
	r    *bufio.Reader
}

func (e *Exec) Read(p []byte) (int, error)  { return e.r.Read(p) }
func (e *Exec) Write(p []byte) (int, error) { return e.conn.Write(p) }
func (e *Exec) Close() error                { return e.conn.Close() }

// Resize sets the terminal's size.
func (e *Exec) Resize(ctx context.Context, cols, rows uint32) error {
	return e.c.call(ctx, http.MethodPost, fmt.Sprintf("/exec/%s/resize?h=%d&w=%d", e.id, rows, cols), nil, nil)
}

// ExitCode returns the exit code of the shell once it ended.
func (e *Exec) ExitCode(ctx context.Context) (int, error) {
	var info struct {
		ExitCode int `json:"ExitCode"`
	}
	err := e.c.get(ctx, "/exec/"+e.id+"/json", &info)
	return info.ExitCode, err
}

// StartExec runs cmd in a container with a TTY and returns the session.
func (c *Client) StartExec(ctx context.Context, container string, cmd []string, cols, rows uint32) (*Exec, error) {
	var created struct {
		ID string `json:"Id"`
	}
	if err := c.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(container)+"/exec", map[string]any{
		"AttachStdin": true, "AttachStdout": true, "AttachStderr": true, "Tty": true,
		"Cmd": cmd, "Env": []string{"TERM=xterm-256color"},
		"ConsoleSize": []uint32{rows, cols},
	}, &created); err != nil {
		return nil, err
	}
	conn, err := c.hijack(ctx, "/exec/"+created.ID+"/start", `{"Detach":false,"Tty":true}`)
	if err != nil {
		return nil, err
	}
	return &Exec{c: c, id: created.ID, conn: conn.Conn, r: conn.r}, nil
}
