package githubapp

import (
	"context"
	"net/http"
	"sync"
	"time"
)

// Config configures a Client.
type Config struct {
	AppID      string           // JWT "iss" (client ID or numeric app ID); required
	Signer     Signer           // required
	APIURL     string           // "" = https://api.github.com; https only, http only for a loopback host
	Host       string           // host[:port] repository URLs must name; "" = "github.com"
	HTTPClient *http.Client     // nil = 30 s timeout; redirects are never followed
	Now        func() time.Time // nil = time.Now
}

// Client is a TokenSource backed by the GitHub REST API.
type Client struct {
	mu sync.Mutex
}

// NewClient validates cfg and returns a Client.
func NewClient(cfg Config) (*Client, error) { return nil, errNotImplemented }

// Token implements TokenSource.
func (c *Client) Token(ctx context.Context, repoURL string, perms Permissions) (Token, error) {
	return Token{}, errNotImplemented
}

// Invalidate implements TokenSource.
func (c *Client) Invalidate(repoURL string) {}

var _ TokenSource = (*Client)(nil)
