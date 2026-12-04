package githubapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultAPIURL    = "https://api.github.com"
	defaultHost      = "github.com"
	apiVersion       = "2022-11-28"
	userAgent        = "suiro"
	refreshMargin    = 5 * time.Minute
	maxResponseBytes = 1 << 20
	maxMessageBytes  = 200
)

// Config configures a Client.
type Config struct {
	AppID      string           // JWT "iss" (client ID or numeric app ID, sent as a JSON string); required
	Signer     Signer           // required
	APIURL     string           // "" = https://api.github.com; GHES "https://HOST/api/v3"; https only, http only for a loopback host
	Host       string           // host[:port] that repository URLs must name; "" = "github.com"; normalized like a repository host
	HTTPClient *http.Client     // nil = 30 s timeout; redirects are never followed
	Now        func() time.Time // nil = time.Now
}

// Client is a TokenSource backed by the GitHub REST API. It is safe for
// concurrent use.
type Client struct {
	appID  string
	signer Signer
	api    string // no trailing "/"
	host   string
	hc     *http.Client
	now    func() time.Time

	mu    sync.Mutex
	cache map[cacheKey]Token
}

type cacheKey struct {
	repo  string
	perms Permissions
}

// NewClient validates cfg and returns a Client.
func NewClient(cfg Config) (*Client, error) {
	if cfg.AppID == "" {
		return nil, errors.New("githubapp: AppID is required")
	}
	if cfg.Signer == nil {
		return nil, errors.New("githubapp: Signer is required")
	}
	api, err := checkAPIURL(cfg.APIURL)
	if err != nil {
		return nil, err
	}
	c := &Client{
		appID:  cfg.AppID,
		signer: cfg.Signer,
		api:    api,
		now:    cfg.Now,
		cache:  map[cacheKey]Token{},
	}
	host := cfg.Host
	if host == "" {
		host = defaultHost
	}
	// Same rules as the host of a repository URL, so the two compare equal.
	if c.host, err = parseHost(host); err != nil {
		return nil, fmt.Errorf("githubapp: Config.Host: %w", err)
	}
	if c.now == nil {
		c.now = time.Now
	}
	hc := &http.Client{Timeout: 30 * time.Second}
	if cfg.HTTPClient != nil {
		cp := *cfg.HTTPClient
		hc = &cp
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c.hc = hc
	return c, nil
}

// checkAPIURL returns raw without a trailing "/", or the default.
func checkAPIURL(raw string) (string, error) {
	if raw == "" {
		return defaultAPIURL, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("githubapp: APIURL is not a valid URL")
	}
	if u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") {
		return "", errors.New("githubapp: APIURL must be a URL with a host and no user info, query or fragment")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopback(u.Hostname()) {
			return "", errors.New("githubapp: APIURL must be https (http only for a loopback host)")
		}
	default:
		return "", errors.New("githubapp: APIURL must be https")
	}
	return strings.TrimRight(u.Scheme+"://"+u.Host+u.EscapedPath(), "/"), nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Token implements TokenSource.
func (c *Client) Token(ctx context.Context, repoURL string, perms Permissions) (Token, error) {
	if err := checkPerms(perms); err != nil {
		return Token{}, err
	}
	repo, err := ParseRepoURL(repoURL)
	if err != nil {
		return Token{}, err
	}
	if repo.Host != c.host {
		return Token{}, fmt.Errorf("githubapp: repository host %q is not %q", repo.Host, c.host)
	}
	key := cacheKey{repo.URL(), perms}
	if tok, ok := c.cached(key); ok {
		return tok, nil
	}
	// GitHub is called outside the lock; concurrent misses each mint.
	tok, err := c.mint(ctx, repo, perms)
	if err != nil {
		return Token{}, err
	}
	if tok.ExpiresAt.Sub(c.now()) > refreshMargin {
		c.mu.Lock()
		c.cache[key] = tok
		c.mu.Unlock()
	}
	return tok, nil
}

// cached returns the entry for key while more than refreshMargin is left.
func (c *Client) cached(key cacheKey) (Token, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	tok, ok := c.cache[key]
	if !ok {
		return Token{}, false
	}
	if tok.ExpiresAt.Sub(c.now()) <= refreshMargin {
		delete(c.cache, key)
		return Token{}, false
	}
	return tok, true
}

// Invalidate implements TokenSource.
func (c *Client) Invalidate(repoURL string) {
	repo, err := ParseRepoURL(repoURL)
	if err != nil {
		return
	}
	canonical := repo.URL()
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.cache {
		if k.repo == canonical {
			delete(c.cache, k)
		}
	}
}

func checkPerms(p Permissions) error {
	if p == (Permissions{}) {
		return errors.New("githubapp: no permissions asked")
	}
	for _, a := range []Access{p.Contents, p.PullRequests} {
		if a != "" && a != AccessRead {
			return fmt.Errorf("githubapp: permission %q is not allowed, only %q", a, AccessRead)
		}
	}
	return nil
}

// mint looks up the installation and exchanges it for a token.
func (c *Client) mint(ctx context.Context, repo Repo, perms Permissions) (Token, error) {
	if err := ctx.Err(); err != nil {
		return Token{}, err
	}
	jwt, err := appJWT(ctx, c.signer, c.appID, c.now())
	if err != nil {
		return Token{}, err
	}

	res, err := c.do(ctx, http.MethodGet, "/repos/"+repo.Owner+"/"+repo.Name+"/installation", jwt, nil)
	if err != nil {
		return Token{}, err
	}
	switch {
	case res.status == http.StatusOK:
	case res.status == http.StatusNotFound && res.rate == nil:
		return Token{}, ErrNotInstalled
	default:
		return Token{}, res.failure("installation lookup")
	}
	var inst struct {
		ID          int64           `json:"id"`
		SuspendedAt json.RawMessage `json:"suspended_at"`
	}
	if err := json.Unmarshal(res.body, &inst); err != nil || inst.ID <= 0 {
		return Token{}, errors.New("githubapp: installation lookup answered without a usable id")
	}
	if s := bytes.TrimSpace(inst.SuspendedAt); len(s) > 0 && string(s) != "null" {
		return Token{}, ErrSuspended
	}

	body, err := json.Marshal(tokenRequest{
		Repositories: []string{repo.Name},
		Permissions:  permissionsBody(perms),
	})
	if err != nil {
		return Token{}, fmt.Errorf("githubapp: encode token request: %w", err)
	}
	res, err = c.do(ctx, http.MethodPost, "/app/installations/"+strconv.FormatInt(inst.ID, 10)+"/access_tokens", jwt, body)
	if err != nil {
		return Token{}, err
	}
	if res.rate == nil {
		switch {
		case res.status == http.StatusNotFound || res.status == http.StatusUnprocessableEntity:
			return Token{}, ErrNotInstalled
		case res.status == http.StatusForbidden && strings.Contains(strings.ToLower(res.message), "suspended"):
			return Token{}, ErrSuspended
		}
	}
	if res.status != http.StatusCreated {
		return Token{}, res.failure("token request")
	}
	var out struct {
		Token     string `json:"token"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.Unmarshal(res.body, &out); err != nil {
		return Token{}, errors.New("githubapp: token answer is not valid JSON")
	}
	if out.Token == "" {
		return Token{}, errors.New("githubapp: token answer has an empty token")
	}
	exp, err := time.Parse(time.RFC3339, out.ExpiresAt)
	if err != nil {
		return Token{}, errors.New("githubapp: token answer has a missing or invalid expires_at")
	}
	if !exp.After(c.now()) {
		return Token{}, errors.New("githubapp: token answer has an expires_at in the past")
	}
	return NewToken(out.Token, repo.URL(), exp), nil
}

type tokenRequest struct {
	Repositories []string        `json:"repositories"`
	Permissions  permissionsBody `json:"permissions"`
}

type permissionsBody struct {
	Contents     Access `json:"contents,omitempty"`
	PullRequests Access `json:"pull_requests,omitempty"`
}

type response struct {
	status  int
	body    []byte
	message string
	rate    *RateLimitError
}

// failure describes an unexpected answer: a rate limit, or the status with
// GitHub's message cut to maxMessageBytes.
func (r *response) failure(op string) error {
	if r.rate != nil {
		return r.rate
	}
	if r.message == "" {
		return fmt.Errorf("githubapp: %s failed with status %d", op, r.status)
	}
	return fmt.Errorf("githubapp: %s failed with status %d: %s", op, r.status, r.message)
}

// do sends one authenticated request to the API and reads at most
// maxResponseBytes of the answer.
func (c *Client) do(ctx context.Context, method, path, jwt string, body []byte) (*response, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.api+path, rd)
	if err != nil {
		return nil, fmt.Errorf("githubapp: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", userAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		// The transport error names the URL only, never a header.
		return nil, fmt.Errorf("githubapp: %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	arrived := c.now()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("githubapp: read answer to %s %s: %w", method, path, err)
	}
	res := &response{status: resp.StatusCode, body: raw}
	var m struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &m) == nil {
		res.message = cutBytes(m.Message, maxMessageBytes)
	}
	res.rate = RateLimitFrom(resp.StatusCode, resp.Header, res.message, arrived)
	return res, nil
}

// cutBytes cuts s to at most n bytes without splitting a UTF-8 sequence.
func cutBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}
