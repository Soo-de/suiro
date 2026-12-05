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

// Service implements rpc.Collector for git sources on top of a SourceReader.
type Service struct {
	reader    SourceReader
	poll      time.Duration
	heartbeat time.Duration
	workers   int
	clock     Clock

	ctx    context.Context // the Service's lifetime; every read's ctx derives from it
	cancel context.CancelFunc
	stop   chan struct{} // closed by Close
	wake   chan struct{} // capacity 1: the earliest poll may have changed
	wg     sync.WaitGroup

	mu       sync.Mutex
	cond     *sync.Cond // on mu; signals the queue and Close
	closed   bool
	entries  map[model.SourceID]*entry
	order    []model.SourceID // the watch list's order, for heartbeats
	queue    []*entry         // reads to start, first in first out
	watcher  *watcher
	dirty    []model.SourceID // changed since the last batch, in change order
	dirtySet map[model.SourceID]struct{}
	polls    pollHeap             // idle entries by next poll time
	seq      uint64               // orders polls due at the same time
	backoff  map[string]time.Time // account → no read before this time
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
	s := &Service{
		reader:    cfg.Reader,
		poll:      cfg.PollInterval,
		heartbeat: cfg.Heartbeat,
		workers:   cfg.Workers,
		clock:     clock,
		entries:   make(map[model.SourceID]*entry),
		dirtySet:  make(map[model.SourceID]struct{}),
		backoff:   make(map[string]time.Time),
		wake:      make(chan struct{}, 1),
	}
	s.cond = sync.NewCond(&s.mu)
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.stop = make(chan struct{})
	s.wg.Add(cfg.Workers + 1)
	go s.scheduler()
	for range cfg.Workers {
		go s.worker()
	}
	return s, nil
}

// GetSnapshot implements rpc.Collector.GetSnapshot: "the latest complete
// snapshot of key, which may be newer than the last status announced". It
// returns a deep copy and does not consult ctx; ErrUnknownSource for a
// source outside the list, ErrNoCompleteRead for a key never read, ErrClosed
// after Close. Cost: O(1) plus the snapshot's size.
func (s *Service) GetSnapshot(_ context.Context, key model.ReadKey) (model.Snapshot, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return model.Snapshot{}, ErrClosed
	}
	e := s.entries[key.Source]
	if e == nil {
		s.mu.Unlock()
		return model.Snapshot{}, rpc.ErrUnknownSource
	}
	p, ok := e.reads[key]
	s.mu.Unlock()
	if !ok {
		return model.Snapshot{}, rpc.ErrNoCompleteRead
	}
	// A published snapshot is never changed, so it is copied outside the lock.
	return cloneSnapshot(p.snap), nil
}

// Refresh implements rpc.Collector.Refresh: "asks for a read of source now
// and returns once the request is queued". It does not consult ctx; a
// request that meets a queued or running read merges into it. ErrUnknownSource
// for a source outside the list, ErrClosed after Close. Cost: O(log n).
func (s *Service) Refresh(_ context.Context, source model.SourceID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	e := s.entries[source]
	if e == nil {
		return rpc.ErrUnknownSource
	}
	e.full = true
	if e.phase == phaseIdle {
		s.unschedule(e)
		s.enqueue(e)
		s.cond.Signal()
	}
	return nil
}

// Close cancels running reads, ends the active Watch with ErrClosed and
// makes every later call return ErrClosed. It returns once the workers and
// the scheduler have stopped, and is idempotent.
func (s *Service) Close() {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		if w := s.watcher; w != nil {
			s.end(w, ErrClosed)
			s.watcher = nil
		}
		s.cancel()
		close(s.stop)
		s.cond.Broadcast()
	}
	s.mu.Unlock()
	s.wg.Wait()
}
