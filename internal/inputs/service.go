package inputs

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"time"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
	"github.com/Soo-de/suiro/internal/store"
)

// Config is what New builds a Service from.
type Config struct {
	RegistrationsFile string        // as ReadsConfig
	ReloadInterval    time.Duration // as ReadsConfig
	Git, Cloud        rpc.Collector // as ReadsConfig
	Heartbeat         time.Duration // as ReadsConfig

	ReadStore     store.ReadStore     // required
	AnalysisStore store.AnalysisStore // required
	// Profiles is the profile file's admin profile by environment: Reads takes
	// the aws source's KeptTagKeys from it, and a Bundle its Profile when
	// ProfileStore is nil. A missing environment counts as zero.
	Profiles        map[string]model.ClusterProfile
	ProfileStore    store.ProfileStore // optional; when set, a Bundle's Profile comes from it
	RuleStore       store.RuleStore    // optional; nil = no rules (model.RuleSet{}, version 0)
	Analyzer        core.Analyzer      // required
	Limits          model.Limits       // the limits Analyzer was built with; every field > 0
	AnalysisTimeout time.Duration      // > 0; one Analyze call's budget
	Log             *slog.Logger       // nil = discard; also given to Reads
	Clock           Clock              // nil = system clock; also given to Reads
}

// Service analyzes the registered sources and gives a stored analysis its
// Bundle back. It is safe for concurrent use.
type Service struct {
	reads        *Reads
	readStore    store.ReadStore
	analyses     store.AnalysisStore
	profiles     map[string]model.ClusterProfile
	profileStore store.ProfileStore
	rules        store.RuleStore
	analyzer     core.Analyzer
	limits       model.Limits
	timeout      time.Duration
	log          *slog.Logger
	clock        Clock
}

// New checks c and builds a Reads over its registrations file, starting
// nothing. It errors on a missing AnalysisStore or Analyzer, a non-positive
// AnalysisTimeout or Limits field, and with NewReads' errors, unwrapped.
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
	}
	log := cmp.Or(c.Log, slog.New(slog.DiscardHandler))
	profiles := maps.Clone(c.Profiles)
	reads, err := NewReads(ctx, ReadsConfig{
		RegistrationsFile: c.RegistrationsFile,
		ReloadInterval:    c.ReloadInterval,
		Git:               c.Git,
		Cloud:             c.Cloud,
		Heartbeat:         c.Heartbeat,
		Store:             c.ReadStore,
		Profiles:          profiles,
		Log:               log,
		Clock:             c.Clock,
	})
	if err != nil {
		return nil, err
	}
	clock := c.Clock
	if clock == nil {
		clock = systemClock{}
	}
	return &Service{
		reads:        reads,
		readStore:    c.ReadStore,
		analyses:     c.AnalysisStore,
		profiles:     profiles,
		profileStore: c.ProfileStore,
		rules:        c.RuleStore,
		analyzer:     c.Analyzer,
		limits:       c.Limits,
		timeout:      c.AnalysisTimeout,
		log:          log,
		clock:        clock,
	}, nil
}

func positiveLimits(l model.Limits) bool {
	return l.Endpoints > 0 && l.Rules > 0 && l.PrefixesPerEndpoint > 0 && l.PortRangesPerPair > 0 && l.Evaluations > 0
}

// Environments returns the environments of the file in force, sorted.
func (s *Service) Environments() []string { return s.reads.Environments() }
