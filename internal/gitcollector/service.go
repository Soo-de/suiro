package gitcollector

import (
	"errors"
	"strings"
	"time"

	"github.com/Soo-de/suiro/internal/collector"
	"github.com/Soo-de/suiro/internal/githubapp"
	"github.com/Soo-de/suiro/internal/model"
)

// The names git-collector's callers use for collector's.
type (
	// SourceReader is what a Service needs of a Reader.
	SourceReader = collector.Reader
	// Service is the rpc.Collector of git sources.
	Service = collector.Service
	// Clock is the time a Service schedules by.
	Clock = collector.Clock
)

// The errors of a Service, see package collector.
var (
	ErrInvalidSource = collector.ErrInvalidSource
	ErrWatchReplaced = collector.ErrWatchReplaced
	ErrClosed        = collector.ErrClosed
)

var _ SourceReader = (*Reader)(nil)

// ServiceConfig configures a Service.
type ServiceConfig struct {
	Reader       SourceReader  // required
	PollInterval time.Duration // ≥ 30s, from the end of one attempt to the next poll (program default 3m)
	Heartbeat    time.Duration // > 0 (program default 1m)
	Workers      int           // ≥ 1, reads at once (program default 2)
	Clock        Clock         // nil = the system clock
}

// NewService validates cfg as collector.New does and returns a Service.
func NewService(cfg ServiceConfig) (*Service, error) {
	return collector.New(collector.Config{
		Kinds:        []model.SourceKind{model.SourceGit},
		Reader:       cfg.Reader,
		Failure:      failure,
		Group:        account,
		PollInterval: cfg.PollInterval,
		Heartbeat:    cfg.Heartbeat,
		Workers:      cfg.Workers,
		Clock:        cfg.Clock,
	})
}

// failure maps a failed read attempt to the source's state: GitHub refusing
// access is an access error, everything else (rate limit, missing revision,
// timeout, render, network) is a read error. Only the first carries a Reason,
// and only a rate limit a pause.
func failure(err error) collector.Failure {
	if errors.Is(err, githubapp.ErrNotInstalled) || errors.Is(err, githubapp.ErrSuspended) || errors.Is(err, ErrAccessDenied) {
		return collector.Failure{State: model.SourceAccessError, Reason: model.ReasonAccessDenied}
	}
	f := collector.Failure{State: model.SourceReadError}
	var limit *githubapp.RateLimitError
	if errors.As(err, &limit) {
		f.RetryAfter = limit.RetryAfter
	}
	return f
}

// account is "host/owner" of src's repository, lower-case, whose sources share
// GitHub's rate limit; "" when the URL does not parse.
func account(src model.Source) string {
	repo, err := githubapp.ParseRepoURL(src.Git.RepoURL)
	if err != nil {
		return ""
	}
	return repo.Host + "/" + strings.ToLower(repo.Owner)
}
