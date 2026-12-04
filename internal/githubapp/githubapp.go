package githubapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// Signer signs with the GitHub App's private key without exposing it. The
// key file mounted from a Secret is read by FileSigner; a KMS-backed signer
// can replace it later without changing callers.
type Signer interface {
	// Sign returns the RSASSA-PKCS1-v1_5 signature of a 32-byte SHA-256
	// digest, the RS256 signature GitHub verifies on the app JWT. It
	// rejects digests of any other length.
	Sign(ctx context.Context, digest []byte) ([]byte, error)
}

// TokenSource hands out read-only installation tokens, each limited to one
// repository. Only git-collector holds one.
type TokenSource interface {
	// Token returns a token for repoURL with at least 5 minutes left,
	// reusing a cached one when it can. It fails with ErrNotInstalled,
	// ErrSuspended, *RateLimitError, or another error when asking failed.
	Token(ctx context.Context, repoURL string, perms Permissions) (Token, error)
	// Invalidate drops every cached token of repoURL (any spelling of it);
	// an unparseable URL is a no-op.
	Invalidate(repoURL string)
}

// Token is an installation token. Value is a credential: it travels only in
// the Authorization header to the configured API, never in the environment,
// a command line or a log. Every formatter of Token omits it.
type Token struct {
	Value      string
	Repository string // canonical repository URL, see Repo.URL
	ExpiresAt  time.Time
}

// String omits Value.
func (t Token) String() string {
	return fmt.Sprintf("githubapp.Token{Repository: %s, ExpiresAt: %s}", t.Repository, t.ExpiresAt.Format(time.RFC3339))
}

// GoString omits Value.
func (t Token) GoString() string { return t.String() }

// LogValue omits Value.
func (t Token) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("repository", t.Repository),
		slog.Time("expires_at", t.ExpiresAt),
	)
}

// MarshalJSON omits Value.
func (t Token) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Repository string    `json:"repository"`
		ExpiresAt  time.Time `json:"expires_at"`
	}{t.Repository, t.ExpiresAt})
}

// Access is a permission level asked for a token.
type Access string

// AccessRead is the only level the MVP asks for.
const AccessRead Access = "read"

// Permissions lists what a token is asked to allow; a zero field is not
// asked. GitHub always adds metadata read.
type Permissions struct {
	Contents     Access
	PullRequests Access
}

// Errors a TokenSource reports; match them with errors.Is.
var (
	ErrNotInstalled = errors.New("githubapp: app installation does not cover the repository")
	ErrSuspended    = errors.New("githubapp: app installation is suspended")
)

// RateLimitError says GitHub refused for rate limiting; match it with
// errors.As.
type RateLimitError struct {
	RetryAfter time.Duration // measured from when the response arrived
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("githubapp: GitHub rate limit, retry after %s", e.RetryAfter)
}

var errNotImplemented = errors.New("githubapp: not implemented")
