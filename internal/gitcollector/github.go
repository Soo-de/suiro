package gitcollector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/Soo-de/suiro/internal/githubapp"
)

// Wire limits.
const (
	maxAnswerBytes  = 1 << 20  // any answer but the tree and the archive
	maxTreeBytes    = 64 << 20 // GitHub lists up to 100,000 entries; each carries a url field
	maxMessageBytes = 200      // GitHub's message in an error text
	maxTrailerBytes = 1 << 20  // gzip padding read after the tar end marker

	defaultAPIURL = "https://api.github.com"
	apiVersion    = "2022-11-28"
	userAgent     = "suiro"
)

// target is the repository one read is about.
type target struct {
	url  string // the registered RepoURL, as the TokenSource knows it
	repo githubapp.Repo
}

// call is one GitHub API request.
type call struct {
	op       string // names the step in errors
	path     string // escaped, below /repos/{owner}/{name}
	query    string
	accept   string
	identity bool   // Accept-Encoding: identity, the body must arrive as sent
	follow   bool   // a 3xx answer goes to the caller instead of being an error
	revision string // set for Resolve: a refusal of it means ErrRevisionNotFound
}

// do sends c with a token and returns the 200 answer (or, for c.follow, a
// 3xx one); the caller closes its body. A 401 or 404 drops the token and
// repeats the call once, since a token can outlive the repository's removal
// from the installation. The answer mapping is in the package doc and the
// errors never hold a token, a URL or a query.
func (r *Reader) do(ctx context.Context, t target, c call) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		tok, err := r.tokens.Token(ctx, t.url, githubapp.Permissions{Contents: githubapp.AccessRead})
		if err != nil {
			return nil, fmt.Errorf("gitcollector: token: %w", err)
		}
		resp, err := r.send(ctx, tok, t.repo, c)
		if err != nil {
			return nil, err
		}
		status := resp.StatusCode
		if status == http.StatusOK || c.follow && isRedirect(status) {
			return resp, nil
		}
		msg := answerMessage(resp.Body, tok.Value())
		_ = resp.Body.Close()
		if rl := githubapp.RateLimitFrom(status, resp.Header, msg, r.now()); rl != nil {
			return nil, rl
		}
		if (status == http.StatusUnauthorized || status == http.StatusNotFound) && attempt == 0 {
			r.tokens.Invalidate(t.url)
			continue
		}
		return nil, statusError(c, status, msg)
	}
}

func isRedirect(status int) bool {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	}
	return false
}

// statusError maps the answer to a refused call.
func statusError(c call, status int, msg string) error {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return ErrAccessDenied
	case c.revision != "" && (status == http.StatusNotFound || status == http.StatusConflict || status == http.StatusUnprocessableEntity):
		return fmt.Errorf("%w: %q", ErrRevisionNotFound, c.revision)
	}
	if msg = clip(msg, maxMessageBytes); msg != "" {
		msg = ": " + msg
	}
	return fmt.Errorf("gitcollector: %s: GitHub answered %d%s", c.op, status, msg)
}

// clip cuts s to at most n bytes on a rune boundary.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// answerMessage reads GitHub's "message" from an error body; "" when there is
// none. A message that holds the token is dropped.
func answerMessage(body io.Reader, token string) string {
	var v struct {
		Message string `json:"message"`
	}
	if json.NewDecoder(io.LimitReader(body, maxAnswerBytes)).Decode(&v) != nil {
		return ""
	}
	if token != "" && strings.Contains(v.Message, token) {
		return ""
	}
	return v.Message
}

// send makes the request for c. Nothing is followed and the error is
// stripped of the URL.
func (r *Reader) send(ctx context.Context, tok githubapp.Token, repo githubapp.Repo, c call) (*http.Response, error) {
	u := r.api + "/repos/" + repo.Owner + "/" + repo.Name + c.path
	if c.query != "" {
		u += "?" + c.query
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, transportError(c.op, err)
	}
	req.Header.Set("Authorization", "Bearer "+tok.Value())
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", c.accept)
	if c.identity {
		req.Header.Set("Accept-Encoding", "identity")
	}
	resp, err := r.hc.Do(req)
	if err != nil {
		return nil, transportError(c.op, err)
	}
	return resp, nil
}

// transportError is err without the *url.Error that quotes the request URL.
func transportError(op string, err error) error {
	for {
		var ue *url.Error
		if !errors.As(err, &ue) {
			break
		}
		err = ue.Err
	}
	return fmt.Errorf("gitcollector: %s: %w", op, err)
}

// download opens the .tar.gz of commit sha; the caller closes it. GitHub
// answers with a redirect to the archive's host, which is fetched by hand,
// once, with no credentials: the token belongs to the API alone.
func (r *Reader) download(ctx context.Context, t target, sha string) (io.ReadCloser, error) {
	const op = "download archive"
	apiPath := "/repos/" + t.repo.Owner + "/" + t.repo.Name + "/tarball/" + sha
	resp, err := r.do(ctx, t, call{op: op, path: "/tarball/" + sha, accept: "application/vnd.github+json", identity: true, follow: true})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusOK {
		return resp.Body, nil
	}
	loc := resp.Header.Get("Location")
	_ = resp.Body.Close()
	if loc == "" {
		return nil, errors.New("gitcollector: archive download: redirect without a location")
	}
	base, err := url.Parse(r.api + apiPath)
	if err != nil {
		return nil, errors.New("gitcollector: archive download: bad API URL")
	}
	u, err := base.Parse(loc)
	if err != nil || u.Host == "" || u.User != nil || !secureScheme(u) {
		return nil, errors.New("gitcollector: archive download: redirect to a location that is not an https URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, transportError(op, err)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept-Encoding", "identity")
	next, err := r.hc.Do(req)
	if err != nil {
		return nil, transportError(op, err)
	}
	if next.StatusCode != http.StatusOK {
		_ = next.Body.Close()
		return nil, fmt.Errorf("gitcollector: archive download answered %d", next.StatusCode)
	}
	return next.Body, nil
}

// escapeRef path-escapes each "/"-separated segment of a branch or tag
// name; false for an empty, "." or ".." segment, which names nothing.
func escapeRef(ref string) (string, bool) {
	segs := strings.Split(ref, "/")
	for i, s := range segs {
		if s == "" || s == "." || s == ".." {
			return "", false
		}
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/"), true
}

// resolveRef asks GitHub which commit ref names now.
func (r *Reader) resolveRef(ctx context.Context, t target, ref string) (string, error) {
	esc, ok := escapeRef(ref)
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrRevisionNotFound, ref)
	}
	resp, err := r.do(ctx, t, call{op: "resolve revision", path: "/commits/" + esc, accept: "application/vnd.github.sha", revision: ref})
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswerBytes+1))
	if err != nil {
		return "", transportError("resolve revision", err)
	}
	sha := strings.TrimSpace(string(body))
	if len(body) > maxAnswerBytes || !isCommitSHA(sha) {
		return "", errors.New("gitcollector: resolve revision: GitHub answered with something that is not a commit SHA")
	}
	return sha, nil
}

// isCommitSHA reports whether s is 40 lowercase hex digits.
func isCommitSHA(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := range len(s) {
		if c := s[i]; c < '0' || c > '9' && c < 'a' || c > 'f' {
			return false
		}
	}
	return true
}

// checkAPIURL returns raw without a trailing "/", or the default. It is
// githubapp's rule for Config.APIURL, which that package does not export.
func checkAPIURL(raw string) (string, error) {
	if raw == "" {
		return defaultAPIURL, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("gitcollector: APIURL is not a valid URL")
	}
	if u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") {
		return "", errors.New("gitcollector: APIURL must be a URL with a host and no user info, query or fragment")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopback(u.Hostname()) {
			return "", errors.New("gitcollector: APIURL must be https (http only for a loopback host)")
		}
	default:
		return "", errors.New("gitcollector: APIURL must be https")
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

// secureScheme accepts https, and http only for a loopback host.
func secureScheme(u *url.URL) bool {
	return u.Scheme == "https" || u.Scheme == "http" && isLoopback(u.Hostname())
}
