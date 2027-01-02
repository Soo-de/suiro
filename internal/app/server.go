package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/memory"
)

// explainTimeout bounds one path detail request.
const explainTimeout = 10 * time.Second

var errNoBundles = errors.New("no *.json bundle files")

// bundleHandler analyzes every bundle file in fsys and returns the API
// handler serving the results. It returns no handler when there is no bundle
// file or any one of them cannot be analyzed.
func bundleHandler(ctx context.Context, fsys fs.FS, log *slog.Logger) (http.Handler, error) {
	analyzer, err := localAnalyzer()
	if err != nil {
		return nil, err
	}
	analyses := memory.New(time.Now)
	set, err := loadBundles(ctx, fsys, analyzer, analyses, log)
	if err != nil {
		return nil, err
	}
	return api.NewHandler(api.Options{
		Analyses:       analyses,
		Environments:   set,
		Sources:        set,
		Explainer:      set,
		ExplainTimeout: explainTimeout,
		Log:            log,
	})
}

// bundleSet is what bundle mode knows beside the stored analyses. Nothing
// changes it after loadBundles, so it is safe for concurrent use.
type bundleSet struct {
	analyzer core.Analyzer
	// bundles holds the input of each loaded analysis, for Explain.
	bundles map[model.AnalysisID]model.Bundle
	// baselines has a key for every environment, also one without a baseline;
	// its refs are in save order.
	baselines map[string][]api.AnalysisRef
	// sources are the git sources of each loaded environment, with the
	// bundle's target-branch read of each.
	sources map[string][]api.RegisteredSource
}

// loadBundles analyzes and saves the *.json files of fsys in name order.
func loadBundles(ctx context.Context, fsys fs.FS, analyzer core.Analyzer, analyses store.AnalysisStore,
	log *slog.Logger,
) (*bundleSet, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}
	set := &bundleSet{
		analyzer:  analyzer,
		bundles:   map[model.AnalysisID]model.Bundle{},
		baselines: map[string][]api.AnalysisRef{},
		sources:   map[string][]api.RegisteredSource{},
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if err := set.load(ctx, fsys, e.Name(), analyses, log); err != nil {
			return nil, fmt.Errorf("bundle %s: %w", e.Name(), err)
		}
	}
	if len(set.bundles) == 0 {
		return nil, errNoBundles
	}
	return set, nil
}

// load adds the bundle file name to s and its analysis to analyses.
func (s *bundleSet) load(ctx context.Context, fsys fs.FS, name string, analyses store.AnalysisStore,
	log *slog.Logger,
) error {
	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		return err
	}
	read, hadBefore, err := readBundle(bytes.NewReader(data))
	if err != nil {
		return err
	}
	b, err := serverBundle(read, strings.TrimSuffix(name, ".json"), localLimits)
	if err != nil {
		return err
	}
	if hadBefore {
		log.WarnContext(ctx, "bundle mode ignores the before side", "file", name)
	}
	result, err := s.analyzer.Analyze(ctx, b)
	if err != nil {
		return err
	}
	id, err := analyses.SaveAnalysis(ctx, result)
	if err != nil {
		return err
	}
	rows, err := pathset.Open(result.Paths.Format, result.Paths.Dictionary)
	if err != nil {
		return err
	}
	saved, err := analyses.Analysis(ctx, id)
	if err != nil {
		return err
	}
	s.bundles[id] = b
	refs := s.baselines[saved.Environment]
	if saved.Kind == model.AnalysisBaseline {
		refs = append(refs, api.AnalysisRef{ID: id, Status: saved.Status, CreatedAt: saved.CreatedAt})
	}
	s.baselines[saved.Environment] = refs
	s.sources[saved.Environment] = bundleSources(b)
	log.InfoContext(ctx, "analyzed bundle", "file", name, "analysis", id, "environment", saved.Environment,
		"kind", saved.Kind, "status", saved.Status, "paths", rows.Totals().Paths)
	return nil
}

// Environments implements api.EnvironmentLister, in no particular order.
func (s *bundleSet) Environments(context.Context) ([]api.Environment, error) {
	out := make([]api.Environment, 0, len(s.baselines))
	for name, refs := range s.baselines {
		out = append(out, api.NewEnvironment(name, refs))
	}
	return out, nil
}

// bundleSources lists the git sources of b with the revision and finish time
// of b's target-branch snapshot of each, and no state: bundle mode watches no
// collector.
func bundleSources(b model.Bundle) []api.RegisteredSource {
	reads := map[model.SourceID]model.Snapshot{}
	for _, snap := range b.Snapshots {
		if snap.Key.PullRequest == 0 {
			reads[snap.Key.Source] = snap
		}
	}
	var out []api.RegisteredSource
	for _, src := range b.Sources {
		if src.Kind != model.SourceGit {
			continue
		}
		rs := api.NewRegisteredSource(src)
		if snap, ok := reads[src.ID]; ok {
			rs.Revision, rs.ReadAt = snap.Revision, snap.ReadFinishedAt
		}
		out = append(out, rs)
	}
	return out
}

// Sources implements api.SourceLister from the bundle file of environment.
func (s *bundleSet) Sources(_ context.Context, environment string) (api.SourceList, error) {
	items, ok := s.sources[environment]
	if !ok {
		return api.SourceList{}, fmt.Errorf("no bundle of environment %q: %w", environment, api.ErrEnvironmentNotFound)
	}
	return api.SourceList{Items: items}, nil
}

// Explain implements api.Explainer from the bundle a was analyzed from.
func (s *bundleSet) Explain(ctx context.Context, a model.Analysis, k model.PathKey) (model.PathDetail, error) {
	b, ok := s.bundles[a.ID]
	if !ok {
		return model.PathDetail{}, fmt.Errorf("no bundle of analysis %d: %w", a.ID, api.ErrExplainUnavailable)
	}
	d, err := s.analyzer.Explain(ctx, b, k)
	if errors.Is(err, core.ErrVersion) {
		err = fmt.Errorf("%w: %w", api.ErrExplainUnavailable, err)
	}
	return d, err
}

// Time limits of the HTTP server.
const (
	readHeaderTimeout = 10 * time.Second
	idleTimeout       = 120 * time.Second
	shutdownTimeout   = 10 * time.Second
)

// serve serves h on ln until ctx is done, then gives running requests
// shutdownTimeout to finish, cuts off the rest and returns nil. It errors when
// serving fails, and closes ln in every case.
func serve(ctx context.Context, ln net.Listener, h http.Handler, log *slog.Logger) error {
	srv := &http.Server{Handler: h, ReadHeaderTimeout: readHeaderTimeout, IdleTimeout: idleTimeout}
	log.InfoContext(ctx, "serving", "addr", ln.Addr().String())
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(ln) }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	// ctx is done already, so the shutdown budget must not inherit that.
	stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(stop); err != nil {
		log.WarnContext(stop, "shutdown cut off running requests", "err", err)
		// The process is stopping; a failed close changes nothing.
		_ = srv.Close()
	}
	// Serve may not have reached ln yet, and may have failed before the shutdown.
	if err := <-failed; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
