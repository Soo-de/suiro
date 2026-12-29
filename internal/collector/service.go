package collector

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// Reader is how a Service reads one source.
type Reader interface {
	// Resolve returns the revision src names now, or "" for a source without
	// revisions, which is then read every time.
	Resolve(ctx context.Context, src model.Source) (revision string, err error)
	// ReadAt returns a complete snapshot, or an error and no snapshot.
	ReadAt(ctx context.Context, src model.Source, revision string) (model.Snapshot, error)
}

// Failure says what a failed read means for its source.
type Failure struct {
	State      model.SourceState
	Reason     model.ReasonCode
	RetryAfter time.Duration // > 0 pauses every source of the same group
}

// Config configures a Service.
type Config struct {
	Kinds        []model.SourceKind        // required
	Reader       Reader                    // required
	Failure      func(error) Failure       // required, never given nil
	Group        func(model.Source) string // optional; "" = shares no pause
	PollInterval time.Duration             // >= 30s, from the end of one attempt to the next poll
	Heartbeat    time.Duration             // > 0
	Workers      int                       // >= 1, reads at once
	Clock        Clock                     // nil = system
}

// minPollInterval is the shortest poll interval a Service accepts.
const minPollInterval = 30 * time.Second

var (
	// ErrInvalidSource is returned by Watch, wrapped with the source ID and what is wrong.
	ErrInvalidSource = errors.New("collector: not a valid source")
	// ErrWatchReplaced ends a Watch that a newer Watch replaced.
	ErrWatchReplaced = errors.New("collector: watch replaced by a newer one")
	// ErrClosed is returned once the Service is closed.
	ErrClosed = errors.New("collector: service closed")
)

// Service implements rpc.Collector on top of a Reader.
type Service struct {
	kinds     []model.SourceKind
	reader    Reader
	failure   func(error) Failure
	group     func(model.Source) string
	poll      time.Duration
	heartbeat time.Duration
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
	backoff  map[string]time.Time // group → no read before this time
}

var _ rpc.Collector = (*Service)(nil)

// New validates cfg and returns a running Service. It errors when a required
// field is missing, PollInterval is under 30s, Heartbeat is not positive or
// there is no worker.
func New(cfg Config) (*Service, error) {
	switch {
	case len(cfg.Kinds) == 0:
		return nil, errors.New("collector: service needs a source kind")
	case cfg.Reader == nil:
		return nil, errors.New("collector: service needs a reader")
	case cfg.Failure == nil:
		return nil, errors.New("collector: service needs a failure mapping")
	case cfg.PollInterval < minPollInterval:
		return nil, fmt.Errorf("collector: poll interval %s is under the minimum %s", cfg.PollInterval, minPollInterval)
	case cfg.Heartbeat <= 0:
		return nil, fmt.Errorf("collector: heartbeat %s must be positive", cfg.Heartbeat)
	case cfg.Workers < 1:
		return nil, fmt.Errorf("collector: %d workers, need at least 1", cfg.Workers)
	}
	clock := cfg.Clock
	if clock == nil {
		clock = systemClock{}
	}
	s := &Service{
		kinds:     slices.Clone(cfg.Kinds),
		reader:    cfg.Reader,
		failure:   cfg.Failure,
		group:     cfg.Group,
		poll:      cfg.PollInterval,
		heartbeat: cfg.Heartbeat,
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
	snap, ok := e.reads[key]
	s.mu.Unlock()
	if !ok {
		return model.Snapshot{}, rpc.ErrNoCompleteRead
	}
	// A published snapshot is never changed, so it is copied outside the lock.
	return cloneSnapshot(snap), nil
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
