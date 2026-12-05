package gitcollector

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// SourceReader is what a Service needs of a Reader.
type SourceReader interface {
	Resolve(ctx context.Context, src model.Source) (string, error)
	ReadAt(ctx context.Context, src model.Source, revision string) (model.Snapshot, error)
}

var _ SourceReader = (*Reader)(nil)

// minPollInterval is the shortest poll interval a Service accepts.
const minPollInterval = 30 * time.Second

// ServiceConfig configures a Service.
type ServiceConfig struct {
	Reader       SourceReader  // required
	PollInterval time.Duration // ≥ 30s, from the end of one attempt to the next poll (program default 3m)
	Heartbeat    time.Duration // > 0 (program default 1m)
	Workers      int           // ≥ 1, reads at once (program default 2)
	Clock        Clock         // nil = the system clock
}

var (
	// ErrInvalidSource is returned by Watch, wrapped with the source ID and what is wrong.
	ErrInvalidSource = errors.New("gitcollector: not a valid git source")
	// ErrWatchReplaced ends a Watch that a newer Watch replaced.
	ErrWatchReplaced = errors.New("gitcollector: watch replaced by a newer one")
	// ErrClosed is returned once the Service is closed.
	ErrClosed = errors.New("gitcollector: service closed")
)

var errNotImplemented = errors.New("gitcollector: not implemented")

// Service implements rpc.Collector for git sources on top of a SourceReader.
type Service struct {
	reader    SourceReader
	poll      time.Duration
	heartbeat time.Duration
	workers   int
	clock     Clock

	mu     sync.Mutex
	closed bool
}

var _ rpc.Collector = (*Service)(nil)

// NewService validates cfg and returns a Service. It errors on a nil Reader,
// a PollInterval under 30s, a Heartbeat that is not positive or fewer than
// one worker.
func NewService(cfg ServiceConfig) (*Service, error) {
	switch {
	case cfg.Reader == nil:
		return nil, errors.New("gitcollector: service needs a reader")
	case cfg.PollInterval < minPollInterval:
		return nil, fmt.Errorf("gitcollector: poll interval %s is under the minimum %s", cfg.PollInterval, minPollInterval)
	case cfg.Heartbeat <= 0:
		return nil, fmt.Errorf("gitcollector: heartbeat %s must be positive", cfg.Heartbeat)
	case cfg.Workers < 1:
		return nil, fmt.Errorf("gitcollector: %d workers, need at least 1", cfg.Workers)
	}
	clock := cfg.Clock
	if clock == nil {
		clock = systemClock{}
	}
	return &Service{
		reader:    cfg.Reader,
		poll:      cfg.PollInterval,
		heartbeat: cfg.Heartbeat,
		workers:   cfg.Workers,
		clock:     clock,
	}, nil
}

// Watch implements rpc.Collector.Watch.
func (s *Service) Watch(ctx context.Context, sources []model.Source, emit func(model.SourceStatus)) error {
	return errNotImplemented
}

// GetSnapshot implements rpc.Collector.GetSnapshot.
func (s *Service) GetSnapshot(ctx context.Context, key model.ReadKey) (model.Snapshot, error) {
	return model.Snapshot{}, errNotImplemented
}

// Refresh implements rpc.Collector.Refresh.
func (s *Service) Refresh(ctx context.Context, source model.SourceID) error {
	return errNotImplemented
}

// Close stops the Service. It is idempotent.
func (s *Service) Close() {}
