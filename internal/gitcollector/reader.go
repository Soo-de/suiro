package gitcollector

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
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
	renderStep
	tokens       githubapp.TokenSource
	api          string // no trailing "/"
	hc           *http.Client
	fileLimit    int64
	archiveLimit int64
	readTimeout  time.Duration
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
		renderStep: renderStep{
			renderer:     cfg.Renderer,
			objectLimit:  cfg.ObjectLimit,
			messageLimit: cfg.MessageLimit,
			now:          now,
		},
		tokens:       cfg.Tokens,
		api:          api,
		hc:           hc,
		fileLimit:    cfg.FileLimit,
		archiveLimit: cfg.ArchiveLimit,
		readTimeout:  cfg.ReadTimeout,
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
	started := r.now().UTC()
	t, err := r.target(src)
	if err != nil {
		return model.Snapshot{}, err
	}
	return r.read(ctx, src, t, "", started)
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
	started := r.now().UTC()
	t, err := r.target(src)
	if err != nil {
		return model.Snapshot{}, err
	}
	if !isCommitSHA(revision) {
		return model.Snapshot{}, errors.New("gitcollector: revision must be a full lowercase commit SHA")
	}
	return r.read(ctx, src, t, revision, started)
}

// outcome is what the GitHub side of a read hands to the render side: the
// input-level problems that ended it, or the files to render.
type outcome struct {
	stop  []model.Problem
	files FileSet
}

// read runs a read at sha, or at the commit src's target revision names when
// sha is empty. The GitHub calls run under the read timeout and the render
// after them under ctx alone.
func (r *Reader) read(ctx context.Context, src model.Source, t target, sha string, started time.Time) (model.Snapshot, error) {
	var out outcome
	err := r.network(ctx, func(rctx context.Context) error {
		var err error
		if sha == "" {
			if sha, err = r.resolveRef(rctx, t, revisionOf(src)); err != nil {
				return err
			}
		}
		out, err = r.fetch(rctx, t, src, sha)
		return err
	})
	if err != nil {
		return model.Snapshot{}, err
	}
	if len(out.stop) > 0 {
		return r.snapshot(src, sha, started, nil, out.stop)
	}
	return r.finish(ctx, src, sha, started, out.files)
}

// fetch lists the tree and applies the stops that need no content, in the
// order the package doc gives: tree not listable, submodules, path, archive
// size, request size.
func (r *Reader) fetch(ctx context.Context, t target, src model.Source, sha string) (outcome, error) {
	stop := func(reason model.ReasonCode, msg string) (outcome, error) {
		return outcome{stop: []model.Problem{sourceProblem(src.ID, reason, msg)}}, nil
	}
	list, err := r.listTree(ctx, t, sha)
	if err != nil {
		return outcome{}, err
	}
	if list.unlisted {
		return stop(model.ReasonRenderLimit, msgTreeTooLarge)
	}
	rules := FileRules{
		Source:       src.ID,
		Path:         src.Git.Path,
		Kind:         src.Git.Render,
		FileLimit:    r.fileLimit,
		MessageLimit: r.messageLimit,
	}
	ix, err := newTreeIndex(list.entries(), rules)
	if err != nil {
		return outcome{}, err
	}
	if ps := ix.inputStops(); len(ps) > 0 {
		return outcome{stop: ps}, nil
	}
	if list.blobBytes() > r.archiveLimit {
		return stop(model.ReasonRenderLimit, msgArchiveTooLarge)
	}
	if ix.pathBytes() > r.messageLimit {
		return stop(model.ReasonRenderLimit, msgRequestTooBig)
	}
	body, err := r.download(ctx, t, sha)
	if err != nil {
		return outcome{}, err
	}
	defer func() { _ = body.Close() }()
	entries, stop2, err := readArchive(body, list, archiveSpec{
		source:       src.ID,
		rules:        ix.cr,
		archiveLimit: r.archiveLimit,
		messageLimit: r.messageLimit,
	})
	if err != nil {
		return outcome{}, err
	}
	if len(stop2) > 0 {
		return outcome{stop: stop2}, nil
	}
	files, err := Files(entries, rules)
	if err != nil {
		return outcome{}, err
	}
	if files.Blocked {
		return outcome{stop: files.Problems}, nil
	}
	return outcome{files: files}, nil
}

// renderStep turns the files of a read into its snapshot. Every read goes
// through it, whatever its tree comes from, so the same files give the same
// objects, problems and digest.
type renderStep struct {
	renderer     rpc.Renderer
	objectLimit  int
	messageLimit int
	now          func() time.Time
}

// finish renders the files of a read that found no input-level problem and
// assembles the snapshot. A result over the object limit or the message
// size limit is published as that problem alone.
func (r *renderStep) finish(ctx context.Context, src model.Source, sha string, started time.Time, files FileSet) (model.Snapshot, error) {
	res, err := r.renderer.Render(ctx, rpc.RenderRequest{
		Source:    src.ID,
		Kind:      src.Git.Render,
		Path:      src.Git.Path,
		Namespace: src.Git.Namespace,
		Helm:      src.Git.Helm,
		Files:     files.Files,
	})
	if err != nil {
		return model.Snapshot{}, fmt.Errorf("gitcollector: render: %w", err)
	}
	limit := func(msg string) (model.Snapshot, error) {
		return r.snapshot(src, sha, started, nil, []model.Problem{sourceProblem(src.ID, model.ReasonSnapshotLimit, msg)})
	}
	if len(res.Objects) > r.objectLimit {
		return limit(msgTooManyObjects)
	}
	problems := append(slices.Clone(res.Problems), files.Problems...)
	s, err := r.snapshot(src, sha, started, res.Objects, problems)
	if err != nil {
		return model.Snapshot{}, err
	}
	if b, err := json.Marshal(s); err != nil {
		return model.Snapshot{}, fmt.Errorf("gitcollector: snapshot: %w", err)
	} else if len(b) > r.messageLimit {
		return limit(msgSnapshotTooBig)
	}
	return s, nil
}

// snapshot assembles the snapshot of a complete read: Objects sorted by key
// (nil when none), Problems in canonical order (nil when none), times in UTC
// with the finish never before the start.
func (r *renderStep) snapshot(src model.Source, sha string, started time.Time, objects []model.Object, problems []model.Problem) (model.Snapshot, error) {
	finished := r.now().UTC()
	if finished.Before(started) {
		finished = started
	}
	s := model.Snapshot{
		Key:             model.ReadKey{Source: src.ID},
		Revision:        sha,
		ContractVersion: model.ContractVersion,
		ReadStartedAt:   started,
		ReadFinishedAt:  finished,
		Problems:        sortProblems(problems),
	}
	if len(objects) > 0 {
		s.Objects = slices.Clone(objects)
		slices.SortStableFunc(s.Objects, func(a, b model.Object) int { return cmp.Compare(a.Key, b.Key) })
		for i := 1; i < len(s.Objects); i++ {
			if s.Objects[i].Key == s.Objects[i-1].Key {
				return model.Snapshot{}, errors.New("gitcollector: render: two objects with the same key")
			}
		}
	}
	digest, err := model.ComputeDigest(s)
	if err != nil {
		return model.Snapshot{}, fmt.Errorf("gitcollector: snapshot: %w", err)
	}
	s.Digest = digest
	return s, nil
}
