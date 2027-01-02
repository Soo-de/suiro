package inputs

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
	"github.com/Soo-de/suiro/internal/store"
)

// Config is what New builds a Service from.
type Config struct {
	RegistrationsDir string             // as ReadsConfig
	ReloadInterval   time.Duration      // as ReadsConfig
	Git, Cloud       rpc.Collector      // as ReadsConfig
	Heartbeat        time.Duration      // as ReadsConfig
	Kinds            []model.SourceKind // as ReadsConfig
	StaleAfter       time.Duration      // as ReadsConfig
	Now              func() time.Time   // as ReadsConfig

	ReadStore     store.ReadStore     // required
	AnalysisStore store.AnalysisStore // required
	// GlobalProfile is the profile of every environment whose registration
	// carries none: Reads takes the aws source's KeptTagKeys from it, and a
	// Bundle its Profile. Zero means every value is unknown. The caller must
	// not change it afterwards.
	GlobalProfile   model.ClusterProfile
	RuleStore       store.RuleStore // optional; nil = no rules (model.RuleSet{}, version 0)
	Analyzer        core.Analyzer   // required
	Limits          model.Limits    // the limits Analyzer was built with; every field > 0
	AnalysisTimeout time.Duration   // > 0; one Analyze call's budget
	// ParallelAnalyses is how many environments are analyzed at the same time;
	// the others wait in the order they asked, holding no data. At least 1.
	ParallelAnalyses int
	Log              *slog.Logger // nil = discard; also given to Reads
	Clock            Clock        // nil = system clock; also given to Reads
}

// Service analyzes the registered sources and gives a stored analysis its
// Bundle back. It is safe for concurrent use.
type Service struct {
	reads     *Reads
	readStore store.ReadStore
	analyses  store.AnalysisStore
	rules     store.RuleStore
	analyzer  core.Analyzer
	limits    model.Limits
	timeout   time.Duration
	log       *slog.Logger
	clock     Clock

	running atomic.Bool
	// slot holds one token per baseline run that may load and analyze (see
	// takeSlot); its capacity is Config.ParallelAnalyses.
	slot chan struct{}
	wake chan struct{} // cap 1; tells the supervisor that pending changed

	// mu guards pending only and is never held across a call out.
	mu      sync.Mutex
	pending map[string]bool // environments Changed named since the supervisor last looked
}

// New checks c and builds a Reads over its registrations folder, starting
// nothing. It errors on a missing AnalysisStore or Analyzer, a non-positive
// AnalysisTimeout or Limits field, a ParallelAnalyses under 1, and with
// NewReads' errors, unwrapped.
func New(ctx context.Context, c Config) (*Service, error) {
	switch {
	case c.AnalysisStore == nil:
		return nil, errors.New("inputs: Config.AnalysisStore is required")
	case c.Analyzer == nil:
		return nil, errors.New("inputs: Config.Analyzer is required")
	case c.AnalysisTimeout <= 0:
		return nil, errors.New("inputs: Config.AnalysisTimeout must be positive")
	case !positiveLimits(c.Limits):
		return nil, errors.New("inputs: every Config.Limits field must be positive")
	case c.ParallelAnalyses < 1:
		return nil, errors.New("inputs: Config.ParallelAnalyses must be at least 1")
	}
	log := cmp.Or(c.Log, slog.New(slog.DiscardHandler))
	clock := c.Clock
	if clock == nil {
		clock = systemClock{}
	}
	s := &Service{
		readStore: c.ReadStore,
		analyses:  c.AnalysisStore,
		rules:     c.RuleStore,
		analyzer:  c.Analyzer,
		limits:    c.Limits,
		timeout:   c.AnalysisTimeout,
		log:       log,
		clock:     clock,
		slot:      make(chan struct{}, c.ParallelAnalyses),
		wake:      make(chan struct{}, 1),
		pending:   make(map[string]bool),
	}
	reads, err := NewReads(ctx, ReadsConfig{
		RegistrationsDir: c.RegistrationsDir,
		ReloadInterval:   c.ReloadInterval,
		Git:              c.Git,
		Cloud:            c.Cloud,
		Heartbeat:        c.Heartbeat,
		Store:            c.ReadStore,
		GlobalProfile:    c.GlobalProfile,
		Kinds:            c.Kinds,
		StaleAfter:       c.StaleAfter,
		Now:              c.Now,
		Changed:          s.changed,
		Log:              log,
		Clock:            c.Clock,
	})
	if err != nil {
		return nil, err
	}
	s.reads = reads
	return s, nil
}

func positiveLimits(l model.Limits) bool {
	return l.Endpoints > 0 && l.Rules > 0 && l.PrefixesPerEndpoint > 0 && l.PortRangesPerPair > 0 && l.Evaluations > 0
}

// Environments returns the environments in force, sorted.
func (s *Service) Environments() []string { return s.reads.Environments() }

// View returns what Reads holds of environment; see Reads.View.
func (s *Service) View(environment string) (View, error) { return s.reads.View(environment) }

// RegistrationFiles returns the files of the last good scan; see
// Reads.RegistrationFiles.
func (s *Service) RegistrationFiles() []RegistrationFile { return s.reads.RegistrationFiles() }

// FolderError says why the registrations folder cannot be read; see
// Reads.FolderError.
func (s *Service) FolderError() string { return s.reads.FolderError() }

// Run runs one baseline loop per environment in force, and Reads, until ctx
// is done. It returns nil once every goroutine it started has returned; a
// second call returns an error.
func (s *Service) Run(ctx context.Context) error {
	if !s.running.CompareAndSwap(false, true) {
		return errors.New("inputs: Service.Run called twice")
	}
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() {
		if err := s.reads.Run(ctx); err != nil {
			s.log.Error("reads stopped", "err", err)
		}
	})
	s.supervise(ctx, &wg)
	cancel()
	wg.Wait()
	return nil
}

// changed marks environment pending and wakes the supervisor.
func (s *Service) changed(environment string) {
	s.mu.Lock()
	s.pending[environment] = true
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// supervise keeps one worker per environment in force and signals
// the ones whose environment changed, until ctx is done. It is the only
// goroutine that touches the worker maps.
func (s *Service) supervise(ctx context.Context, wg *sync.WaitGroup) {
	workers := make(map[string]*worker)
	// retired holds the end of a removed worker, so that a worker later
	// started for the same environment starts after it.
	retired := make(map[string]<-chan struct{})
	reconcile := func() {
		s.mu.Lock()
		pending := s.pending
		s.pending = make(map[string]bool, len(pending))
		s.mu.Unlock()
		declared := s.reads.Environments()
		for env, w := range workers {
			if !slices.Contains(declared, env) {
				w.cancel()
				retired[env] = w.done
				delete(workers, env)
			}
		}
		for _, env := range declared {
			if w, ok := workers[env]; ok {
				if pending[env] {
					w.signal()
				}
				continue
			}
			wctx, cancel := context.WithCancel(ctx)
			w := &worker{env: env, sig: make(chan struct{}, 1), cancel: cancel, done: make(chan struct{}), stopping: ctx.Err}
			prior := retired[env]
			delete(retired, env)
			workers[env] = w
			wg.Go(func() {
				defer close(w.done)
				if prior != nil {
					select {
					case <-prior:
					case <-wctx.Done():
						return
					}
				}
				s.work(wctx, w)
			})
		}
	}
	reconcile()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
			reconcile()
		}
	}
}
