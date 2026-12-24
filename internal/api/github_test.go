package api

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thomas-bsn/forgeyard/internal/agentpb"
	"github.com/thomas-bsn/forgeyard/internal/store/db"
)

const (
	hookSecret = "hook-secret"
	publicBase = "https://forgeyard.example.com"
)

// fakeGithub is GitHub's API with two accounts: lea reads acme/shop through installation 1, bob reads
// bob/private through installation 2. Signing in with code "x" gives x's token.
type fakeGithub struct {
	*httptest.Server
	key *rsa.PrivateKey

	mu       sync.Mutex
	heads    map[string]string // repo/branch → commit
	revoked  map[int64]bool    // installations
	statuses []string          // commit state, in order
	scopes   []string          // the bodies of the token requests
}

var fakeRepos = map[string]struct {
	installation, id int64
	name             string
}{"lea": {1, 11, "acme/shop"}, "bob": {2, 22, "bob/private"}}

func newFakeGithub(t *testing.T, server *Server) *fakeGithub {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeGithub{key: key, heads: map[string]string{"acme/shop/main": "aaaaaaaaaa", "bob/private/main": "cccccccccc"}, revoked: map[int64]bool{}}
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, v any) { json.NewEncoder(w).Encode(v) }
	user := func(r *http.Request) string {
		return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer user-")
	}
	mux.HandleFunc("POST /app-manifests/{code}/conversions", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("code") != "manifest-code" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusCreated)
		reply(w, map[string]any{"id": 7, "slug": "forgeyard-f", "name": "Forgeyard F", "html_url": f.URL + "/apps/forgeyard-f", "client_id": "Iv1.x",
			"client_secret": "client-secret", "webhook_secret": hookSecret,
			"pem": string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))})
	})
	mux.HandleFunc("POST /login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		json.NewDecoder(r.Body).Decode(&in)
		who := in["code"] + in["refresh_token"]
		if _, ok := fakeRepos[who]; !ok || in["client_secret"] != "client-secret" {
			reply(w, map[string]string{"error": "bad_verification_code"})
			return
		}
		reply(w, map[string]any{"access_token": "user-" + who, "refresh_token": who, "expires_in": 28800})
	})
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) { reply(w, map[string]string{"login": user(r) + "-gh"}) })
	mux.HandleFunc("GET /user/installations", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]any{"installations": []any{map[string]any{"id": fakeRepos[user(r)].installation}}})
	})
	mux.HandleFunc("GET /user/installations/{id}/repositories", func(w http.ResponseWriter, r *http.Request) {
		repo := fakeRepos[user(r)]
		if itoa(repo.installation) != r.PathValue("id") {
			http.NotFound(w, r)
			return
		}
		reply(w, map[string]any{"repositories": []any{map[string]any{"id": repo.id, "full_name": repo.name, "private": true, "default_branch": "main"}}})
	})
	mux.HandleFunc("POST /app/installations/{id}/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		if !f.signed(r.Header.Get("Authorization")) {
			http.Error(w, "{}", http.StatusUnauthorized)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var in struct {
			RepositoryIDs []int64           `json:"repository_ids"`
			Permissions   map[string]string `json:"permissions"`
		}
		json.Unmarshal(raw, &in)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.scopes = append(f.scopes, string(raw))
		for _, repo := range fakeRepos {
			if itoa(repo.installation) == r.PathValue("id") && !f.revoked[repo.installation] && slices.Equal(in.RepositoryIDs, []int64{repo.id}) {
				token := "ghs-contents-" + repo.name
				if in.Permissions["statuses"] != "" {
					token = "ghs-statuses-" + repo.name
				}
				w.WriteHeader(http.StatusCreated)
				reply(w, map[string]any{"token": token, "expires_at": time.Now().Add(time.Hour), "repositories": []any{map[string]any{"id": repo.id, "full_name": repo.name}}})
				return
			}
		}
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
	})
	mux.HandleFunc("GET /repos/{owner}/{repo}/branches/{branch}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("owner") + "/" + r.PathValue("repo")
		f.mu.Lock()
		defer f.mu.Unlock()
		sha := f.heads[name+"/"+r.PathValue("branch")]
		if sha == "" || r.Header.Get("Authorization") != "Bearer ghs-contents-"+name {
			http.NotFound(w, r)
			return
		}
		reply(w, map[string]any{"commit": map[string]string{"sha": sha}})
	})
	mux.HandleFunc("POST /repos/{owner}/{repo}/statuses/{sha}", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		json.NewDecoder(r.Body).Decode(&in)
		if r.Header.Get("Authorization") != "Bearer ghs-statuses-"+r.PathValue("owner")+"/"+r.PathValue("repo") {
			http.NotFound(w, r)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.statuses = append(f.statuses, r.PathValue("sha")[:2]+" "+in["state"])
		w.WriteHeader(http.StatusCreated)
	})
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	server.github.API, server.github.Web = f.URL, f.URL
	return f
}

// signed checks a JWT of the app as GitHub does.
func (f *fakeGithub) signed(header string) bool {
	parts := strings.Split(strings.TrimPrefix(header, "Bearer "), ".")
	if len(parts) != 3 {
		return false
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	claims, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var c struct {
		Iss      string
		Iat, Exp int64
	}
	json.Unmarshal(claims, &c)
	return rsa.VerifyPKCS1v15(&f.key.PublicKey, 5 /* crypto.SHA256 */, sum[:], sig) == nil && c.Iss == "7" && c.Exp-c.Iat <= 600 && c.Exp > time.Now().Unix()
}

func (f *fakeGithub) head(repoBranch, sha string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.heads[repoBranch] = sha
}

// waitStatuses waits until the commit statuses sent end with these.
func (f *fakeGithub) waitStatuses(t *testing.T, want ...string) {
	t.Helper()
	var got []string
	for range 150 {
		f.mu.Lock()
		got = slices.Clone(f.statuses)
		f.mu.Unlock()
		if len(got) >= len(want) && slices.Equal(got[len(got)-len(want):], want) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("commit statuses %q, want %q at the end", got, want)
}

// deliver sends a webhook delivery, signed with a secret.
func deliver(t *testing.T, base, secret, id, event string, body map[string]any) int {
	t.Helper()
	raw, _ := json.Marshal(body)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(raw)
	req, _ := http.NewRequest(http.MethodPost, base+"/api/github/webhook", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-GitHub-Event", event)
	req.Header.Set("X-GitHub-Delivery", id)
	req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func pushOf(branch string) map[string]any {
	return map[string]any{"ref": "refs/heads/" + branch, "installation": map[string]any{"id": 1}, "repository": map[string]any{"id": 11}}
}

// noRedirect gives the address a page of Forgeyard sends the browser to.
func noRedirect(t *testing.T, c *http.Client, address string) *url.URL {
	t.Helper()
	stay := *c
	stay.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := stay.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	u, err := resp.Location()
	if err != nil {
		t.Fatalf("GET %s: %d, no redirection", address, resp.StatusCode)
	}
	return u
}

func createGithubApp(t *testing.T, base string, admin *http.Client) {
	t.Helper()
	var form struct{ URL, Manifest string }
	if code := postJSON(t, admin, base+"/api/admin/settings/github/manifest", struct{}{}, &form); code != http.StatusOK {
		t.Fatalf("manifest: %d", code)
	}
	u, _ := url.Parse(form.URL)
	noRedirect(t, admin, base+"/api/github/manifest/callback?code=manifest-code&state="+u.Query().Get("state"))
}

func connectGithub(t *testing.T, base string, c *http.Client, who string) {
	t.Helper()
	state := noRedirect(t, c, base+"/api/github/connect").Query().Get("state")
	if u := noRedirect(t, c, base+"/api/github/callback?code="+who+"&state="+state); u.Query().Get("github") != "connected" {
		t.Fatalf("connecting %s: %s", who, u)
	}
}

type githubSetup struct {
	base            string
	server          *Server
	gh              *fakeGithub
	admin, lea, bob *http.Client
	leaUser         db.User
	bobUser         db.User
	node            *fakeAgent
}

func setupGithub(t *testing.T) githubSetup {
	t.Helper()
	ts, server := newTestServerWithHandle(t)
	s := githubSetup{base: ts.URL, server: server, admin: newClient()}
	post(t, s.admin, ts.URL+"/api/setup", setupRequest{Token: testToken, InstanceName: "F", Username: "boss", Password: "a-long-enough-password", PublicURL: publicBase})
	s.gh = newFakeGithub(t, server)
	createGithubApp(t, ts.URL, s.admin)
	s.node = connectFakeAgent(t, ts.URL, server, s.admin, "nas", func(h *agentpb.Hello) { h.Github = true })
	s.lea, s.leaUser = loginAs(t, ts.URL, "lea", server)
	s.bob, s.bobUser = loginAs(t, ts.URL, "bob", server)
	connectGithub(t, ts.URL, s.lea, "lea")
	connectGithub(t, ts.URL, s.bob, "bob")
	return s
}

func shopInput() appInput {
	return appInput{Name: "shop", Port: 80, GitHub: &githubSource{InstallationID: 1, RepoID: 11, Branch: "main"}}
}

func (s githubSetup) create(t *testing.T) (appResponse, string, *agentpb.AppSpec) {
	t.Helper()
	var app appResponse
	if code := postJSON(t, s.lea, s.base+"/api/apps", shopInput(), &app); code != http.StatusCreated {
		t.Fatalf("create: %d", code)
	}
	return app, s.base + "/api/apps/" + itoa(app.ID), s.node.lastSpec(t, app.ID, anySpec)
}

// events waits for an app's event that contains text.
func waitEvent(t *testing.T, c *http.Client, app, text string) {
	t.Helper()
	var events []appEventResponse
	for range 150 {
		events = nil
		get(t, c, app+"/events", &events)
		if slices.ContainsFunc(events, func(e appEventResponse) bool { return strings.Contains(e.Message, text) }) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no event with %q: %+v", text, events)
}

func generation(n int64) func(*agentpb.AppSpec) bool {
	return func(s *agentpb.AppSpec) bool { return s.GetGeneration() == n }
}

func TestCreateGithubApp(t *testing.T) {
	ts, server := newTestServerWithHandle(t)
	admin := newClient()
	post(t, admin, ts.URL+"/api/setup", setupRequest{Token: testToken, InstanceName: "F", Username: "boss", Password: "a-long-enough-password", PublicURL: publicBase})
	newFakeGithub(t, server)
	lea, _ := loginAs(t, ts.URL, "lea", server)
	other := testUser(t, server, "other", "admin")
	manifestURL := ts.URL + "/api/admin/settings/github/manifest"

	if code := postJSON(t, lea, manifestURL, struct{}{}, nil); code != http.StatusForbidden {
		t.Errorf("a member creating the app: %d", code)
	}
	server.store.SetSetting(t.Context(), db.SetSettingParams{Key: settingPublicURL, Value: "http://192.168.1.2:8080"})
	if code := postJSON(t, admin, manifestURL, struct{}{}, nil); code != http.StatusConflict {
		t.Errorf("without a public HTTPS address: %d", code)
	}
	server.store.SetSetting(t.Context(), db.SetSettingParams{Key: settingPublicURL, Value: publicBase})

	var form struct{ URL, Manifest string }
	if code := postJSON(t, admin, manifestURL, map[string]string{"organization": "acme"}, &form); code != http.StatusOK || !strings.Contains(form.URL, "/organizations/acme/settings/apps/new?state=") {
		t.Fatalf("manifest: %d %+v", code, form)
	}
	var manifest struct {
		Hook        struct{ URL string } `json:"hook_attributes"`
		Permissions map[string]string    `json:"default_permissions"`
	}
	json.Unmarshal([]byte(form.Manifest), &manifest)
	if manifest.Hook.URL != publicBase+"/api/github/webhook" || manifest.Permissions["contents"] != "read" || len(manifest.Permissions) != 3 {
		t.Errorf("manifest: %s", form.Manifest)
	}
	u, _ := url.Parse(form.URL)
	callback := ts.URL + "/api/github/manifest/callback?code=manifest-code&state="
	// Someone else's state, an invented one, then the right one, once.
	if to := noRedirect(t, admin, callback+server.newGithubState("github-app", other.ID)); to.Query().Get("github") != "expired" {
		t.Errorf("another admin's state: %s", to)
	}
	if to := noRedirect(t, admin, callback+"invented"); to.Query().Get("github") != "expired" {
		t.Errorf("an invented state: %s", to)
	}
	if to := noRedirect(t, admin, callback+u.Query().Get("state")); to.Query().Get("github") != "" {
		t.Fatalf("callback: %s", to)
	}
	if to := noRedirect(t, admin, callback+u.Query().Get("state")); to.Query().Get("github") != "expired" {
		t.Errorf("the same state again: %s", to)
	}

	resp, err := admin.Get(ts.URL + "/api/admin/settings/github")
	if err != nil {
		t.Fatal(err)
	}
	shown, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	stored, _ := server.store.GetSetting(t.Context(), settingGithubApp)
	if !strings.Contains(string(shown), `"configured":true`) || !strings.HasPrefix(stored, "v1:") {
		t.Errorf("settings %s, stored %.20q", shown, stored)
	}
	for _, secret := range []string{"client-secret", hookSecret, "PRIVATE KEY"} {
		if strings.Contains(string(shown), secret) || strings.Contains(stored, secret) {
			t.Errorf("%s is shown or stored in clear", secret)
		}
	}
	if code := postJSON(t, admin, manifestURL, struct{}{}, nil); code != http.StatusConflict {
		t.Errorf("a second app: %d", code)
	}
}

// Knowing the numbers of someone else's installation and repository gives nothing.
func TestGithubRepoNeedsTheUsersOwnAccess(t *testing.T) {
	s := setupGithub(t)
	var repos []struct{ FullName string }
	if code := get(t, s.lea, s.base+"/api/github/repos", &repos); code != http.StatusOK || len(repos) != 1 || repos[0].FullName != "acme/shop" {
		t.Fatalf("lea's repositories: %d %+v", code, repos)
	}
	for name, src := range map[string]githubSource{
		"bob's repository":                 {InstallationID: 2, RepoID: 22, Branch: "main"},
		"bob's through lea's installation": {InstallationID: 1, RepoID: 22, Branch: "main"},
		"lea's through bob's installation": {InstallationID: 2, RepoID: 11, Branch: "main", UserID: s.bobUser.ID, Repo: "acme/shop", Commit: "x"},
	} {
		in := shopInput()
		in.GitHub = &src
		if code := postJSON(t, s.lea, s.base+"/api/apps", in, nil); code != http.StatusForbidden {
			t.Errorf("%s: %d", name, code)
		}
	}
	if code := postJSON(t, s.admin, s.base+"/api/apps", shopInput(), nil); code != http.StatusConflict {
		t.Errorf("an admin without a GitHub account: %d", code)
	}
	in := shopInput()
	in.GitHub.Branch = "nope"
	if code := postJSON(t, s.lea, s.base+"/api/apps", in, nil); code != http.StatusBadRequest {
		t.Errorf("a branch that does not exist: %d", code)
	}
	for _, bad := range []string{"../x", "a/../../x"} {
		in := shopInput()
		in.GitHub.Context = bad
		if code := postJSON(t, s.lea, s.base+"/api/apps", in, nil); code != http.StatusBadRequest {
			t.Errorf("folder %s: %d", bad, code)
		}
	}
	// A link made by someone else does not connect their GitHub account to the user who follows it.
	state := noRedirect(t, s.bob, s.base+"/api/github/connect").Query().Get("state")
	if to := noRedirect(t, s.lea, s.base+"/api/github/callback?code=bob&state="+state); to.Query().Get("github") != "expired" {
		t.Errorf("another user's state: %s", to)
	}

	// The role on the app does not give access to a repository either, and only an owner chooses it.
	app, base, _ := s.create(t)
	giveRole(t, s.server, "app", app.ID, s.bobUser, "contributor")
	in = appInput{Port: 80, GitHub: &githubSource{InstallationID: 2, RepoID: 22, Branch: "main"}}
	if code := putJSON(t, s.bob, base, in, nil); code != http.StatusForbidden {
		t.Errorf("a contributor changing the repository: %d", code)
	}
	in = appInput{Port: 81, GitHub: app.GitHub}
	if code := putJSON(t, s.bob, base, in, nil); code != http.StatusOK {
		t.Errorf("a contributor changing the port: %d", code)
	}
	if code := putJSON(t, s.admin, base, appInput{Port: 80, GitHub: &githubSource{InstallationID: 1, RepoID: 11, Branch: "dev"}}, nil); code != http.StatusConflict {
		t.Errorf("an admin without access choosing a branch: %d", code)
	}
}

func TestGithubPushDeploys(t *testing.T) {
	s := setupGithub(t)
	app, base, first := s.create(t)
	src := first.GetGithub()
	if src.GetToken() != "ghs-contents-acme/shop" || src.GetTarballUrl() != s.gh.URL+"/repos/acme/shop/tarball/aaaaaaaaaa" || src.GetDockerfile() != "Dockerfile" || !first.GetRunning() {
		t.Fatalf("first spec: %v", first)
	}
	if app.GitHub.Commit != "aaaaaaaaaa" || app.GitHub.Repo != "acme/shop" {
		t.Fatalf("app: %+v", app.GitHub)
	}
	s.gh.waitStatuses(t, "aa pending")
	v1 := s.node.online(t, s.lea, base, first, "sha256:111", count(1))[0]
	s.gh.waitStatuses(t, "aa pending", "aa success")
	// The app is online: its node needs no token any more.
	if d, err := s.server.desiredState(t.Context(), s.node.nodeID); err != nil || d.Apps[0].GetGithub().GetToken() != "" {
		t.Errorf("token given to a node with nothing to build: %v %v", d, err)
	}

	// Refused or without effect: a wrong signature, another branch, a tag, a deleted branch, another repository.
	s.gh.head("acme/shop/main", "bbbbbbbbbb")
	if code := deliver(t, s.base, "wrong", "d0", "push", pushOf("main")); code != http.StatusUnauthorized {
		t.Fatalf("wrong signature: %d", code)
	}
	deliver(t, s.base, hookSecret, "d1", "push", pushOf("dev"))
	tag, deleted, elsewhere := pushOf("main"), pushOf("main"), pushOf("main")
	tag["ref"], deleted["deleted"], elsewhere["installation"] = "refs/tags/main", true, map[string]any{"id": 2}
	deliver(t, s.base, hookSecret, "d2", "push", tag)
	deliver(t, s.base, hookSecret, "d3", "push", deleted)
	deliver(t, s.base, hookSecret, "d4", "push", elsewhere)
	time.Sleep(200 * time.Millisecond)
	var now appResponse
	if get(t, s.lea, base, &now); now.GitHub.Commit != "aaaaaaaaaa" {
		t.Fatalf("deployed by a delivery about something else: %+v", now.GitHub)
	}

	if code := deliver(t, s.base, hookSecret, "d5", "push", pushOf("main")); code != http.StatusAccepted {
		t.Fatalf("push: %d", code)
	}
	second := s.node.lastSpec(t, app.ID, generation(first.GetGeneration()+1))
	if second.GetImage() == first.GetImage() || !strings.HasSuffix(second.GetGithub().GetTarballUrl(), "/bbbbbbbbbb") {
		t.Fatalf("second spec: %v", second)
	}
	waitEvent(t, s.lea, base, "Push sur main : déploiement du commit bbbbbbb")

	// Its build fails: GitHub and the events say so, the previous version still serves.
	send := func(st *agentpb.AppStatus) {
		s.node.stream.Send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_AppStatuses{AppStatuses: &agentpb.AppStatuses{Apps: []*agentpb.AppStatus{st}}}})
	}
	send(&agentpb.AppStatus{AppId: app.ID, State: "running", Error: "stale", ErrorGeneration: first.GetGeneration()})
	send(&agentpb.AppStatus{AppId: app.ID, State: "running", Error: "make failed", ErrorGeneration: second.GetGeneration()})
	s.gh.waitStatuses(t, "bb pending", "bb failure")
	waitEvent(t, s.lea, base, "Échec du déploiement du commit bbbbbbb : make failed")

	// The next one goes online; then back to the first version, by its commit.
	s.gh.head("acme/shop/main", "dddddddddd")
	deliver(t, s.base, hookSecret, "d6", "push", pushOf("main"))
	third := s.node.lastSpec(t, app.ID, generation(second.GetGeneration()+1))
	list := s.node.online(t, s.lea, base, third, "sha256:333", count(2))
	if list[0].GitHub.Commit != "dddddddddd" || list[1].GitHub.Commit != "aaaaaaaaaa" || !list[0].Built {
		t.Fatalf("versions: %+v", list)
	}
	if code := postJSON(t, s.lea, base+"/versions/"+itoa(v1.ID)+"/restore", struct{}{}, nil); code != http.StatusOK {
		t.Fatalf("restore: %d", code)
	}
	back := s.node.lastSpec(t, app.ID, generation(third.GetGeneration()+1))
	if back.GetBuiltImage() != "sha256:111" || back.GetImage() != first.GetImage() || !strings.HasSuffix(back.GetGithub().GetTarballUrl(), "/aaaaaaaaaa") {
		t.Fatalf("restored: %v", back)
	}
	// Editing the rest keeps that commit. A delivery sent again does not undo the rollback; a new push does.
	putJSON(t, s.lea, base, appInput{Port: 8080, GitHub: &githubSource{InstallationID: 1, RepoID: 11, Branch: "main"}}, &now)
	if now.GitHub.Commit != "aaaaaaaaaa" || now.Port != 8080 {
		t.Fatalf("edited: %+v", now.GitHub)
	}
	deliver(t, s.base, hookSecret, "d6", "push", pushOf("main"))
	time.Sleep(200 * time.Millisecond)
	if get(t, s.lea, base, &now); now.GitHub.Commit != "aaaaaaaaaa" {
		t.Fatal("a repeated delivery deployed again")
	}
	s.gh.head("acme/shop/main", "eeeeeeeeee")
	deliver(t, s.base, hookSecret, "d7", "push", pushOf("main"))
	if last := s.node.lastSpec(t, app.ID, generation(back.GetGeneration()+2)); !strings.HasSuffix(last.GetGithub().GetTarballUrl(), "/eeeeeeeeee") || last.GetBuiltImage() != "" {
		t.Fatalf("a push after going back: %v", last)
	}

	s.gh.mu.Lock()
	defer s.gh.mu.Unlock()
	for _, scope := range s.gh.scopes {
		if scope != `{"permissions":{"contents":"read"},"repository_ids":[11]}` && scope != `{"permissions":{"statuses":"write"},"repository_ids":[11]}` {
			t.Errorf("a token for too much: %s", scope)
		}
	}
}

// Many pushes at once, in any order, end on the branch's head.
func TestGithubPushesAtOnce(t *testing.T) {
	s := setupGithub(t)
	_, base, _ := s.create(t)
	go func() { // the node reads its states, or the server waits for it
		for {
			if _, err := s.node.stream.Recv(); err != nil {
				return
			}
		}
	}()
	for i := range 6 {
		s.gh.head("acme/shop/main", fmt.Sprintf("%010d", i))
		deliver(t, s.base, hookSecret, "p"+itoa(int64(i)), "push", pushOf("main")) // answered before it is handled
	}
	var now appResponse
	for range 150 {
		if get(t, s.lea, base, &now); now.GitHub.Commit == "0000000005" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	if get(t, s.lea, base, &now); now.GitHub.Commit != "0000000005" {
		t.Fatalf("ended on %s", now.GitHub.Commit)
	}
}

func TestGithubPushNotDeployed(t *testing.T) {
	s := setupGithub(t)
	app, base, _ := s.create(t)
	s.gh.head("acme/shop/main", "bbbbbbbbbb")
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.server.store.DB.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	id := 0
	refused := func(why string) {
		t.Helper()
		id++
		deliver(t, s.base, hookSecret, "n"+itoa(int64(id)), "push", pushOf("main"))
		waitEvent(t, s.lea, base, "Push sur main non déployé : "+why)
		var a appResponse
		if get(t, s.lea, base, &a); a.GitHub.Commit != "aaaaaaaaaa" {
			t.Fatalf("%s: deployed anyway", why)
		}
	}
	postJSON(t, s.lea, base+"/stop", struct{}{}, nil)
	refused("l'app est arrêtée")
	exec(`UPDATE apps SET crash_suspended = 1`)
	refused("l'app est suspendue après ses crashs")
	exec(`UPDATE apps SET crash_suspended = 0, running = 1`)
	exec(`UPDATE users SET apps_suspended = 1 WHERE id = ?`, s.leaUser.ID)
	refused("les apps de ce compte sont suspendues")
	if code := postJSON(t, s.lea, base+"/redeploy", struct{}{}, nil); code != http.StatusForbidden {
		t.Errorf("redeploying a suspended account's app: %d", code)
	}
	exec(`UPDATE users SET apps_suspended = 0`)
	exec(`UPDATE apps SET bind_mounts = '[{"source":"/srv","target":"/srv"}]', bind_authorized = 0`)
	refused(errBindRevoked.Error())
	exec(`UPDATE apps SET bind_mounts = '[]'`)

	removed := map[string]any{"action": "removed", "installation": map[string]any{"id": 1}, "repositories_removed": []any{map[string]any{"id": 11}}}
	deliver(t, s.base, hookSecret, "r1", "installation_repositories", removed)
	waitEvent(t, s.lea, base, "le dépôt a été retiré")
	deliver(t, s.base, hookSecret, "r2", "repository", map[string]any{"action": "deleted", "installation": map[string]any{"id": 1}, "repository": map[string]any{"id": 11}})
	waitEvent(t, s.lea, base, "le dépôt GitHub a été supprimé")
	s.gh.mu.Lock()
	s.gh.revoked[1] = true
	s.gh.mu.Unlock()
	deliver(t, s.base, hookSecret, "r3", "installation", map[string]any{"action": "deleted", "installation": map[string]any{"id": 1}})
	waitEvent(t, s.lea, base, "désinstallée")
	refused("GitHub refuse l'accès au dépôt")
	var e errorResponse
	if code := postJSON(t, s.lea, base+"/redeploy", struct{}{}, &e); code != http.StatusConflict || !strings.Contains(e.Error, "GitHub refuses access") {
		t.Errorf("redeploying without the installation: %d %q", code, e.Error)
	}
	s.gh.mu.Lock()
	s.gh.revoked[1] = false
	s.gh.mu.Unlock()

	// Given to bob, who cannot read lea's repository: her code stops coming.
	if code := postJSON(t, s.lea, base+"/transfer", transferInput{UserID: s.bobUser.ID}, nil); code != http.StatusOK {
		t.Fatalf("transfer: %d", code)
	}
	s.lea = s.bob
	refused("la personne qui a choisi ce dépôt n'est plus propriétaire")
	if code := postJSON(t, s.bob, base+"/redeploy", struct{}{}, nil); code != http.StatusConflict {
		t.Errorf("the new owner redeploying: %d", code)
	}
	if d, err := s.server.desiredState(t.Context(), s.node.nodeID); err != nil || d.Apps[0].GetGithub().GetToken() != "" || d.Apps[0].GetGithub().GetError() == "" {
		t.Errorf("token after the transfer of %d: %v %v", app.ID, d, err)
	}
	// Bob still edits the rest. Once he can read the repository, saving takes it over.
	var now appResponse
	if code := putJSON(t, s.bob, base, appInput{Port: 81, GitHub: app.GitHub}, &now); code != http.StatusOK || now.GitHub.UserID != s.leaUser.ID || now.GitHub.Commit != "aaaaaaaaaa" {
		t.Errorf("bob editing the port: %d %+v", code, now.GitHub)
	}
	connectGithub(t, s.base, s.bob, "lea") // an account that reads acme/shop
	if code := putJSON(t, s.bob, base, appInput{Port: 81, GitHub: app.GitHub}, &now); code != http.StatusOK || now.GitHub.UserID != s.bobUser.ID || now.GitHub.Commit != "bbbbbbbbbb" {
		t.Errorf("bob choosing the repository again: %d %+v", code, now.GitHub)
	}
}

func TestGithubRedeployTakesTheHead(t *testing.T) {
	s := setupGithub(t)
	app, base, first := s.create(t)
	s.gh.head("acme/shop/main", "bbbbbbbbbb")
	if code := postJSON(t, s.lea, base+"/redeploy", struct{}{}, nil); code != http.StatusOK {
		t.Fatalf("redeploy: %d", code)
	}
	if spec := s.node.lastSpec(t, app.ID, generation(first.GetGeneration()+1)); !strings.HasSuffix(spec.GetGithub().GetTarballUrl(), "/bbbbbbbbbb") {
		t.Fatalf("spec: %v", spec)
	}
	// Starting it again runs the commit it was on.
	postJSON(t, s.lea, base+"/stop", struct{}{}, nil)
	s.gh.head("acme/shop/main", "dddddddddd")
	postJSON(t, s.lea, base+"/start", struct{}{}, nil)
	if spec := s.node.lastSpec(t, app.ID, generation(first.GetGeneration()+2)); !strings.HasSuffix(spec.GetGithub().GetTarballUrl(), "/bbbbbbbbbb") {
		t.Fatalf("started: %v", spec)
	}
	// It stops before it was ever ready.
	for _, state := range []string{"creating", "exited"} {
		s.node.stream.Send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_AppStatuses{AppStatuses: &agentpb.AppStatuses{Apps: []*agentpb.AppStatus{{AppId: app.ID, State: state, ExitCode: 1}}}}})
	}
	s.gh.waitStatuses(t, "bb failure")
}

func TestGithubNeedsARecentAgent(t *testing.T) {
	s := setupGithub(t)
	app, base, _ := s.create(t)
	old := connectFakeAgent(t, s.base, s.server, s.admin, "pi")
	in := shopInput()
	in.Name = "other"
	// Among the two nodes, only the one that can build it is chosen.
	var other appResponse
	if code := postJSON(t, s.lea, s.base+"/api/apps", in, &other); code != http.StatusCreated || other.NodeID != s.node.nodeID {
		t.Fatalf("placed on %d: %d", other.NodeID, code)
	}
	if code := postJSON(t, s.admin, s.base+"/api/admin/apps/"+itoa(app.ID)+"/move", map[string]any{"nodeId": old.nodeID}, nil); code != http.StatusConflict {
		t.Errorf("moving to an old agent: %d", code)
	}
	// Its node goes back to an older agent, which would look for the image's name on Docker Hub.
	if _, err := s.server.store.DB.Exec(`UPDATE apps SET node_id = ? WHERE id = ?`, old.nodeID, app.ID); err != nil {
		t.Fatal(err)
	}
	d, err := s.server.desiredState(t.Context(), old.nodeID)
	if err != nil || d.Apps[0].GetRunning() {
		t.Errorf("given to an old agent: %v %v", d, err)
	}
	var now appResponse
	if get(t, s.lea, base, &now); now.State != "error" || now.Error != errAgentGithub {
		t.Errorf("state: %s %q", now.State, now.Error)
	}
}

func TestGithubTokenIsRefreshed(t *testing.T) {
	s := setupGithub(t)
	expire := func(refresh string) {
		t.Helper()
		sealed, _ := s.server.secrets.Encrypt(`{"accessToken":"old","refreshToken":"`+refresh+`","expiresAt":1}`, githubUserLabel)
		if err := s.server.store.PutGithubUser(t.Context(), db.PutGithubUserParams{UserID: s.leaUser.ID, Login: "lea-gh", TokenSealed: sealed}); err != nil {
			t.Fatal(err)
		}
	}
	expire("lea")
	if code := get(t, s.lea, s.base+"/api/github/repos", nil); code != http.StatusOK {
		t.Errorf("an expired token: %d", code)
	}
	expire("revoked")
	if code := get(t, s.lea, s.base+"/api/github/repos", nil); code != http.StatusConflict {
		t.Errorf("a revoked one: %d", code)
	}
}

func TestGithubWebhookLimits(t *testing.T) {
	s := setupGithub(t)
	req, _ := http.NewRequest(http.MethodPost, s.base+"/api/github/webhook", io.LimitReader(zeros{}, githubMaxDelivery+1))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Hub-Signature-256", "sha256="+strings.Repeat("0", 64))
	resp, err := http.DefaultClient.Do(req)
	if err == nil {
		resp.Body.Close()
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Errorf("a huge body: %d", resp.StatusCode)
		}
	}
	if code := deliver(t, s.base, hookSecret, "", "push", pushOf("main")); code != http.StatusBadRequest {
		t.Errorf("without a delivery number: %d", code)
	}
}

// Unfinished bodies from anyone, big or small, do not keep a signed push out.
func TestGithubWebhookUnfinishedBodies(t *testing.T) {
	s := setupGithub(t)
	for i := range 40 {
		length := githubMaxDelivery
		if i%2 == 0 {
			length = 1000
		}
		conn, err := net.Dial("tcp", strings.TrimPrefix(s.base, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		fmt.Fprintf(conn, "POST /api/github/webhook HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nX-Hub-Signature-256: sha256=%s\r\nContent-Length: %d\r\n\r\n{", strings.Repeat("0", 64), length)
	}
	time.Sleep(200 * time.Millisecond) // let the server start reading them
	if code := deliver(t, s.base, hookSecret, "d1", "push", pushOf("main")); code != http.StatusAccepted {
		t.Fatalf("a signed push: %d", code)
	}
}

// A delivery the server accepted but never handled is handled at its next start, or when GitHub sends it again.
func TestGithubDeliveryNotHandled(t *testing.T) {
	s := setupGithub(t)
	app, _, first := s.create(t)
	body, _ := json.Marshal(pushOf("main"))
	lose := func(id string) {
		t.Helper()
		if _, err := s.server.store.AddGithubDelivery(t.Context(), db.AddGithubDeliveryParams{ID: id, ReceivedAt: time.Now().Unix(), Event: "push", Body: string(body)}); err != nil {
			t.Fatal(err)
		}
	}
	lose("lost1")
	s.gh.head("acme/shop/main", "bbbbbbbbbb")
	s.server.GithubDeliveries(t.Context())
	if spec := s.node.lastSpec(t, app.ID, generation(first.GetGeneration()+1)); !strings.HasSuffix(spec.GetGithub().GetTarballUrl(), "/bbbbbbbbbb") {
		t.Fatalf("at the next start: %v", spec)
	}
	lose("lost2")
	s.gh.head("acme/shop/main", "dddddddddd")
	deliver(t, s.base, hookSecret, "lost2", "push", pushOf("main"))
	if spec := s.node.lastSpec(t, app.ID, generation(first.GetGeneration()+2)); !strings.HasSuffix(spec.GetGithub().GetTarballUrl(), "/dddddddddd") {
		t.Fatalf("sent again: %v", spec)
	}
	for range 100 {
		if left, err := s.server.store.ListGithubDeliveriesToHandle(t.Context()); err != nil {
			t.Fatal(err)
		} else if len(left) == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("deliveries still to handle")
}

// Once its generation is online, a commit stays deployed on GitHub: a later error is not the deployment's.
func TestGithubStatusIsFinalOnceOnline(t *testing.T) {
	s := setupGithub(t)
	app, base, first := s.create(t)
	s.node.online(t, s.lea, base, first, "sha256:111", count(1))
	s.gh.waitStatuses(t, "aa pending", "aa success")
	s.node.stream.Send(&agentpb.AgentMessage{Msg: &agentpb.AgentMessage_AppStatuses{AppStatuses: &agentpb.AppStatuses{Apps: []*agentpb.AppStatus{
		{AppId: app.ID, State: "running", Error: "docker is busy", ErrorGeneration: first.GetGeneration()}}}}})
	time.Sleep(300 * time.Millisecond)
	s.gh.waitStatuses(t, "aa pending", "aa success")
	var events []appEventResponse
	if get(t, s.lea, base+"/events", &events); strings.Contains(fmt.Sprint(events), "Échec du déploiement") {
		t.Fatalf("events: %+v", events)
	}
}

// After the GitHub App is installed again or the repository transferred, pushes come from another
// installation: the app says it, once, and does not deploy.
func TestGithubPushFromAnotherInstallation(t *testing.T) {
	s := setupGithub(t)
	_, base, _ := s.create(t)
	s.gh.head("acme/shop/main", "bbbbbbbbbb")
	moved := pushOf("main")
	moved["installation"] = map[string]any{"id": 2}
	deliver(t, s.base, hookSecret, "m1", "push", moved)
	waitEvent(t, s.lea, base, "l'app GitHub a été réinstallée")
	deliver(t, s.base, hookSecret, "m2", "push", moved)
	time.Sleep(300 * time.Millisecond)
	var events []appEventResponse
	var now appResponse
	get(t, s.lea, base+"/events", &events)
	if get(t, s.lea, base, &now); now.GitHub.Commit != "aaaaaaaaaa" || strings.Count(fmt.Sprint(events), "réinstallée") != 1 {
		t.Fatalf("%+v %+v", now.GitHub, events)
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }
