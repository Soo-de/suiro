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
	// Token returns a token for repoURL, reusing a cached one only while
	// more than 5 minutes are left; a freshly minted token is returned as
	// GitHub issued it. It fails with ErrNotInstalled, ErrSuspended,
	// *RateLimitError, or another error when asking failed.
	Token(ctx context.Context, repoURL string, perms Permissions) (Token, error)
	// Invalidate drops every cached token of repoURL (any spelling of it);
	// an unparseable URL is a no-op.
	Invalidate(repoURL string)
}

// Token is an installation token. The value is reachable only through
// Value; no formatter, JSON or slog output shows it, also when a Token sits
// inside another value.
type Token struct {
	Repository string // canonical repository URL, see Repo.URL
	ExpiresAt  time.Time

	// The value lives in a closure: reflection-based printing (fmt, slog's
	// text handler) shows a function address at any depth and with any verb.
	secret *tokenSecret
}

type tokenSecret struct{ value func() string }

// NewToken returns a Token holding value.
func NewToken(value, repository string, expiresAt time.Time) Token {
	return Token{Repository: repository, ExpiresAt: expiresAt, secret: &tokenSecret{func() string { return value }}}
}

// Value returns the credential, or "" for the zero Token.
func (t Token) Value() string {
	if t.secret == nil {
		return ""
	}
	return t.secret.value()
}

// String omits the value.
func (t Token) String() string {
	return fmt.Sprintf("githubapp.Token{Repository: %s, ExpiresAt: %s}", t.Repository, t.ExpiresAt.Format(time.RFC3339))
}

// GoString omits the value.
func (t Token) GoString() string { return t.String() }

// LogValue omits the value.
func (t Token) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("repository", t.Repository),
		slog.Time("expires_at", t.ExpiresAt),
	)
}

// MarshalJSON omits the value.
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
