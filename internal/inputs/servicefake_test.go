package inputs_test

import (
	"context"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/core/adapter/k8s"
	"github.com/Soo-de/suiro/internal/core/sets"
	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/memory"
)

// fakeRuleStore answers RuleSet from get and records the versions asked for.
type fakeRuleStore struct {
	store.RuleStore

	mu    sync.Mutex
	asked []int64
	get   func(version int64) (model.RuleSet, error)
}

func (s *fakeRuleStore) RuleSet(_ context.Context, version int64) (model.RuleSet, error) {
	s.mu.Lock()
	s.asked = append(s.asked, version)
	get := s.get
	s.mu.Unlock()
	return get(version)
}

func (s *fakeRuleStore) calls() []int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.asked)
}

// fakeRulesOf is a rule store that holds exactly the rule set rs.
func fakeRulesOf(rs model.RuleSet) *fakeRuleStore {
	return &fakeRuleStore{get: func(v int64) (model.RuleSet, error) {
		if v != rs.Version {
			return model.RuleSet{}, store.ErrNotFound
		}
		return rs, nil
	}}
}

// fakeProfileStore answers Profile from a map; a missing environment is the
// zero profile.
type fakeProfileStore struct {
	store.ProfileStore
	profiles map[string]model.ClusterProfile
}

func (s fakeProfileStore) Profile(_ context.Context, env string) (model.ClusterProfile, error) {
	return s.profiles[env], nil
}

// fakeAnalyses is a memory AnalysisStore that counts the analyses saved.
type fakeAnalyses struct {
	store.AnalysisStore

	mu    sync.Mutex
	saves int
}

func (s *fakeAnalyses) SaveAnalysis(ctx context.Context, a model.Analysis) (model.AnalysisID, error) {
	s.mu.Lock()
	s.saves++
	s.mu.Unlock()
	return s.AnalysisStore.SaveAnalysis(ctx, a)
}

func (s *fakeAnalyses) saved() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saves
}

// fakeFailSnapshot makes the store's Snapshot return err (wrapped).
func fakeFailSnapshot(s *fakeStore, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapshotErr = err
}

// testServiceLimits are the limits of testServiceHarness's analyzer.
var testServiceLimits = testLimits

// testServiceHarness is one Service with everything around it faked and the
// real analyzer.
type testServiceHarness struct {
	path     string
	yaml     string
	git      *fakeCollector
	clock    *fakeClock
	reads    *fakeStore
	analyses *fakeAnalyses
	analyzer core.Analyzer
	cfg      inputs.Config
}

func testServiceAnalyzer(t testing.TB, l model.Limits) core.Analyzer {
	t.Helper()
	an, err := core.NewAnalyzer([]core.Adapter{k8s.New(), k8s.NewCluster()}, sets.NewIntervalSpace, core.Options{Limits: l})
	if err != nil {
		t.Fatalf("NewAnalyzer: %v", err)
	}
	return an
}

// testServiceSetup writes yaml and prepares a valid git-only config; the
// Service is not built yet.
func testServiceSetup(t *testing.T, yaml string) *testServiceHarness {
	t.Helper()
	h := &testServiceHarness{
		path: filepath.Join(t.TempDir(), "registrations"), yaml: yaml,
		git: fakeNewCollector(), clock: &fakeClock{}, reads: fakeNewStore(),
		analyses: &fakeAnalyses{AnalysisStore: memory.New(time.Now)},
		analyzer: testServiceAnalyzer(t, testServiceLimits),
	}
	fakeWriteRegistrations(t, h.path, yaml)
	h.cfg = inputs.Config{
		RegistrationsDir: h.path,
		ReloadInterval:   fakeReload,
		Git:              h.git,
		Heartbeat:        fakeHeartbeat,
		ReadStore:        h.reads,
		AnalysisStore:    h.analyses,
		Analyzer:         h.analyzer,
		Limits:           testServiceLimits,
		AnalysisTimeout:  time.Minute,
		ParallelAnalyses: 1,
		Clock:            h.clock,
	}
	t.Cleanup(h.git.shutdown)
	return h
}

// open builds the Service from the config, after mods changed it.
func (h *testServiceHarness) open(t *testing.T, mods ...func(*inputs.Config)) *inputs.Service {
	t.Helper()
	svc, err := h.try(mods...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return svc
}

func (h *testServiceHarness) try(mods ...func(*inputs.Config)) (*inputs.Service, error) {
	c := h.cfg
	for _, m := range mods {
		m(&c)
	}
	return inputs.New(context.Background(), c)
}

// reopen builds another Service over the same stores and analyzer, with the
// registrations folder replaced by yaml.
func (h *testServiceHarness) reopen(t *testing.T, yaml string, mods ...func(*inputs.Config)) *inputs.Service {
	t.Helper()
	h.yaml = yaml
	fakeWriteRegistrations(t, h.path, yaml)
	return h.open(t, mods...)
}
