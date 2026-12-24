package agent

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/thomas-bsn/forgeyard/internal/agentpb"
)

// outsideDockerfile is the name a Dockerfile kept out of the context's folder takes in it.
const outsideDockerfile = ".forgeyard.Dockerfile"

const maxSourceFiles = 200_000

var maxSourceBytes int64 = 2 << 30 // unpacked; replaced in tests

var githubHTTP = &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: time.Minute}}

// buildFailure is a build from GitHub that failed: the same deployment is not built again at each resync.
type buildFailure struct {
	image      string
	generation int64
	err        error
}

// buildGithub builds an app's image from its commit on GitHub. The code goes from GitHub to Docker without
// being written on the node, and the token only to GitHub.
func (r *Reconciler) buildGithub(ctx context.Context, app *agentpb.AppSpec) error {
	src := app.GetGithub()
	if src.GetToken() == "" {
		if _, err := r.dc.InspectImage(ctx, app.GetImage()); err == nil {
			return nil
		}
		if src.GetError() != "" {
			return errors.New(src.GetError())
		}
		return errors.New("l'image construite n'est plus sur le node : redéployez l'app")
	}
	r.mu.Lock()
	failed := r.failedBuild[app.GetId()]
	r.mu.Unlock()
	if failed.image == app.GetImage() && failed.generation == app.GetGeneration() {
		return failed.err
	}
	r.setProgress(app.GetId(), "building")
	err := r.buildSource(ctx, app.GetImage(), src)
	if err != nil {
		err = fmt.Errorf("construction de l'image : %w", err)
	}
	r.mu.Lock()
	delete(r.failedBuild, app.GetId())
	if err != nil && ctx.Err() == nil {
		r.failedBuild[app.GetId()] = buildFailure{app.GetImage(), app.GetGeneration(), err}
	}
	r.mu.Unlock()
	return err
}

func (r *Reconciler) buildSource(ctx context.Context, image string, src *agentpb.GithubSource) error {
	ctx, cancel := context.WithTimeout(ctx, time.Hour) // a build that hangs would hold the node's other apps
	defer cancel()
	body, err := downloadSource(ctx, src)
	if err != nil {
		return err
	}
	defer body.Close()
	pr, pw := io.Pipe()
	written := make(chan error, 1)
	go func() {
		err := writeBuildContext(pw, body, src)
		pw.CloseWithError(err) // on an error, Docker gets a cut context and builds nothing
		written <- err
	}()
	buildErr := r.dc.BuildContext(ctx, image, contextDockerfile(src), pr)
	pr.CloseWithError(io.ErrClosedPipe)
	// The code's own problem says more than what Docker makes of a cut context.
	if err := <-written; err != nil && !errors.Is(err, io.ErrClosedPipe) {
		return err
	}
	return buildErr
}

func downloadSource(ctx context.Context, src *agentpb.GithubSource) (io.ReadCloser, error) {
	var last error
	for try := range 3 {
		if try > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(try) * 2 * time.Second):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.GetTarballUrl(), nil)
		if err != nil {
			return nil, errors.New("adresse du code invalide")
		}
		// Go does not send it to the host GitHub redirects to.
		req.Header.Set("Authorization", "Bearer "+src.GetToken())
		resp, err := githubHTTP.Do(req)
		if err != nil {
			// Without its URL: the one GitHub redirects to carries a token.
			var ue *url.Error
			if errors.As(err, &ue) {
				err = ue.Err
			}
			last = fmt.Errorf("téléchargement du code depuis GitHub : %w", err)
			continue
		}
		if resp.StatusCode == http.StatusOK {
			return resp.Body, nil
		}
		resp.Body.Close()
		last = fmt.Errorf("téléchargement du code : GitHub a répondu %d", resp.StatusCode)
		if resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests {
			break
		}
	}
	return nil, last
}

// contextDockerfile is the Dockerfile's path in the build context.
func contextDockerfile(src *agentpb.GithubSource) string {
	if rel, ok := inFolder(src.GetDockerfile(), src.GetContext()); ok {
		return rel
	}
	return outsideDockerfile
}

func inFolder(name, folder string) (string, bool) {
	if folder == "" {
		return name, true
	}
	return strings.CutPrefix(name, folder+"/")
}

// writeBuildContext turns the archive GitHub sends for a commit into a build context. Nothing in it may
// lead out of the repository.
func writeBuildContext(w io.Writer, archive io.Reader, src *agentpb.GithubSource) error {
	gz, err := gzip.NewReader(archive)
	if err != nil {
		return fmt.Errorf("lecture du code : %w", err)
	}
	tr, tw := tar.NewReader(gz), tar.NewWriter(w)
	var size int64
	files, found := 0, false
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("lecture du code : %w", err)
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		size += h.Size
		if files++; size > maxSourceBytes || files > maxSourceFiles {
			return fmt.Errorf("dépôt trop gros : %d Mo et %d fichiers au maximum", maxSourceBytes>>20, maxSourceFiles)
		}
		// Everything is under one folder, named after the repository and the commit.
		_, name, _ := strings.Cut(h.Name, "/")
		if strings.HasPrefix(name, "/") || leavesRepo(name) {
			return fmt.Errorf("chemin interdit dans le dépôt : %s", h.Name)
		}
		switch h.Typeflag {
		case tar.TypeReg, tar.TypeDir:
		case tar.TypeSymlink:
			if path.IsAbs(h.Linkname) || leavesRepo(path.Join(path.Dir(name), h.Linkname)) {
				return fmt.Errorf("le lien %s mène hors du dépôt", name)
			}
		default:
			return fmt.Errorf("type de fichier non pris en charge dans le dépôt : %s", name)
		}
		isDockerfile := h.Typeflag != tar.TypeDir && path.Clean(name) == src.GetDockerfile()
		rel, inside := inFolder(name, src.GetContext())
		if isDockerfile && !inside && h.Typeflag == tar.TypeReg {
			rel, inside = outsideDockerfile, true
		}
		if !inside || rel == "" {
			continue
		}
		found = found || isDockerfile
		if err := tw.WriteHeader(&tar.Header{Typeflag: h.Typeflag, Name: rel, Linkname: h.Linkname, Size: h.Size, Mode: h.Mode, ModTime: h.ModTime}); err != nil {
			return err
		}
		if _, err := io.Copy(tw, tr); err != nil {
			return fmt.Errorf("lecture du code : %w", err)
		}
	}
	if !found {
		return fmt.Errorf("pas de Dockerfile à l'emplacement %s du dépôt : ajoutez-le, ou corrigez son chemin dans les réglages de l'app", src.GetDockerfile())
	}
	return tw.Close()
}

func leavesRepo(name string) bool {
	name = path.Clean(name)
	return name == ".." || strings.HasPrefix(name, "../")
}
