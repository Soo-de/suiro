package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/config"
	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/core/adapter/k8s"
	"github.com/Soo-de/suiro/internal/core/sets"
	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
	"github.com/Soo-de/suiro/internal/store"
)

// ErrServerMode is returned by RunServer unless exactly one of bundle mode
// and live mode is set.
var ErrServerMode = errors.New("server: set exactly one of SUIRO_BUNDLE_DIR (bundle mode) and SUIRO_REGISTRATIONS_DIR (live mode)")

// registrationsReload is how often live mode scans the registrations folder.
const registrationsReload = 10 * time.Second

// serveLive builds live mode over git, then listens on cfg.HTTPAddr and runs
// the inputs Service beside the API until ctx is done. A nil clock is the
// system clock. It errors before listening unless every part built, and
// returns only after the Service's goroutines have returned and the store is
// closed.
func serveLive(ctx context.Context, cfg config.Server, git rpc.Collector, clock inputs.Clock, log *slog.Logger) error {
	parts, err := buildLive(ctx, *cfg.Live, git, clock, log)
	if err != nil {
		return err
	}
	defer parts.closeStore()
	return runLive(ctx, cfg.HTTPAddr, parts, log)
}

// liveParts is the Service to run, the API to serve and what closes the store
// under both. db is nil when the store is in memory.
type liveParts struct {
	svc        *inputs.Service
	handler    http.Handler
	db         pinger
	closeStore func()
}

// buildLive makes the analyzer, profiles, store, Service and handler, in that
// order, and binds nothing; the first failing step ends it and leaves no store
// open.
func buildLive(ctx context.Context, live config.LiveMode, git rpc.Collector, clock inputs.Clock, log *slog.Logger) (liveParts, error) {
	analyzer, err := core.NewAnalyzer([]core.Adapter{k8s.New(), k8s.NewCluster()}, sets.NewIntervalSpace,
		core.Options{Limits: live.AnalysisLimits})
	if err != nil {
		return liveParts{}, fmt.Errorf("analyzer: %w", err)
	}
	profiles, err := liveProfiles(live)
	if err != nil {
		return liveParts{}, err
	}
	if profiles == nil {
		log.WarnContext(ctx, "no cluster profile file; every analysis assumes an unknown profile")
	} else {
		log.InfoContext(ctx, "cluster profile loaded", "file", live.ClusterProfileFile,
			"environments", slices.Sorted(maps.Keys(profiles)))
	}
	st, closeStore, err := openLiveStore(ctx, live, log)
	if err != nil {
		return liveParts{}, err
	}
	built := false
	defer func() {
		if !built {
			closeStore()
		}
	}()
	svc, err := inputs.New(ctx, inputs.Config{
		RegistrationsDir: live.RegistrationsDir,
		ReloadInterval:   registrationsReload,
		Git:              git,
		Heartbeat:        live.Heartbeat,
		ReadStore:        st,
		AnalysisStore:    st,
		Profiles:         profiles,
		Analyzer:         analyzer,
		Limits:           live.AnalysisLimits,
		AnalysisTimeout:  live.AnalysisTimeout,
		Log:              log.With("component", "inputs"),
		Clock:            clock,
	})
	if err != nil {
		return liveParts{}, fmt.Errorf("registrations folder %q: %w", live.RegistrationsDir, err)
	}
	set := liveSet{environments: svc.Environments, view: svc.View, rebuild: svc.Rebuild, analyses: st, analyzer: analyzer}
	h, err := api.NewHandler(api.Options{
		Analyses:       st,
		Environments:   set,
		Sources:        set,
		Explainer:      set,
		ExplainTimeout: explainTimeout,
		Log:            log,
	})
	if err != nil {
		return liveParts{}, err
	}
	log.InfoContext(ctx, "live mode", "registrations_dir", live.RegistrationsDir,
		"git_collector", live.GitCollectorAddr, "cluster_profile_file", live.ClusterProfileFile,
		"environments", svc.Environments())
	built = true
	db, _ := st.(pinger)
	return liveParts{svc: svc, handler: h, db: db, closeStore: closeStore}, nil
}

// runLive listens on addr and serves the handler beside the Service until ctx
// is done, then stops the Service and waits for it before returning.
func runLive(ctx context.Context, addr string, parts liveParts, log *slog.Logger) error {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithCancel(ctx)
	ran := make(chan struct{})
	go func() {
		defer close(ran)
		if err := parts.svc.Run(runCtx); err != nil {
			log.ErrorContext(runCtx, "inputs service stopped", "err", err)
		}
	}()
	h := withHealth(serverHandler(runCtx, parts.handler, log), parts.db, log)
	err = serve(runCtx, ln, h, log)
	cancel()
	<-ran
	return err
}

// liveProfiles returns the cluster profile file's profile for every
// environment in force in the registrations folder; nil without a profile
// file. Both are read once, so an environment a later reload adds has none.
func liveProfiles(live config.LiveMode) (map[string]model.ClusterProfile, error) {
	if live.ClusterProfileFile == "" {
		return nil, nil
	}
	data, err := readLocalFile(live.ClusterProfileFile)
	if err != nil {
		return nil, fmt.Errorf("cluster profile file %q: %w", live.ClusterProfileFile, err)
	}
	profile, err := inputs.LoadProfile(data)
	if err != nil {
		return nil, fmt.Errorf("cluster profile file %q: %w", live.ClusterProfileFile, err)
	}
	regs, _, err := inputs.LoadRegistrationsFolder(os.DirFS(live.RegistrationsDir))
	if err != nil {
		return nil, fmt.Errorf("registrations folder %q: %w", live.RegistrationsDir, err)
	}
	out := map[string]model.ClusterProfile{}
	for _, name := range regs.Environments() {
		out[name] = profile
	}
	return out, nil
}

// liveSet is live mode's api.EnvironmentLister, api.SourceLister and
// api.Explainer; its functions are inputs.Service's, and it is safe for
// concurrent use.
type liveSet struct {
	environments func() []string
	view         func(string) (inputs.View, error)
	rebuild      func(context.Context, model.Analysis) (model.Bundle, error)
	analyses     store.AnalysisStore
	analyzer     core.Analyzer
}

// Environments lists the environments the Service reports, each with the
// baseline in force and, when a newer baseline attempt did not succeed, that
// attempt. A store error other than store.ErrNotFound fails the list.
func (s liveSet) Environments(ctx context.Context) ([]api.Environment, error) {
	names := s.environments()
	out := make([]api.Environment, 0, len(names))
	for _, name := range names {
		refs, err := s.refs(ctx, name)
		if err != nil {
			return nil, fmt.Errorf("environment %q: %w", name, err)
		}
		out = append(out, api.NewEnvironment(name, refs))
	}
	return out, nil
}

// Sources lists the git sources of environment with the state the collector
// last reported and the read held. An undeclared environment wraps
// api.ErrEnvironmentNotFound. Reason and Message are kept only with an error
// state.
func (s liveSet) Sources(_ context.Context, environment string) ([]api.RegisteredSource, error) {
	v, err := s.view(environment)
	if errors.Is(err, inputs.ErrUnknownEnvironment) {
		return nil, fmt.Errorf("%w: %w", api.ErrEnvironmentNotFound, err)
	}
	if err != nil {
		return nil, err
	}
	var out []api.RegisteredSource
	for _, sv := range v.Sources {
		if sv.Source.Kind != model.SourceGit {
			continue
		}
		rs := api.NewRegisteredSource(sv.Source)
		rs.State = liveState(sv.State)
		if rs.State == model.SourceAccessError || rs.State == model.SourceReadError {
			rs.Reason, rs.Message = sv.Reason, sv.Message
		}
		rs.Revision, rs.ReadAt = sv.Revision, sv.ReadAt
		out = append(out, rs)
	}
	return out, nil
}

// liveState maps a collector state to the API's closed set: "" (no report
// yet) is connecting and a state this server does not know is read-error.
func liveState(st model.SourceState) model.SourceState {
	switch st {
	case "":
		return model.SourceConnecting
	case model.SourceConnecting, model.SourceConnected, model.SourceAccessError, model.SourceReadError:
		return st
	}
	return model.SourceReadError
}

// refs returns the baseline in force and a newer attempt, oldest first.
func (s liveSet) refs(ctx context.Context, name string) ([]api.AnalysisRef, error) {
	base, haveBase, err := foundAnalysis(s.analyses.LatestBaseline(ctx, name))
	if err != nil {
		return nil, err
	}
	attempt, haveAttempt, err := foundAnalysis(s.analyses.LatestBaselineAttempt(ctx, name))
	if err != nil {
		return nil, err
	}
	var refs []api.AnalysisRef
	if haveBase {
		refs = append(refs, analysisRef(base))
	}
	// IDs increase, so an attempt that is not newer is the baseline itself or
	// older, whichever order the two reads raced in.
	if haveAttempt && (!haveBase || attempt.ID > base.ID) {
		refs = append(refs, analysisRef(attempt))
	}
	return refs, nil
}

// foundAnalysis reports store.ErrNotFound as found == false with no error and
// passes any other error on.
func foundAnalysis(a model.Analysis, err error) (_ model.Analysis, found bool, _ error) {
	if errors.Is(err, store.ErrNotFound) {
		return model.Analysis{}, false, nil
	}
	return a, err == nil, err
}

func analysisRef(a model.Analysis) api.AnalysisRef {
	return api.AnalysisRef{ID: a.ID, Status: a.Status, CreatedAt: a.CreatedAt}
}

// Explain rebuilds a's Bundle and explains the path on it. An analysis that
// can no longer be rebuilt or explained wraps api.ErrExplainUnavailable.
func (s liveSet) Explain(ctx context.Context, a model.Analysis, k model.PathKey) (model.PathDetail, error) {
	b, err := s.rebuild(ctx, a)
	if err != nil {
		if errors.Is(err, inputs.ErrNotRebuildable) {
			return model.PathDetail{}, fmt.Errorf("%w: %w", api.ErrExplainUnavailable, err)
		}
		return model.PathDetail{}, err
	}
	d, err := s.analyzer.Explain(ctx, b, k)
	if errors.Is(err, core.ErrVersion) {
		return model.PathDetail{}, fmt.Errorf("%w: %w", api.ErrExplainUnavailable, err)
	}
	return d, err
}
