package agent

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/thomas-bsn/forgeyard/internal/agentpb"
	"github.com/thomas-bsn/forgeyard/internal/docker"
)

// tarball is what GitHub sends for a commit: everything under one folder, after a global header.
func tarball(t *testing.T, entries ...tar.Header) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeXGlobalHeader, Name: "pax_global_header", PAXRecords: map[string]string{"comment": "abc"}}); err != nil {
		t.Fatal(err)
	}
	for _, h := range entries {
		content := ""
		if h.Typeflag == 0 {
			h.Typeflag, content = tar.TypeReg, "content of "+h.Name
			h.Size = int64(len(content))
		}
		h.Mode = 0o644
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		io.WriteString(tw, content)
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func file(name string) tar.Header { return tar.Header{Name: name} }

func link(name, target string) tar.Header {
	return tar.Header{Name: name, Typeflag: tar.TypeSymlink, Linkname: target}
}

func names(t *testing.T, context []byte) []string {
	t.Helper()
	var out []string
	tr := tar.NewReader(bytes.NewReader(context))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, h.Name)
	}
}

func TestBuildContext(t *testing.T) {
	repo := []tar.Header{
		{Name: "acme-shop-abc/", Typeflag: tar.TypeDir}, file("acme-shop-abc/Dockerfile"), file("acme-shop-abc/main.go"),
		{Name: "acme-shop-abc/web/", Typeflag: tar.TypeDir}, file("acme-shop-abc/web/Dockerfile"), file("acme-shop-abc/web/app.js"),
		file("acme-shop-abc/website/x"), link("acme-shop-abc/web/shared", "../main.go"),
	}
	for name, c := range map[string]struct {
		context, dockerfile string
		want                []string
		wantDockerfile      string
	}{
		"the whole repository": {"", "Dockerfile", []string{"Dockerfile", "main.go", "web/", "web/Dockerfile", "web/app.js", "website/x", "web/shared"}, "Dockerfile"},
		"a folder":             {"web", "web/Dockerfile", []string{"Dockerfile", "app.js", "shared"}, "Dockerfile"},
		"a Dockerfile outside": {"web", "Dockerfile", []string{outsideDockerfile, "Dockerfile", "app.js", "shared"}, outsideDockerfile},
	} {
		src := &agentpb.GithubSource{Context: c.context, Dockerfile: c.dockerfile}
		var out bytes.Buffer
		if err := writeBuildContext(&out, bytes.NewReader(tarball(t, repo...)), src); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got := names(t, out.Bytes()); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
		if got := contextDockerfile(src); got != c.wantDockerfile {
			t.Errorf("%s: Dockerfile %q, want %q", name, got, c.wantDockerfile)
		}
	}
}

func TestBuildContextRefuses(t *testing.T) {
	ok := file("r/Dockerfile")
	good := tarball(t, ok, file("r/a"))
	for name, c := range map[string]struct {
		data []byte
		want string
	}{
		"no Dockerfile":         {tarball(t, file("r/main.go")), "pas de Dockerfile à l'emplacement Dockerfile"},
		"a path going up":       {tarball(t, ok, file("r/../../etc/passwd")), "chemin interdit"},
		"an absolute link":      {tarball(t, ok, link("r/x", "/etc/passwd")), "lien"},
		"a link out of it":      {tarball(t, ok, link("r/a/x", "../../secret")), "lien"},
		"a hard link":           {tarball(t, ok, tar.Header{Name: "r/x", Typeflag: tar.TypeLink, Linkname: "r/Dockerfile"}), "type de fichier"},
		"a device":              {tarball(t, ok, tar.Header{Name: "r/x", Typeflag: tar.TypeBlock}), "type de fichier"},
		"a truncated download":  {good[:len(good)-20], "EOF"},
		"something else, HTML…": {[]byte("<html><body>Not Found</body></html>"), "gzip"},
	} {
		err := writeBuildContext(io.Discard, bytes.NewReader(c.data), &agentpb.GithubSource{Dockerfile: "Dockerfile"})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	defer func(n int64) { maxSourceBytes = n }(maxSourceBytes)
	maxSourceBytes = 30
	if err := writeBuildContext(io.Discard, bytes.NewReader(good), &agentpb.GithubSource{Dockerfile: "Dockerfile"}); err == nil || !strings.Contains(err.Error(), "trop gros") {
		t.Errorf("a repository too big: %v", err)
	}
}

// fakeDocker answers as a Docker with one container; build decides how a build ends.
type fakeDocker struct {
	mu        sync.Mutex
	builds    int
	contexts  []string
	buildFail bool
	calls     []string
	image     bool // the built image is on the node
}

func (d *fakeDocker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, r.Method+" "+r.URL.Path)
	switch {
	case r.URL.Path == "/build":
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, `{"message":"unexpected EOF"}`, http.StatusInternalServerError)
			return
		}
		d.builds++
		d.contexts = append(d.contexts, r.URL.RawQuery+string(body))
		if d.buildFail {
			io.WriteString(w, `{"stream":"RUN make\n"}{"error":"make failed"}`)
			return
		}
		d.image = true
	case strings.HasPrefix(r.URL.Path, "/images/") && !d.image:
		http.Error(w, `{"message":"no such image"}`, http.StatusNotFound)
	case strings.HasPrefix(r.URL.Path, "/images/"):
		io.WriteString(w, `{"Id":"sha256:1"}`)
	case strings.HasPrefix(r.URL.Path, "/containers/") && r.Method == http.MethodGet:
		io.WriteString(w, `{"Id":"old","Config":{"Image":"forgeyard/shop:old","Labels":{"forgeyard.spec":"old"}},"State":{"Status":"running","Running":true}}`)
	}
}

// serveDocker gives a reconciler whose Docker is h.
func serveDocker(t *testing.T, h http.Handler) *Reconciler {
	t.Helper()
	r, _ := serveDockerLogged(t, h)
	return r
}

func serveDockerLogged(t *testing.T, h http.Handler) (*Reconciler, *bytes.Buffer) {
	t.Helper()
	dir, err := os.MkdirTemp("", "fy") // t.TempDir is too long a path for a socket on macOS
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	lis, err := net.Listen("unix", filepath.Join(dir, "d.sock"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(h)
	srv.Listener.Close()
	srv.Listener = lis
	srv.Start()
	t.Cleanup(srv.Close)
	dc, err := docker.New("unix://" + lis.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	log := &bytes.Buffer{}
	return NewReconciler(dc, slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug}))), log
}

func newFakeDocker(t *testing.T) (*fakeDocker, *Reconciler, *bytes.Buffer) {
	t.Helper()
	d := &fakeDocker{}
	r, log := serveDockerLogged(t, d)
	return d, r, log
}

const testToken = "ghs_secret"

// fakeGithub serves the tarball like GitHub: a redirect to another host, which must not get the token.
func fakeGithub(t *testing.T, data []byte) (url string, downloads *int) {
	t.Helper()
	downloads = new(int)
	files := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("the token was sent to the redirection's host")
		}
		*downloads++
		w.Write(data)
	}))
	t.Cleanup(files.Close)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			http.Error(w, "Not Found", http.StatusNotFound)
			return
		}
		// Another host name, as codeload.github.com is for api.github.com.
		http.Redirect(w, r, strings.Replace(files.URL, "127.0.0.1", "localhost", 1)+"/tar?token=signed", http.StatusFound)
	}))
	t.Cleanup(api.Close)
	return api.URL + "/repos/acme/shop/tarball/abc", downloads
}

func githubApp(url, token string) *agentpb.AppSpec {
	return &agentpb.AppSpec{Id: 1, Name: "shop", Image: "forgeyard/shop:new", Running: true, Generation: 2, Volumes: []string{"/data"},
		Github: &agentpb.GithubSource{TarballUrl: url, Token: token, Dockerfile: "Dockerfile"}}
}

func TestGithubBuild(t *testing.T) {
	d, r, log := newFakeDocker(t)
	url, downloads := fakeGithub(t, tarball(t, file("r/Dockerfile"), file("r/main.go")))
	app := githubApp(url, testToken)
	if err := r.fetchImage(context.Background(), app); err != nil {
		t.Fatal(err)
	}
	if d.builds != 1 || *downloads != 1 || !strings.Contains(d.contexts[0], "content of r/main.go") {
		t.Fatalf("builds %d, downloads %d: %q", d.builds, *downloads, d.contexts)
	}
	if strings.Contains(strings.Join(d.contexts, ""), testToken) || strings.Contains(log.String(), testToken) {
		t.Error("the token went to the build or the log")
	}
	// Online since, GitHub no longer gives a token: the image on the node is used.
	if err := r.fetchImage(context.Background(), githubApp(url, "")); err != nil || d.builds != 1 {
		t.Errorf("image already there: %v, %d builds", err, d.builds)
	}
	d.image = false
	noToken := githubApp(url, "")
	noToken.Github.Error = "installation supprimée"
	if err := r.fetchImage(context.Background(), noToken); err == nil || !strings.Contains(err.Error(), "installation supprimée") {
		t.Errorf("without a token nor an image: %v", err)
	}
	err := r.fetchImage(context.Background(), githubApp(url, "expired"))
	if err == nil || !strings.Contains(err.Error(), "404") || strings.Contains(err.Error(), "http://") {
		t.Errorf("refused download: %v", err)
	}
}

// ensureNow is ensureApp with the time its image takes to come.
func ensureNow(ctx context.Context, r *Reconciler, app *agentpb.AppSpec) error {
	for {
		if err := r.ensureApp(ctx, app, "proxy"); !errors.Is(err, errLater) {
			return err
		}
		select {
		case <-r.trigger:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// A failed build leaves the running container alone, even for an app whose container is replaced rather
// than rolled out (volumes), and is not tried again until the next deployment.
func TestGithubFailedBuildKeepsTheOldVersion(t *testing.T) {
	d, r, _ := newFakeDocker(t)
	d.buildFail = true
	url, downloads := fakeGithub(t, tarball(t, file("r/Dockerfile")))
	app := githubApp(url, testToken)
	for range 2 {
		err := ensureNow(context.Background(), r, app)
		if err == nil || !strings.Contains(err.Error(), "make failed") {
			t.Fatalf("failed build: %v", err)
		}
	}
	if d.builds != 1 || *downloads != 1 {
		t.Errorf("%d builds and %d downloads for one deployment", d.builds, *downloads)
	}
	for _, c := range d.calls {
		if strings.HasPrefix(c, "DELETE") || strings.HasSuffix(c, "/stop") {
			t.Errorf("the running version was touched: %s", c)
		}
	}
	r.SetDesired(&agentpb.DesiredState{Apps: []*agentpb.AppSpec{app}})
	r.setError(app, errors.New("make failed"))
	if st := r.Statuses(context.Background()); st[0].GetState() != "running" || st[0].GetError() == "" || st[0].GetErrorGeneration() != 2 {
		t.Errorf("status: %v", st[0])
	}
	app.Generation = 3
	ensureNow(context.Background(), r, app)
	if d.builds != 2 {
		t.Errorf("a new deployment did not build again: %d", d.builds)
	}
}

func TestGithubTokenIsNotPartOfTheVersion(t *testing.T) {
	if appHash(githubApp("u", "a"), "proxy") != appHash(githubApp("u", "b"), "proxy") {
		t.Error("another token makes another version")
	}
}
