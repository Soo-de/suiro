package gitcollector

import (
	"context"
	"errors"
	"fmt"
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
	tokens       githubapp.TokenSource
	renderer     rpc.Renderer
	api          string // no trailing "/"
	hc           *http.Client
	messageLimit int
	objectLimit  int
	fileLimit    int64
	archiveLimit int64
	readTimeout  time.Duration
	now          func() time.Time
}

// maxReadTimeout bounds ReadTimeout below the 5 minutes a cached token is
// still reused with, so the token a read starts with outlives the read.
const maxReadTimeout = 5 * time.Minute

// NewReader validates cfg. It errors on a missing field, a limit ≤ 0, a
// ReadTimeout outside (0, 5m) or a bad APIURL.
func NewReader(cfg ReaderConfig) (*Reader, error) {
	switch {
	case cfg.Tokens == nil:
		return nil, errors.New("gitcollector: Tokens is required")
	case cfg.Renderer == nil:
		return nil, errors.New("gitcollector: Renderer is required")
	case cfg.MessageLimit <= 0 || cfg.ObjectLimit <= 0 || cfg.FileLimit <= 0 || cfg.ArchiveLimit <= 0:
		return nil, errors.New("gitcollector: every limit must be positive")
	case cfg.ReadTimeout <= 0 || cfg.ReadTimeout >= maxReadTimeout:
		return nil, errors.New("gitcollector: ReadTimeout must be above 0 and below 5m")
	}
	api, err := checkAPIURL(cfg.APIURL)
	if err != nil {
		return nil, err
	}
	hc := &http.Client{}
	if cfg.HTTPClient != nil {
		cp := *cfg.HTTPClient
		hc = &cp
	}
	// A followed redirect would carry the token to the redirect's host.
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Reader{
		tokens:       cfg.Tokens,
		renderer:     cfg.Renderer,
		api:          api,
		hc:           hc,
		messageLimit: cfg.MessageLimit,
		objectLimit:  cfg.ObjectLimit,
		fileLimit:    cfg.FileLimit,
		archiveLimit: cfg.ArchiveLimit,
		readTimeout:  cfg.ReadTimeout,
		now:          now,
	}, nil
}

// target checks that src is a git source on a repository URL GitHub can be
// asked about.
func (r *Reader) target(src model.Source) (target, error) {
	if src.Kind != model.SourceGit || src.Git == nil {
		return target{}, fmt.Errorf("gitcollector: source %q is not a git source", src.ID)
	}
	repo, err := githubapp.ParseRepoURL(src.Git.RepoURL)
	if err != nil {
		return target{}, fmt.Errorf("gitcollector: source %q: %w", src.ID, err)
	}
	return target{url: src.Git.RepoURL, repo: repo}, nil
}

// network runs fn, the GitHub calls of one read, under the read timeout. A
// caller's cancellation is returned as such; the read timeout as
// ErrReadTimeout alone, so it is never taken for the caller's deadline.
func (r *Reader) network(ctx context.Context, fn func(context.Context) error) error {
	rctx, cancel := context.WithTimeoutCause(ctx, r.readTimeout, ErrReadTimeout)
	defer cancel()
	err := fn(rctx)
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return fmt.Errorf("gitcollector: read stopped: %w", ctx.Err())
	}
	if rctx.Err() != nil && errors.Is(context.Cause(rctx), ErrReadTimeout) {
		return ErrReadTimeout
	}
	return err
}

// Read reads src's target branch (empty TargetRevision = "HEAD") at the
// commit it resolves to now: a complete snapshot, or an error, never both.
func (r *Reader) Read(ctx context.Context, src model.Source) (model.Snapshot, error) {
	return model.Snapshot{}, errNotImplemented
}

// Resolve returns the lowercase 40-hex commit SHA that src's target
// revision names now.
func (r *Reader) Resolve(ctx context.Context, src model.Source) (string, error) {
	t, err := r.target(src)
	if err != nil {
		return "", err
	}
	var sha string
	err = r.network(ctx, func(rctx context.Context) error {
		var err error
		sha, err = r.resolveRef(rctx, t, revisionOf(src))
		return err
	})
	return sha, err
}

// revisionOf is the ref a source's target revision names; empty means the
// repository's default branch.
func revisionOf(src model.Source) string {
	if src.Git.TargetRevision == "" {
		return "HEAD"
	}
	return src.Git.TargetRevision
}

// ReadAt reads src at revision, a full commit SHA; Key is the target
// branch's (PullRequest 0).
func (r *Reader) ReadAt(ctx context.Context, src model.Source, revision string) (model.Snapshot, error) {
	if _, err := r.target(src); err != nil {
		return model.Snapshot{}, err
	}
	if !isCommitSHA(revision) {
		return model.Snapshot{}, errors.New("gitcollector: revision must be a full lowercase commit SHA")
	}
	return model.Snapshot{}, errNotImplemented
}
