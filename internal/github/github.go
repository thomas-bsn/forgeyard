// Package github is the small part of GitHub's API Forgeyard uses: creating its GitHub App from a manifest,
// signing in a user to see what they can read, short-lived tokens for one repository, and commit statuses.
package github

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// App is a GitHub App's identity and secrets.
type App struct {
	ID            int64  `json:"id"`
	Slug          string `json:"slug"`
	Name          string `json:"name"`
	HTMLURL       string `json:"html_url"`
	ClientID      string `json:"client_id"`
	ClientSecret  string `json:"client_secret"`
	WebhookSecret string `json:"webhook_secret"`
	PEM           string `json:"pem"`
}

// UserToken acts for a user who authorized the app. ExpiresAt is 0 when it does not expire.
type UserToken struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken,omitempty"`
	ExpiresAt    int64  `json:"expiresAt,omitempty"`
}

// Repo is a repository of an installation of the app.
type Repo struct {
	InstallationID int64  `json:"installationId"`
	ID             int64  `json:"id"`
	FullName       string `json:"fullName"`
	Private        bool   `json:"private"`
	DefaultBranch  string `json:"defaultBranch"`
}

// RepoToken acts on one repository of an installation. FullName is the repository's current name.
type RepoToken struct {
	Token     string
	FullName  string
	ExpiresAt time.Time
}

// Error is a refusal by GitHub.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return fmt.Sprintf("GitHub: %d %s", e.Status, e.Message) }

// ErrTokenRefused means a user must authorize the app again.
var ErrTokenRefused = errors.New("GitHub refused the user's token")

// Client talks to GitHub; tests point it at a fake one.
type Client struct {
	HTTP *http.Client
	API  string
	Web  string
}

// NewClient returns a client for github.com.
func NewClient() *Client {
	return &Client{HTTP: &http.Client{Timeout: 10 * time.Second}, API: "https://api.github.com", Web: "https://github.com"}
}

func (c *Client) call(ctx context.Context, method, address, token string, body, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		// Without the address: the one of a manifest conversion holds its code.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("GitHub: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil {
		return fmt.Errorf("GitHub: %w", err)
	}
	if resp.StatusCode >= 300 {
		var e struct {
			Message string `json:"message"`
		}
		json.Unmarshal(raw, &e)
		return &Error{resp.StatusCode, e.Message}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// ConvertManifest finishes the creation of an app: GitHub gives its secrets once, for this code.
func (c *Client) ConvertManifest(ctx context.Context, code string) (App, error) {
	var app App
	err := c.call(ctx, http.MethodPost, c.API+"/app-manifests/"+url.PathEscape(code)+"/conversions", "", nil, &app)
	if err == nil && (app.ID == 0 || app.Slug == "" || app.ClientID == "" || app.ClientSecret == "" || app.WebhookSecret == "") {
		err = errors.New("GitHub: incomplete app")
	}
	if err == nil {
		_, err = app.key()
	}
	return app, err
}

// AuthorizeURL is where a user lets the app see what they can read.
func (c *Client) AuthorizeURL(app App, redirect, state string) string {
	return c.Web + "/login/oauth/authorize?" + url.Values{"client_id": {app.ClientID}, "redirect_uri": {redirect}, "state": {state}}.Encode()
}

// InstallURL is where a user picks the repositories they give the app.
func (c *Client) InstallURL(app App) string {
	return c.Web + "/apps/" + url.PathEscape(app.Slug) + "/installations/new"
}

// ExchangeCode turns the code of an authorization into a token.
func (c *Client) ExchangeCode(ctx context.Context, app App, code, redirect string) (UserToken, error) {
	return c.userToken(ctx, map[string]string{"client_id": app.ClientID, "client_secret": app.ClientSecret, "code": code, "redirect_uri": redirect})
}

// Refresh replaces an expired token; the old refresh token no longer works afterwards.
func (c *Client) Refresh(ctx context.Context, app App, refresh string) (UserToken, error) {
	return c.userToken(ctx, map[string]string{"client_id": app.ClientID, "client_secret": app.ClientSecret, "grant_type": "refresh_token", "refresh_token": refresh})
}

func (c *Client) userToken(ctx context.Context, body map[string]string) (UserToken, error) {
	var out struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
		Error        string `json:"error"` // with a status of 200
	}
	req := c.Web + "/login/oauth/access_token"
	if err := c.call(ctx, http.MethodPost, req, "", body, &out); err != nil {
		return UserToken{}, err
	}
	if out.AccessToken == "" {
		return UserToken{}, fmt.Errorf("%w: %s", ErrTokenRefused, out.Error)
	}
	t := UserToken{AccessToken: out.AccessToken, RefreshToken: out.RefreshToken}
	if out.ExpiresIn > 0 {
		t.ExpiresAt = time.Now().Unix() + out.ExpiresIn
	}
	return t, nil
}

// asUser is call with a user's token, which GitHub may have revoked.
func (c *Client) asUser(ctx context.Context, address, token string, out any) error {
	err := c.call(ctx, http.MethodGet, address, token, nil, out)
	var e *Error
	if errors.As(err, &e) && e.Status == http.StatusUnauthorized {
		return ErrTokenRefused
	}
	return err
}

// Login is the name of the user a token acts for.
func (c *Client) Login(ctx context.Context, token string) (string, error) {
	var u struct {
		Login string `json:"login"`
	}
	return u.Login, c.asUser(ctx, c.API+"/user", token, &u)
}

const perPage = 100

// UserRepos lists the repositories both the user can read and an installation of the app covers.
func (c *Client) UserRepos(ctx context.Context, token string) ([]Repo, error) {
	var installations []int64
	for page := 1; ; page++ {
		var out struct {
			Installations []struct {
				ID          int64      `json:"id"`
				SuspendedAt *time.Time `json:"suspended_at"`
			} `json:"installations"`
		}
		if err := c.asUser(ctx, fmt.Sprintf("%s/user/installations?per_page=%d&page=%d", c.API, perPage, page), token, &out); err != nil {
			return nil, err
		}
		for _, i := range out.Installations {
			if i.SuspendedAt == nil {
				installations = append(installations, i.ID)
			}
		}
		if len(out.Installations) < perPage {
			break
		}
	}
	repos := []Repo{}
	for _, id := range installations {
		for page := 1; ; page++ {
			var out struct {
				Repositories []struct {
					ID            int64  `json:"id"`
					FullName      string `json:"full_name"`
					Private       bool   `json:"private"`
					DefaultBranch string `json:"default_branch"`
				} `json:"repositories"`
			}
			if err := c.asUser(ctx, fmt.Sprintf("%s/user/installations/%d/repositories?per_page=%d&page=%d", c.API, id, perPage, page), token, &out); err != nil {
				return nil, err
			}
			for _, r := range out.Repositories {
				repos = append(repos, Repo{id, r.ID, r.FullName, r.Private, r.DefaultBranch})
			}
			if len(out.Repositories) < perPage {
				break
			}
		}
	}
	return repos, nil
}

func (a App) key() (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(a.PEM))
	if block == nil {
		return nil, errors.New("GitHub: the app's private key is unreadable")
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("GitHub: the app's private key is unreadable")
	}
	rsaKey, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("GitHub: the app's private key is not an RSA one")
	}
	return rsaKey, nil
}

// jwt proves to GitHub that Forgeyard is the app.
func (a App) jwt(now time.Time) (string, error) {
	key, err := a.key()
	if err != nil {
		return "", err
	}
	part := func(v any) string {
		raw, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(raw)
	}
	// A minute back for a clock that is ahead; GitHub takes 10 minutes at most.
	signed := part(map[string]string{"alg": "RS256", "typ": "JWT"}) + "." +
		part(map[string]any{"iat": now.Add(-time.Minute).Unix(), "exp": now.Add(8 * time.Minute).Unix(), "iss": strconv.FormatInt(a.ID, 10)})
	sum := sha256.Sum256([]byte(signed))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signed + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// InstallationToken gives a token for one repository of an installation, with only this permission
// (contents: read, statuses: write…), for an hour.
func (c *Client) InstallationToken(ctx context.Context, app App, installationID, repoID int64, permission, level string) (RepoToken, error) {
	jwt, err := app.jwt(time.Now())
	if err != nil {
		return RepoToken{}, err
	}
	var out struct {
		Token        string    `json:"token"`
		ExpiresAt    time.Time `json:"expires_at"`
		Repositories []struct {
			ID       int64  `json:"id"`
			FullName string `json:"full_name"`
		} `json:"repositories"`
	}
	err = c.call(ctx, http.MethodPost, fmt.Sprintf("%s/app/installations/%d/access_tokens", c.API, installationID), jwt,
		map[string]any{"repository_ids": []int64{repoID}, "permissions": map[string]string{permission: level}}, &out)
	if err != nil {
		return RepoToken{}, err
	}
	if out.Token == "" || len(out.Repositories) != 1 || out.Repositories[0].ID != repoID {
		return RepoToken{}, errors.New("GitHub: the token is not for this repository alone")
	}
	return RepoToken{out.Token, out.Repositories[0].FullName, out.ExpiresAt}, nil
}

// BranchHead is the commit a branch is at now.
func (c *Client) BranchHead(ctx context.Context, t RepoToken, branch string) (string, error) {
	var out struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	err := c.call(ctx, http.MethodGet, c.repoURL(t.FullName)+"/branches/"+url.PathEscape(branch), t.Token, nil, &out)
	if err == nil && out.Commit.SHA == "" {
		err = errors.New("GitHub: a branch without a commit")
	}
	return out.Commit.SHA, err
}

// TarballURL is where the code of a commit is downloaded, with a token for the repository.
func (c *Client) TarballURL(fullName, sha string) string {
	return c.repoURL(fullName) + "/tarball/" + url.PathEscape(sha)
}

// SetStatus shows how a deployment goes next to its commit.
func (c *Client) SetStatus(ctx context.Context, t RepoToken, sha, state, about, description, target string) error {
	return c.call(ctx, http.MethodPost, c.repoURL(t.FullName)+"/statuses/"+url.PathEscape(sha), t.Token,
		map[string]string{"state": state, "context": about, "description": description, "target_url": target}, nil)
}

func (c *Client) repoURL(fullName string) string {
	owner, name, _ := strings.Cut(fullName, "/")
	return c.API + "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name)
}
