package api

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/thomas-bsn/forgeyard/internal/agentpb"
	"github.com/thomas-bsn/forgeyard/internal/auth"
	"github.com/thomas-bsn/forgeyard/internal/github"
	"github.com/thomas-bsn/forgeyard/internal/store/db"
)

// Apps deployed from a GitHub repository, at each push. The instance has one GitHub App. A user signs in to
// GitHub with it, and picks among the repositories they can read themselves: an installation's number alone,
// which anyone can type, gives access to nothing.

const (
	settingGithubApp = "github_app" // sealed: identity, private key, client and webhook secrets
	githubUserLabel  = "github_user"

	githubManifestPath = "/api/github/manifest/callback"
	githubCallbackPath = "/api/github/callback"
	githubWebhookPath  = "/api/github/webhook"

	githubMaxDelivery = 25 << 20 // GitHub sends nothing bigger

	errAgentGithub = "l'agent de ce node doit être mis à jour pour construire une app depuis GitHub"
)

var githubOrgPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,39}$`)

// githubSource is where an app's code comes from: apps.github, and what its form sends.
type githubSource struct {
	InstallationID int64  `json:"installationId"`
	RepoID         int64  `json:"repoId"`
	Branch         string `json:"branch"`
	Context        string `json:"context"`    // the build's folder, '' for the whole repository
	Dockerfile     string `json:"dockerfile"` // from the root of the repository
	// Set by Forgeyard, whatever a form sends.
	Repo   string `json:"repo"`   // owner/name, as last seen
	Commit string `json:"commit"` // the one to run
	UserID int64  `json:"userId"` // who proved to GitHub that they can read it
}

// githubOf reads apps.github or app_versions.github, nil without a source.
func githubOf(stored string) *githubSource {
	var src githubSource
	if stored == "" || json.Unmarshal([]byte(stored), &src) != nil {
		return nil
	}
	return &src
}

func sealGithub(src *githubSource) string {
	if src == nil {
		return ""
	}
	return string(must(json.Marshal(src)))
}

func (g *githubSource) same(o *githubSource) bool {
	return g != nil && o != nil && g.InstallationID == o.InstallationID && g.RepoID == o.RepoID &&
		g.Branch == o.Branch && g.Context == o.Context && g.Dockerfile == o.Dockerfile
}

// image is the tag of the image built from the source: each commit has its own.
func (g *githubSource) image(app string) string {
	return builtImage(app, strings.Join([]string{"github", strconv.FormatInt(g.RepoID, 10), g.Commit, g.Context, g.Dockerfile}, "\x00"))
}

// at names the code an app runs, for its events.
func (g *githubSource) at() string { return g.Repo + "@" + g.shortCommit() }

func (g *githubSource) shortCommit() string { return g.Commit[:min(7, len(g.Commit))] }

func (g *githubSource) validate() string {
	g.Branch = strings.TrimSpace(g.Branch)
	if g.InstallationID <= 0 || g.RepoID <= 0 {
		return "choisissez un dépôt GitHub"
	}
	if g.Branch == "" || len(g.Branch) > 255 || strings.ContainsAny(g.Branch, " \t\r\n\x00") {
		return "branche invalide : par exemple main"
	}
	clean := func(p string) (string, bool) {
		if p = path.Clean("./" + strings.TrimSpace(p)); p == "." {
			p = ""
		}
		return p, len(p) <= 255 && p != ".." && !strings.HasPrefix(p, "../") && !strings.ContainsAny(p, "\r\n\x00")
	}
	var ok bool
	if g.Context, ok = clean(g.Context); !ok {
		return "dossier invalide : un chemin dans le dépôt, par exemple apps/web"
	}
	if g.Dockerfile, ok = clean(g.Dockerfile); !ok {
		return "chemin du Dockerfile invalide : un chemin dans le dépôt, par exemple docker/Dockerfile"
	}
	g.Dockerfile = cmp.Or(g.Dockerfile, path.Join(g.Context, "Dockerfile"))
	return ""
}

// errGithub is a problem with GitHub said to the user as is.
type errGithub struct {
	status int
	error
}

// writeGithubError answers a problem with GitHub; it reports whether err was one.
func writeGithubError(w http.ResponseWriter, err error) bool {
	var ge errGithub
	if !errors.As(err, &ge) {
		return false
	}
	writeError(w, ge.status, ge.Error())
	return true
}

var (
	errGithubOff     = errGithub{http.StatusConflict, errors.New("un admin doit d'abord créer l'app GitHub de Forgeyard (Réglages › GitHub)")}
	errGithubConnect = errGithub{http.StatusConflict, errors.New("connectez votre compte GitHub pour choisir un dépôt")}
	errGithubAccess  = errGithub{http.StatusForbidden, errors.New("votre compte GitHub n'a pas accès à ce dépôt, ou l'app GitHub n'y est pas installée")}
	errGithubProver  = errGithub{http.StatusConflict, errors.New("la personne qui a choisi ce dépôt n'est plus propriétaire de l'app : choisissez-le de nouveau dans sa configuration")}
	errGithubBranch  = errGithub{http.StatusBadRequest, errors.New("cette branche n'existe pas dans le dépôt")}
	errAppChanged    = errGithub{http.StatusConflict, errors.New("l'app vient de changer : réessayez")}
)

// githubFailure puts words on an error of GitHub's API about a repository.
func githubFailure(err error) error {
	var e *github.Error
	if errors.As(err, &e) && (e.Status == http.StatusNotFound || e.Status == http.StatusForbidden || e.Status == http.StatusUnprocessableEntity) {
		return errGithub{http.StatusConflict, errors.New("GitHub refuse l'accès au dépôt : l'app GitHub y a été supprimée ou suspendue, ou le dépôt n'existe plus")}
	}
	return errGithub{http.StatusBadGateway, fmt.Errorf("GitHub ne répond pas comme prévu : %w", err)}
}

func (s *Server) githubApp(ctx context.Context) (github.App, error) {
	var app github.App
	sealed, err := s.setting(ctx, s.store.Queries, settingGithubApp)
	if err != nil {
		return app, err
	}
	if sealed == "" {
		return app, errGithubOff
	}
	raw, err := s.secrets.Decrypt(sealed, settingGithubApp)
	if err != nil {
		return app, err
	}
	return app, json.Unmarshal([]byte(raw), &app)
}

func (s *Server) storedPublicURL(ctx context.Context) string {
	base, _ := s.setting(ctx, s.store.Queries, settingPublicURL)
	return strings.TrimRight(base, "/")
}

// newGithubState registers a state for a trip to GitHub, bound to the user who starts it.
func (s *Server) newGithubState(purpose string, userID int64) string {
	state := auth.NewToken()
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range s.oauthStates {
		if now.After(v.expires) {
			delete(s.oauthStates, k)
		}
	}
	s.oauthStates[state] = oauthState{purpose: purpose, userID: userID, expires: now.Add(oauthStateTTL)}
	return state
}

// takeGithubState checks the state GitHub sends back, once.
func (s *Server) takeGithubState(r *http.Request, purpose string) bool {
	state := r.URL.Query().Get("state")
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.oauthStates[state]
	if !ok || st.purpose != purpose {
		return false
	}
	delete(s.oauthStates, state)
	return st.userID == currentUser(r).ID && time.Now().Before(st.expires)
}

type githubSettings struct {
	Configured bool   `json:"configured"`
	Name       string `json:"name,omitempty"`
	URL        string `json:"url,omitempty"`
	PublicURL  string `json:"publicUrl"`
}

func (s *Server) handleGetGithubSettings(w http.ResponseWriter, r *http.Request) {
	app, err := s.githubApp(r.Context())
	if err != nil && !errors.Is(err, errGithubOff) {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, githubSettings{Configured: err == nil, Name: app.Name, URL: app.HTMLURL, PublicURL: s.storedPublicURL(r.Context())})
}

// handleGithubManifest prepares the creation of the GitHub App: the browser posts the manifest to GitHub,
// which creates the app under the admin's account and sends back a code for its secrets.
func (s *Server) handleGithubManifest(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var body struct {
		Organization string `json:"organization"` // empty: the admin's own account
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if _, err := s.githubApp(ctx); err == nil {
		writeError(w, http.StatusConflict, "l'app GitHub est déjà créée")
		return
	} else if !errors.Is(err, errGithubOff) {
		s.internalError(w, r, err)
		return
	}
	base := s.storedPublicURL(ctx)
	if !strings.HasPrefix(base, "https://") {
		writeError(w, http.StatusConflict, "GitHub doit pouvoir joindre Forgeyard : donnez-lui d'abord une adresse publique en https (Réglages › Général)")
		return
	}
	page := s.github.Web + "/settings/apps/new"
	if org := strings.TrimSpace(body.Organization); org != "" {
		if !githubOrgPattern.MatchString(org) {
			writeError(w, http.StatusBadRequest, "nom d'organisation GitHub invalide")
			return
		}
		page = s.github.Web + "/organizations/" + org + "/settings/apps/new"
	}
	instance, err := s.setting(ctx, s.store.Queries, settingInstanceName)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	name := []rune("Forgeyard " + instance)
	manifest := map[string]any{
		"name":            strings.TrimSpace(string(name[:min(34, len(name))])), // GitHub's limit; the admin can change it there
		"url":             base,
		"hook_attributes": map[string]any{"url": base + githubWebhookPath, "active": true},
		"redirect_url":    base + githubManifestPath,
		"callback_urls":   []string{base + githubCallbackPath},
		"setup_url":       base,
		// Every member installs it on their own account; an installation alone gives nothing here.
		"public":              true,
		"default_permissions": map[string]string{"contents": "read", "metadata": "read", "statuses": "write"},
		"default_events":      []string{"push", "repository"},
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"url":      page + "?state=" + s.newGithubState("github-app", currentUser(r).ID),
		"manifest": string(must(json.Marshal(manifest))),
	})
}

func (s *Server) handleGithubManifestCallback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if !s.takeGithubState(r, "github-app") {
		http.Redirect(w, r, "/?github=expired#/settings/github", http.StatusFound)
		return
	}
	app, err := s.github.ConvertManifest(ctx, r.URL.Query().Get("code"))
	if err != nil {
		s.logger.Warn("creating the GitHub App failed", "err", err)
		http.Redirect(w, r, "/?github=error#/settings/github", http.StatusFound)
		return
	}
	sealed, err := s.secrets.Encrypt(string(must(json.Marshal(app))), settingGithubApp)
	if err == nil {
		err = s.store.SetSetting(ctx, db.SetSettingParams{Key: settingGithubApp, Value: sealed})
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.logger.Info("GitHub App created", "app", app.Slug, "by", currentUser(r).DisplayName)
	http.Redirect(w, r, "/#/settings/github", http.StatusFound)
}

// handleDeleteGithubSettings forgets the GitHub App: the apps keep running, and pushes stop deploying them.
func (s *Server) handleDeleteGithubSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := s.store.InTx(ctx, func(q *db.Queries) error {
		if err := q.DeleteGithubUsers(ctx); err != nil {
			return err
		}
		return q.DeleteSetting(ctx, settingGithubApp)
	}); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.forgetGithubTokens(0)
	s.logger.Info("GitHub App forgotten", "by", currentUser(r).DisplayName)
	w.WriteHeader(http.StatusNoContent)
}

type githubAccount struct {
	Configured bool   `json:"configured"`
	Login      string `json:"login,omitempty"` // the user's GitHub account, once connected
	InstallURL string `json:"installUrl,omitempty"`
}

func (s *Server) handleGithubAccount(w http.ResponseWriter, r *http.Request) {
	app, err := s.githubApp(r.Context())
	if errors.Is(err, errGithubOff) {
		writeJSON(w, http.StatusOK, githubAccount{})
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	u, err := s.store.GetGithubUser(r.Context(), currentUser(r).ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, githubAccount{Configured: true, Login: u.Login, InstallURL: s.github.InstallURL(app)})
}

// handleGithubConnect sends the user to GitHub, to prove which account is theirs.
func (s *Server) handleGithubConnect(w http.ResponseWriter, r *http.Request) {
	app, err := s.githubApp(r.Context())
	if err != nil {
		if !writeGithubError(w, err) {
			s.internalError(w, r, err)
		}
		return
	}
	redirect := s.storedPublicURL(r.Context()) + githubCallbackPath
	http.Redirect(w, r, s.github.AuthorizeURL(app, redirect, s.newGithubState("github-user", currentUser(r).ID)), http.StatusFound)
}

func (s *Server) handleGithubCallback(w http.ResponseWriter, r *http.Request) {
	// Without this state, a link could connect someone else's GitHub account to the user who opens it.
	if !s.takeGithubState(r, "github-user") {
		http.Redirect(w, r, "/?github=expired", http.StatusFound)
		return
	}
	login, err := s.connectGithub(r.Context(), currentUser(r).ID, r.URL.Query().Get("code"))
	if err != nil {
		s.logger.Warn("connecting a GitHub account failed", "user", currentUser(r).DisplayName, "err", err)
		http.Redirect(w, r, "/?github=error", http.StatusFound)
		return
	}
	s.logger.Info("GitHub account connected", "user", currentUser(r).DisplayName, "github", login)
	http.Redirect(w, r, "/?github=connected", http.StatusFound)
}

func (s *Server) connectGithub(ctx context.Context, userID int64, code string) (string, error) {
	app, err := s.githubApp(ctx)
	if err != nil {
		return "", err
	}
	token, err := s.github.ExchangeCode(ctx, app, code, s.storedPublicURL(ctx)+githubCallbackPath)
	if err != nil {
		return "", err
	}
	login, err := s.github.Login(ctx, token.AccessToken)
	if err != nil {
		return "", err
	}
	return login, s.saveGithubUser(ctx, userID, login, token)
}

func (s *Server) handleGithubDisconnect(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteGithubUser(r.Context(), currentUser(r).ID); err != nil {
		s.internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) saveGithubUser(ctx context.Context, userID int64, login string, token github.UserToken) error {
	sealed, err := s.secrets.Encrypt(string(must(json.Marshal(token))), githubUserLabel)
	if err != nil {
		return err
	}
	return s.store.PutGithubUser(ctx, db.PutGithubUserParams{UserID: userID, Login: login, TokenSealed: sealed})
}

// githubRepos lists the repositories a user may deploy: those they can read, where the app is installed.
func (s *Server) githubRepos(ctx context.Context, userID int64) ([]github.Repo, error) {
	app, err := s.githubApp(ctx)
	if err != nil {
		return nil, err
	}
	token, err := s.githubUserToken(ctx, app, userID)
	if err != nil {
		return nil, err
	}
	repos, err := s.github.UserRepos(ctx, token)
	if errors.Is(err, github.ErrTokenRefused) {
		return nil, errGithubConnect
	}
	if err != nil {
		return nil, githubFailure(err)
	}
	return repos, nil
}

func (s *Server) githubUserToken(ctx context.Context, app github.App, userID int64) (string, error) {
	s.githubUserMu.Lock() // a refresh token works once
	defer s.githubUserMu.Unlock()
	u, err := s.store.GetGithubUser(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errGithubConnect
	}
	if err != nil {
		return "", err
	}
	raw, err := s.secrets.Decrypt(u.TokenSealed, githubUserLabel)
	if err != nil {
		return "", err
	}
	var token github.UserToken
	if err := json.Unmarshal([]byte(raw), &token); err != nil {
		return "", err
	}
	if token.ExpiresAt == 0 || time.Now().Unix() < token.ExpiresAt-60 {
		return token.AccessToken, nil
	}
	token, err = s.github.Refresh(ctx, app, token.RefreshToken)
	if errors.Is(err, github.ErrTokenRefused) {
		return "", errGithubConnect
	}
	if err != nil {
		return "", githubFailure(err)
	}
	return token.AccessToken, s.saveGithubUser(ctx, userID, u.Login, token)
}

func (s *Server) handleGithubRepos(w http.ResponseWriter, r *http.Request) {
	repos, err := s.githubRepos(r.Context(), currentUser(r).ID)
	if err != nil {
		if !writeGithubError(w, err) {
			s.internalError(w, r, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, repos)
}

// chooseGithub checks that the user can read the repository of a source, and points it at its branch's head.
func (s *Server) chooseGithub(ctx context.Context, userID int64, in githubSource) (*githubSource, error) {
	repos, err := s.githubRepos(ctx, userID)
	if err != nil {
		return nil, err
	}
	for _, r := range repos {
		if r.ID == in.RepoID && r.InstallationID == in.InstallationID {
			in.UserID = userID
			token, err := s.githubToken(ctx, in, "contents", "read")
			if err != nil {
				return nil, err
			}
			return s.githubHead(ctx, in, token)
		}
	}
	return nil, errGithubAccess
}

type githubTokenKey struct {
	installationID, repoID int64
	permission             string
}

// githubToken gives a token for a source's repository alone, with one permission.
func (s *Server) githubToken(ctx context.Context, src githubSource, permission, level string) (github.RepoToken, error) {
	key := githubTokenKey{src.InstallationID, src.RepoID, permission}
	s.mu.Lock()
	cached := s.githubTokens[key]
	s.mu.Unlock()
	if time.Until(cached.ExpiresAt) > 30*time.Minute { // the node may finish other builds before using it
		return cached, nil
	}
	app, err := s.githubApp(ctx)
	if err != nil {
		return github.RepoToken{}, err
	}
	token, err := s.github.InstallationToken(ctx, app, src.InstallationID, src.RepoID, permission, level)
	if err != nil {
		return token, githubFailure(err)
	}
	s.mu.Lock()
	s.githubTokens[key] = token
	s.mu.Unlock()
	return token, nil
}

// forgetGithubTokens drops the tokens of an installation, or all with 0.
func (s *Server) forgetGithubTokens(installationID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.githubTokens {
		if installationID == 0 || k.installationID == installationID {
			delete(s.githubTokens, k)
		}
	}
}

// checkGithubProver tells whether whoever chose an app's repository still holds the app (errGithubProver if
// not): after a transfer, the new owner does not keep getting code only the former one could read.
func (s *Server) checkGithubProver(ctx context.Context, a db.App, src githubSource) error {
	u, err := s.store.GetUserByID(ctx, src.UserID)
	if errors.Is(err, sql.ErrNoRows) {
		return errGithubProver
	}
	if err != nil {
		return err
	}
	if allowed, err := s.can(ctx, u, appResource(a), actGithub); err != nil {
		return err
	} else if !allowed || u.Disabled != 0 {
		return errGithubProver
	}
	return nil
}

// githubAppToken is githubToken for an existing app.
func (s *Server) githubAppToken(ctx context.Context, a db.App, src githubSource, permission, level string) (github.RepoToken, error) {
	if err := s.checkGithubProver(ctx, a, src); err != nil {
		return github.RepoToken{}, err
	}
	return s.githubToken(ctx, src, permission, level)
}

// githubHead gives the source at its branch's current commit.
func (s *Server) githubHead(ctx context.Context, src githubSource, token github.RepoToken) (*githubSource, error) {
	sha, err := s.github.BranchHead(ctx, token, src.Branch)
	var e *github.Error
	if errors.As(err, &e) && e.Status == http.StatusNotFound {
		return nil, errGithubBranch
	}
	if err != nil {
		return nil, githubFailure(err)
	}
	src.Repo, src.Commit = token.FullName, sha
	return &src, nil
}

// githubAppHead is githubHead for an existing app.
func (s *Server) githubAppHead(ctx context.Context, a db.App, src githubSource) (*githubSource, error) {
	token, err := s.githubAppToken(ctx, a, src, "contents", "read")
	if err != nil {
		return nil, err
	}
	return s.githubHead(ctx, src, token)
}

// agentIgnoresGithub tells whether a connected node's agent is too old to build an app from GitHub.
func (s *Server) agentIgnoresGithub(nodeID int64) bool {
	live, online := s.nodes.Live(nodeID)
	return online && !live.Github
}

// githubSpec is what a node builds an app from. The token goes only to the node of the app, until the
// version is online.
func (s *Server) githubSpec(ctx context.Context, a db.App, nodeID int64, running bool) (*agentpb.GithubSource, error) {
	src := githubOf(a.Github)
	if src == nil {
		return nil, nil
	}
	spec := &agentpb.GithubSource{Context: src.Context, Dockerfile: src.Dockerfile}
	if !running || a.NodeID != nodeID {
		return spec, nil
	}
	last, err := s.store.LatestAppVersion(ctx, a.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err == nil && last.Generation == a.Generation && last.NodeID == nodeID {
		return spec, nil
	}
	token, err := s.githubAppToken(ctx, a, *src, "contents", "read")
	if err != nil {
		s.logger.Warn("no GitHub token for an app", "app", a.Name, "err", err)
		spec.Error = err.Error()
		return spec, nil
	}
	spec.Token, spec.TarballUrl = token.Token, s.github.TarballURL(token.FullName, src.Commit)
	return spec, nil
}

// useGithubHead points an app at a commit read before the transaction; errAppChanged if it changed meanwhile.
func useGithubHead(ctx context.Context, q *db.Queries, read db.App, src *githubSource) error {
	n, err := q.SetAppGithub(ctx, db.SetAppGithubParams{Github: sealGithub(src), Image: src.image(read.Name), ID: read.ID, Generation: read.Generation, WasRunning: read.Running})
	if err == nil && n == 0 {
		return errAppChanged
	}
	return err
}

// githubEvent is the part of a webhook delivery Forgeyard reads.
type githubEvent struct {
	Action       string `json:"action"`
	Ref          string `json:"ref"`
	Deleted      bool   `json:"deleted"`
	Installation struct {
		ID int64 `json:"id"`
	} `json:"installation"`
	Repository struct {
		ID int64 `json:"id"`
	} `json:"repository"`
	Removed []struct {
		ID int64 `json:"id"`
	} `json:"repositories_removed"`
}

// handleGithubWebhook takes GitHub's deliveries. Anyone can reach it: nothing is parsed before the signature
// is checked, and the work is done after the answer.
func (s *Server) handleGithubWebhook(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	app, err := s.githubApp(ctx)
	if errors.Is(err, errGithubOff) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	hexSig, ok := strings.CutPrefix(r.Header.Get("X-Hub-Signature-256"), "sha256=")
	signature, err := hex.DecodeString(hexSig)
	if !ok || err != nil || len(signature) != sha256.Size {
		writeError(w, http.StatusUnauthorized, "signature invalide")
		return
	}
	// A body is held in memory before its signature can be checked: not for long (GitHub itself gives up after 10
	// seconds), and only a few of the big ones at a time. The others cost no more than any request of the API, so
	// that unfinished ones cannot keep a push out.
	// shortcut: a push of more than 1 MiB can still be kept out by unsigned big bodies, parse it as it comes if it matters.
	if r.ContentLength < 0 || r.ContentLength > maxBodyBytes {
		select {
		case s.githubBigBodies <- struct{}{}:
			defer func() { <-s.githubBigBodies }()
		default:
			writeError(w, http.StatusServiceUnavailable, "trop de requêtes en même temps")
			return
		}
	}
	http.NewResponseController(w).SetReadDeadline(time.Now().Add(10 * time.Second))
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, githubMaxDelivery))
	if errors.As(err, new(*http.MaxBytesError)) {
		writeError(w, http.StatusRequestEntityTooLarge, "requête trop grosse")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "requête invalide")
		return
	}
	mac := hmac.New(sha256.New, []byte(app.WebhookSecret))
	mac.Write(body)
	if !hmac.Equal(mac.Sum(nil), signature) {
		writeError(w, http.StatusUnauthorized, "signature invalide")
		return
	}
	var ev githubEvent
	id := r.Header.Get("X-GitHub-Delivery")
	if id == "" || len(id) > 100 || json.Unmarshal(body, &ev) != nil {
		writeError(w, http.StatusBadRequest, "requête invalide")
		return
	}
	now := time.Now()
	kind := r.Header.Get("X-GitHub-Event")
	n, err := s.store.AddGithubDelivery(ctx, db.AddGithubDeliveryParams{ID: id, ReceivedAt: now.Unix(), Event: kind, Body: string(must(json.Marshal(ev)))})
	if err == nil {
		err = s.store.PruneGithubDeliveries(ctx, now.AddDate(0, -1, 0).Unix())
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if n > 0 {
		go s.handleGithubDelivery(id, kind, ev)
	}
	w.WriteHeader(http.StatusAccepted)
}

// GithubDeliveries handles the deliveries a stopped server had accepted without finishing them.
func (s *Server) GithubDeliveries(ctx context.Context) {
	list, err := s.store.ListGithubDeliveriesToHandle(ctx)
	if err != nil {
		s.logger.Error("reading the GitHub deliveries to handle failed", "err", err)
		return
	}
	for _, d := range list {
		var ev githubEvent
		if err := json.Unmarshal([]byte(d.Body), &ev); err != nil {
			s.logger.Error("reading a GitHub delivery failed", "id", d.ID, "err", err)
			continue
		}
		s.handleGithubDelivery(d.ID, d.Event, ev)
	}
}

// handleGithubDelivery does the work of a delivery, then marks it so that it is never done again: sent again, an
// old push would undo a rollback.
func (s *Server) handleGithubDelivery(id, kind string, ev githubEvent) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	err := s.onGithubEvent(ctx, kind, ev)
	if err == nil {
		err = s.store.GithubDeliveryHandled(ctx, id)
	}
	if err != nil {
		s.logger.Error("handling a GitHub delivery failed", "id", id, "event", kind, "err", err)
	}
}

func (s *Server) onGithubEvent(ctx context.Context, kind string, ev githubEvent) error {
	apps, err := s.store.ListGithubApps(ctx)
	if err != nil {
		return err
	}
	lost := "" // why the repositories are out of reach
	about := func(src *githubSource) bool { return src.RepoID == ev.Repository.ID }
	switch {
	case kind == "push":
		branch, ok := strings.CutPrefix(ev.Ref, "refs/heads/")
		if !ok || ev.Deleted {
			return nil
		}
		var failed error
		for _, a := range apps {
			src := githubOf(a.Github)
			if src == nil || !about(src) || src.Branch != branch {
				continue
			}
			if src.InstallationID != ev.Installation.ID {
				s.githubMoved(ctx, a.ID, src.Branch)
				continue
			}
			failed = errors.Join(failed, s.deployPush(ctx, a.ID, *src))
		}
		return failed
	case kind == "installation" && ev.Action == "deleted":
		lost = "l'app GitHub a été désinstallée"
		about = func(*githubSource) bool { return true }
	case kind == "installation" && ev.Action == "suspend":
		lost = "l'app GitHub a été suspendue sur ce compte"
		about = func(*githubSource) bool { return true }
	case kind == "installation_repositories" && ev.Action == "removed":
		lost = "le dépôt a été retiré de l'app GitHub"
		about = func(src *githubSource) bool {
			for _, r := range ev.Removed {
				if r.ID == src.RepoID {
					return true
				}
			}
			return false
		}
	case kind == "repository" && ev.Action == "deleted":
		lost = "le dépôt GitHub a été supprimé"
	default:
		return nil
	}
	s.forgetGithubTokens(ev.Installation.ID)
	for _, a := range apps {
		if src := githubOf(a.Github); src != nil && src.InstallationID == ev.Installation.ID && about(src) {
			s.appEvent(a.ID, eventWarning, "Plus de déploiement automatique depuis "+src.Repo+" : "+lost)
		}
	}
	return nil
}

// githubMoved says, once a day at most, that an app no longer follows its repository: installed again or given
// to another account, it has another installation, which nobody proved they may use for this app.
func (s *Server) githubMoved(ctx context.Context, appID int64, branch string) {
	msg := "Push sur " + branch + " non déployé : l'app GitHub a été réinstallée ou le dépôt a changé de compte, choisissez de nouveau le dépôt dans la Configuration"
	n, err := s.store.CountAppEventsSince(ctx, db.CountAppEventsSinceParams{AppID: appID, Message: msg, At: time.Now().AddDate(0, 0, -1).Unix()})
	if err != nil {
		s.logger.Error("reading an app's events failed", "app_id", appID, "err", err)
	} else if n == 0 {
		s.appEvent(appID, eventWarning, msg)
	}
}

// deployPush deploys the head of an app's branch after a push. It reads the head itself: deliveries come in
// any order. The app's reservation does not change, so there is no room to check. An error means the push was not handled: it may be sent again.
func (s *Server) deployPush(ctx context.Context, appID int64, pushed githubSource) error {
	ignored := func(why string) {
		s.appEvent(appID, eventWarning, "Push sur "+pushed.Branch+" non déployé : "+why)
	}
	for range 5 {
		a, err := s.store.GetApp(ctx, appID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil // deleted
		}
		if err != nil {
			return err
		}
		src := githubOf(a.Github)
		if !src.same(&pushed) {
			return nil
		}
		owner, err := s.store.GetUserByID(ctx, a.OwnerID)
		switch {
		case err != nil:
			return err
		case owner.AppsSuspended != 0:
			ignored(errSuspended)
			return nil
		case a.CrashSuspended != 0:
			ignored("l'app est suspendue après ses crashs, redéployez-la")
			return nil
		case len(appBinds(a)) > 0 && a.BindAuthorized == 0:
			ignored(errBindRevoked.Error())
			return nil
		case a.Running == 0:
			ignored("l'app est arrêtée")
			return nil
		}
		head, err := s.githubAppHead(ctx, a, *src)
		if err != nil {
			ignored(err.Error())
			return nil
		}
		if head.Commit == src.Commit {
			return nil
		}
		// Stopping, suspending the account and revoking host folders all stop the app: useGithubHead sees it.
		err = s.store.InTx(ctx, func(q *db.Queries) error {
			if err := useGithubHead(ctx, q, a, head); err != nil {
				return err
			}
			if err := q.SetAppDeployment(ctx, db.SetAppDeploymentParams{ID: a.ID}); err != nil {
				return err
			}
			a, err = q.SetAppRunning(ctx, db.SetAppRunningParams{Running: 1, Generation: 1, UpdatedAt: time.Now().Unix(), ID: a.ID})
			return err
		})
		if errors.Is(err, errAppChanged) {
			continue // another push or an edit came in between: look again
		}
		if err != nil {
			return err
		}
		s.appEvent(a.ID, eventInfo, "Push sur "+head.Branch+" : déploiement du commit "+head.shortCommit())
		s.logger.Info("app deployed by a push", "app", a.Name, "repo", head.Repo, "commit", head.Commit)
		s.githubDeploying(a)
		s.push(ctx, a.NodeID)
		return nil
	}
	ignored("l'app change sans arrêt, redéployez-la")
	return nil
}

// githubDeploying shows on GitHub that an app's current generation is being deployed.
func (s *Server) githubDeploying(a db.App) {
	if a.Github != "" {
		s.setGithubState(a.ID, a.Generation, "pending")
	}
}

// setGithubState records how the deployment of a generation goes, and tells GitHub. It reports whether that
// was news.
func (s *Server) setGithubState(appID, generation int64, state string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	n, err := s.store.SetAppGithubState(ctx, db.SetAppGithubStateParams{State: state, ID: appID, Generation: generation})
	if err != nil {
		s.logger.Error("recording a GitHub deployment failed", "app_id", appID, "err", err)
	}
	if n > 0 {
		go s.postGithubStatus(appID)
	}
	return n > 0
}

// postGithubStatus shows an app's current state next to its commit. One at a time, reading the state again,
// so that the last one sent is the right one.
func (s *Server) postGithubStatus(appID int64) {
	s.githubStatusMu.Lock()
	defer s.githubStatusMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a, err := s.store.GetApp(ctx, appID)
	if err != nil {
		return
	}
	src := githubOf(a.Github)
	if src == nil || a.GithubState == "" {
		return
	}
	token, err := s.githubAppToken(ctx, a, *src, "statuses", "write")
	if err == nil {
		// No detail: the end of a build's log would be as public as the repository.
		text := map[string]string{"pending": "Deploying", "success": "Online", "failure": "Deployment failed"}[a.GithubState]
		err = s.github.SetStatus(ctx, token, src.Commit, a.GithubState, "forgeyard/"+a.Name, text, s.storedPublicURL(ctx)+"/#/apps/"+strconv.FormatInt(a.ID, 10))
	}
	if err != nil {
		s.logger.Warn("showing a deployment on GitHub failed", "app", a.Name, "err", err)
	}
}

// deployFailed is told by a node that the deployment of a generation failed.
func (s *Server) deployFailed(nodeID int64, st *agentpb.AppStatus) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	a, err := s.store.GetApp(ctx, st.GetAppId())
	if err != nil || a.NodeID != nodeID || a.Github == "" {
		return
	}
	// Without a previous version, the state "error" has its own event.
	if s.setGithubState(a.ID, st.GetErrorGeneration(), "failure") && st.GetState() != "error" {
		s.appEvent(a.ID, eventError, "Échec du déploiement du commit "+githubOf(a.Github).shortCommit()+" : "+st.GetError())
	}
}

// githubCrashed fails a deployment whose container stops before it was ever ready.
func (s *Server) githubCrashed(appID int64) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if a, err := s.store.GetApp(ctx, appID); err == nil && a.GithubState == "pending" {
		s.setGithubState(a.ID, a.Generation, "failure")
	}
}
