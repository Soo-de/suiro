package gitcollector

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Soo-de/suiro/internal/githubapp"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// Errors a read reports; match them with errors.Is.
var (
	// ErrAccessDenied: a 401 after one retry, or a 403 that is not a rate limit.
	ErrAccessDenied = errors.New("gitcollector: GitHub denied access to the repository")
	// ErrRevisionNotFound is wrapped with the revision as %q.
	ErrRevisionNotFound = errors.New("gitcollector: target revision not found")
	// ErrReadTimeout: the GitHub calls of one read outlasted ReaderConfig.ReadTimeout.
	ErrReadTimeout = errors.New("gitcollector: read timed out")

	errNotImplemented = errors.New("gitcollector: not implemented")
)

// ReaderConfig configures a Reader.
type ReaderConfig struct {
	Tokens       githubapp.TokenSource // required
	Renderer     rpc.Renderer          // required
	APIURL       string                // as githubapp.Config.APIURL: "" = https://api.github.com; GHES https://HOST/api/v3; https only, http only for a loopback host; no user info, query or fragment; trailing "/" tolerated
	HTTPClient   *http.Client          // nil = &http.Client{} (ReadTimeout bounds every call); copied, nothing followed automatically
	MessageLimit int                   // L, bytes (config.Limits.MessageLimit)
	ObjectLimit  int                   // config.Limits.ObjectLimit
	FileLimit    int64                 // bytes; a larger file is sent truncated (D6 default 5 MiB, set in 7e)
	ArchiveLimit int64                 // bytes (D6 default 512 MiB, set in 7e)
	ReadTimeout  time.Duration         // the GitHub calls of one read, not the render; > 0 and < 5m
	Now          func() time.Time      // nil = time.Now
}

// Reader reads git sources from GitHub. It is immutable after NewReader and
// safe for concurrent use.
type Reader struct {
	cfg ReaderConfig
}

// NewReader validates cfg. It errors on a missing field, a limit ≤ 0, a
// ReadTimeout outside (0, 5m) or a bad APIURL.
func NewReader(cfg ReaderConfig) (*Reader, error) {
	return nil, errNotImplemented
}

// Read reads src's target branch (empty TargetRevision = "HEAD") at the
// commit it resolves to now: a complete snapshot, or an error, never both.
func (r *Reader) Read(ctx context.Context, src model.Source) (model.Snapshot, error) {
	return model.Snapshot{}, errNotImplemented
}

// Resolve returns the lowercase 40-hex commit SHA that src's target
// revision names now.
func (r *Reader) Resolve(ctx context.Context, src model.Source) (string, error) {
	return "", errNotImplemented
}

// ReadAt reads src at revision, a full commit SHA; Key is the target
// branch's (PullRequest 0).
func (r *Reader) ReadAt(ctx context.Context, src model.Source, revision string) (model.Snapshot, error) {
	return model.Snapshot{}, errNotImplemented
}
