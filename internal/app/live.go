package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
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
	"github.com/Soo-de/suiro/internal/store/postgres"
)

// ErrServerMode is returned by RunServer unless exactly one of bundle mode
// and live mode is set.
var ErrServerMode = errors.New("server: set exactly one of SUIRO_BUNDLE_DIR (bundle mode) and SUIRO_REGISTRATIONS_DIR (live mode)")

// registrationsReload is how often live mode scans the registrations folder.
const registrationsReload = 10 * time.Second

// serveLive builds live mode over git and, when its address is set, the
// cloud-collector, then listens on cfg.HTTPAddr and runs the inputs Service
// beside the API until ctx is done. A nil clock is the system clock. It errors
// before listening unless every part built, and returns only after the
// Service's goroutines have returned and the store is closed.
func serveLive(ctx context.Context, cfg config.Server, git rpc.Collector, clock inputs.Clock, log *slog.Logger) error {
	// cloud stays a nil interface without an address: a nil client in it would
	// count as a collector.
	var cloud rpc.Collector
	if addr := cfg.Live.CloudCollectorAddr; addr != "" {
		client, err := rpc.NewCollectorClient(addr, cfg.Live.MessageLimit)
		if err != nil {
			return fmt.Errorf("cloud collector client: %w", err)
		}
		defer client.Close() //nolint:errcheck // nothing to do about a failed close at exit
		cloud = client
	}
	parts, err := buildLive(ctx, *cfg.Live, git, cloud, clock, log)
	if err != nil {
		return err
	}
	defer parts.closeStore()
	return runLive(ctx, cfg.HTTPAddr, parts, log)
}

// liveParts is the Service to run, the API to serve and what closes the store
// under both. db is nil when the store is in memory; expirer is nil then and
// when keep holds no period.
type liveParts struct {
	svc        *inputs.Service
	handler    http.Handler
	db         pinger
	expirer    expirer
	keep       postgres.Retention
	closeStore func()
}

// buildLive makes the analyzer, profile, store, Service and handler, in that
// order, and binds nothing; the first failing step ends it and leaves no store
// open.
func buildLive(ctx context.Context, live config.LiveMode, git, cloud rpc.Collector, clock inputs.Clock, log *slog.Logger) (liveParts, error) {
	// A registration may only declare the kinds these adapters read.
	adapters := []core.Adapter{k8s.New(), k8s.NewCluster()}
	kinds := make([]model.SourceKind, len(adapters))
	for i, a := range adapters {
		kinds[i] = a.Kind()
	}
	analyzer, err := core.NewAnalyzer(adapters, sets.NewIntervalSpace, core.Options{Limits: live.AnalysisLimits})
	if err != nil {
		return liveParts{}, fmt.Errorf("analyzer: %w", err)
	}
	profile, err := liveProfile(live)
	if err != nil {
		return liveParts{}, err
	}
	if live.ClusterProfileFile == "" {
		log.WarnContext(ctx, "no cluster profile file; an environment without its own profile is analyzed with an unknown one")
	} else {
		log.InfoContext(ctx, "cluster profile loaded", "file", live.ClusterProfileFile)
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
		Cloud:            cloud,
		Heartbeat:        live.Heartbeat,
		Kinds:            kinds,
		StaleAfter:       live.StaleAfter,
		ReadStore:        st,
		AnalysisStore:    st,
		GlobalProfile:    profile,
		Analyzer:         analyzer,
		Limits:           live.AnalysisLimits,
		AnalysisTimeout:  live.AnalysisTimeout,
		ParallelAnalyses: live.ParallelAnalyses,
		Log:              log.With("component", "inputs"),
		Clock:            clock,
	})
	if err != nil {
		return liveParts{}, fmt.Errorf("registrations folder %q: %w", live.RegistrationsDir, err)
	}
	set := liveSet{
		environments: svc.Environments, view: svc.View, rebuild: shareOpening(svc.Rebuild), analyses: st, analyzer: analyzer,
		registrationFiles: svc.RegistrationFiles, folderError: svc.FolderError,
	}
	h, err := api.NewHandler(api.Options{
		Analyses:       st,
		Environments:   set,
		Sources:        set,
		Registrations:  set,
		Explainer:      set,
		ExplainTimeout: explainTimeout,
		Log:            log,
	})
	if err != nil {
		return liveParts{}, err
	}
	log.InfoContext(ctx, "live mode", "registrations_dir", live.RegistrationsDir,
		"git_collector", live.GitCollectorAddr, "cloud_collector", live.CloudCollectorAddr,
		"cluster_profile_file", live.ClusterProfileFile,
		"environments", svc.Environments())
	built = true
	db, _ := st.(pinger)
	keep := postgres.Retention{Maps: live.MapRetention, Events: live.EventRetention}
	var exp expirer
	if keep != (postgres.Retention{}) {
		exp, _ = st.(expirer)
	}
	return liveParts{svc: svc, handler: h, db: db, expirer: exp, keep: keep, closeStore: closeStore}, nil
}

// runLive listens on addr and serves the handler beside the Service and
// retention until ctx is done, then stops both and waits for them before
// returning.
func runLive(ctx context.Context, addr string, parts liveParts, log *slog.Logger) error {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithCancel(ctx)
	var running sync.WaitGroup
	running.Go(func() {
		if err := parts.svc.Run(runCtx); err != nil {
			log.ErrorContext(runCtx, "inputs service stopped", "err", err)
		}
	})
	if parts.expirer != nil {
		running.Go(func() { runRetention(runCtx, parts.expirer, parts.keep, log) })
	}
	h := withHealth(serverHandler(runCtx, parts.handler, log), parts.db, log)
	err = serve(runCtx, ln, h, log)
	cancel()
	running.Wait()
	return err
}

// liveProfile returns the cluster profile file's profile, read once; zero
// without one.
func liveProfile(live config.LiveMode) (model.ClusterProfile, error) {
	if live.ClusterProfileFile == "" {
		return model.ClusterProfile{}, nil
	}
	data, err := readLocalFile(live.ClusterProfileFile)
	if err != nil {
		return model.ClusterProfile{}, fmt.Errorf("cluster profile file %q: %w", live.ClusterProfileFile, err)
	}
	profile, err := inputs.LoadProfile(data)
	if err != nil {
		return model.ClusterProfile{}, fmt.Errorf("cluster profile file %q: %w", live.ClusterProfileFile, err)
	}
	return profile, nil
}

// liveSet is live mode's api.EnvironmentLister, api.SourceLister,
// api.RegistrationLister and api.Explainer; its functions are inputs.Service's,
// and it is safe for concurrent use.
type liveSet struct {
	environments func() []string
	view         func(string) (inputs.View, error)
	rebuild      func(context.Context, model.Analysis) (model.Bundle, error)
	analyses     store.AnalysisStore
	analyzer     core.Analyzer

	registrationFiles func() []inputs.RegistrationFile
	folderError       func() string
}

// Environments lists the environments the Service reports, each with the
// baseline in force and, when a newer baseline attempt did not succeed, that
// attempt. A store error fails the list.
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
// last reported and the read held, and the collectors that read any source of
// it. An undeclared environment wraps api.ErrEnvironmentNotFound. Reason and
// Message are kept only with an error state.
func (s liveSet) Sources(_ context.Context, environment string) (api.SourceList, error) {
	v, err := s.view(environment)
	if errors.Is(err, inputs.ErrUnknownEnvironment) {
		return api.SourceList{}, fmt.Errorf("%w: %w", api.ErrEnvironmentNotFound, err)
	}
	if err != nil {
		return api.SourceList{}, err
	}
	var out api.SourceList
	for _, c := range v.Collectors {
		out.Collectors = append(out.Collectors, api.Collector{Name: c.Name, Silent: c.Silent, LastHeardAt: c.LastHeardAt})
	}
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
		out.Items = append(out.Items, rs)
	}
	return out, nil
}

// Registrations lists the registration files of the last good scan.
func (s liveSet) Registrations(context.Context) (api.RegistrationList, error) {
	// The error is read first: it is cleared only once the files of the good
	// scan are published, so old files never look current.
	out := api.RegistrationList{FolderError: s.folderError()}
	for _, f := range s.registrationFiles() {
		out.Items = append(out.Items, liveRegistration(f))
	}
	return out, nil
}

// liveRegistration gives f its state. A refusal outranks a left-out reason:
// the content must load before a conflict matters.
func liveRegistration(f inputs.RegistrationFile) api.Registration {
	r := api.Registration{
		Path: f.Path, Kind: f.Identity.Kind, Name: f.Identity.Name, Team: f.Identity.Team,
		Environment: f.Identity.Environment, State: api.RegistrationInForce,
	}
	switch {
	case f.Refused != "":
		r.State, r.Reason, r.EarlierInForce = api.RegistrationRefused, f.Refused, f.InForce()
	case f.LeftOut != "":
		r.State, r.Reason = api.RegistrationLeftOut, f.LeftOut
	}
	return r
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

// refs returns the baseline in force and a newer attempt, oldest first. It reads
// the short records only, so a damaged document hides no environment.
func (s liveSet) refs(ctx context.Context, name string) ([]api.AnalysisRef, error) {
	f := store.AnalysisFilter{Environment: name, Kind: model.AnalysisBaseline, Completed: true}
	base, err := s.newest(ctx, f)
	if err != nil {
		return nil, err
	}
	f.Completed = false
	attempt, err := s.newest(ctx, f)
	if err != nil {
		return nil, err
	}
	var refs []api.AnalysisRef
	if base != nil {
		refs = append(refs, *base)
	}
	// IDs increase, so an attempt that is not newer is the baseline itself or
	// older, whichever order the two reads raced in.
	if attempt != nil && (base == nil || attempt.ID > base.ID) {
		refs = append(refs, *attempt)
	}
	return refs, nil
}

// newest refers to the newest analysis f keeps, or nil when there is none.
func (s liveSet) newest(ctx context.Context, f store.AnalysisFilter) (*api.AnalysisRef, error) {
	page, err := s.analyses.Analyses(ctx, f, 0, 1)
	if err != nil || len(page.Records) == 0 {
		return nil, err
	}
	r := page.Records[0]
	return &api.AnalysisRef{ID: r.ID, Status: r.Status, CreatedAt: r.CreatedAt}, nil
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
