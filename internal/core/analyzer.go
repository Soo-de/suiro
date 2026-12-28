package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"

	"github.com/Soo-de/suiro/internal/core/sets"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
	"github.com/Soo-de/suiro/internal/recent"
)

// ErrNoPath is returned by Explain for a key that names no path of the
// Bundle.
var ErrNoPath = errors.New("core: no such path")

// ErrVersion is returned by Analyze and Explain for a Bundle whose
// SchemaVersion or AlgorithmVersion is not this build's.
var ErrVersion = errors.New("core: bundle of another schema or algorithm version")

// NewAnalyzer returns the Analyzer that translates each snapshot with the
// adapter of its kind, builds every set from a Space that newSpace returns
// (one per analysis and per environment prepared for Explain, building every
// set a parallel step reads before that step starts, see sets.Space) and runs
// under opts. It keeps the environments Explain prepared last, as many as fit
// a share of the Go memory limit at this call, each for an hour after its last
// use. It errors when an adapter is nil, two adapters share a Kind,
// newSpace is nil, or a limit in opts is not positive.
func NewAnalyzer(adapters []Adapter, newSpace func() sets.Space, opts Options) (Analyzer, error) {
	byKind := make(map[model.SourceKind]Adapter, len(adapters))
	for i, a := range adapters {
		if a == nil {
			return nil, fmt.Errorf("core: adapter %d is nil", i)
		}
		if byKind[a.Kind()] != nil {
			return nil, fmt.Errorf("core: two adapters of kind %q", a.Kind())
		}
		byKind[a.Kind()] = a
	}
	if newSpace == nil {
		return nil, errors.New("core: newSpace is nil")
	}
	l := opts.Limits
	if min(l.Endpoints, l.Rules, l.PrefixesPerEndpoint, l.PortRangesPerPair, l.Evaluations) <= 0 {
		return nil, fmt.Errorf("core: every limit must be positive: %+v", l)
	}
	return &analyzer{
		adapters: byKind, newSpace: newSpace, opts: opts,
		kept: recent.Cache[*explainable]{
			Bound: keptSize(debug.SetMemoryLimit(-1)), // -1 only reads it
			Size:  (*explainable).size,
			Idle:  keptIdle,
		},
		building: make(chan struct{}, 1),
	}, nil
}

type analyzer struct {
	adapters map[model.SourceKind]Adapter
	newSpace func() sets.Space
	opts     Options
	// kept are the environments Explain prepared last, by fingerprint.
	kept recent.Cache[*explainable]
	// building holds the turn of the one environment being prepared.
	building chan struct{}
}

// Options are the settings an Analyzer is built with. Limits live here and
// not in the Bundle, so a pull request cannot raise them.
type Options struct {
	// Limits are the counter limits of every analysis; each must be
	// positive. Analyze copies them into model.Analysis.Limits.
	Limits model.Limits
}

// Analyzer is the engine's entry point. inputs calls it in the server for
// every Bundle it does not skip (see package inputs); the CLI's local mode
// (suiro analyze --bundle, see package app) calls it in process on a Bundle
// read from a file. It performs no I/O: everything it reads is in the
// Bundle. Pairs are independent, so it computes them in parallel, up to
// GOMAXPROCS at a time, and takes their results in canonical order: the
// output does not depend on scheduling, and parallelism shortens
// the time without changing what any limit counts.
type Analyzer interface {
	// Analyze computes the analysis of b in the steps the package comment
	// lists. Status is AnalysisDone, or AnalysisPartial when an input- or
	// partial-level reason holds, a reached limit included (see
	// model.Limits). The result passes pathset.Validate. Analyze
	// returns an error only when it cannot run at all (a Bundle of another
	// version, ErrVersion; a canceled ctx or one past its deadline; a source
	// or snapshot of a kind no adapter reads; a fragment that fails
	// model.Fragment.Validate or holds an expectation that is not required,
	// which is an adapter bug; a rule set it cannot evaluate (a forbidden
	// entry of another kind or without ports, a port range with From > To or
	// an undeclared protocol, an unknown hygiene check or mode, an empty or
	// repeated rule ID across forbidden and hygiene rules); a Before it
	// compares (one the Bundle's Problems do not mark
	// model.ReasonBeforeOutdated) that inputs should have marked outdated:
	// no ID, another SchemaVersion or AlgorithmVersion, a status other than
	// done or partial, or a failed pathset.ValidateBefore, as of paths of
	// a pair that do not partition both protocols' ports or disagree on
	// SameNode, or of Paths that were not read or are damaged);
	// it then returns no partial result, and an error from ctx wraps
	// ctx.Err(). With a compared Before it sets Base to its ID, computes
	// the changes, marks New as model.Finding.New defines and sets Transition,
	// without Causes, to the From, Added and Verdicts VerdictChanges gives for
	// Before and the result; with none, Base is 0, there are no changes, Transition is
	// nil and every finding is New. It never sets Sources.
	// Unusable content becomes Undetermined steps and Unknown verdicts with
	// reasons, never an error and never a clean result.
	Analyze(ctx context.Context, b model.Bundle) (model.Analysis, error)

	// Explain recomputes the path keyed k from b with the same steps
	// Analyze takes, so the detail agrees with the Path that Analyze
	// returns for k (see model.PathDetail). A k that Analyze would not
	// return (an endpoint not in b, a pair that is not computed, a port
	// range that is not exactly one path's) returns ErrNoPath; other errors
	// are those of Analyze. A Bundle rebuilt for a stored analysis carries
	// that analysis's versions, so the detail of one made by another
	// version returns ErrVersion and is shown as no longer available, like
	// one whose snapshots were removed.
	Explain(ctx context.Context, b model.Bundle, k model.PathKey) (model.PathDetail, error)
}

// Explain implements Analyzer.
func (a *analyzer) Explain(ctx context.Context, b model.Bundle, k model.PathKey) (model.PathDetail, error) {
	fail := func(err error) (model.PathDetail, error) {
		return model.PathDetail{}, fmt.Errorf("core: explain: %w", err)
	}
	// Every call checks, kept environment or not: the key covers neither the
	// content of the rules nor ctx. The Before changes no path.
	if _, err := check(ctx, b); err != nil {
		return fail(err)
	}
	// Computed here: b.Fingerprint is the caller's word.
	key, err := model.ComputeFingerprint(b, a.opts.Limits)
	if err != nil {
		return fail(err)
	}
	p, err := a.kept.Get(ctx, string(key), func(ctx context.Context) (*explainable, error) {
		return a.prepareExplainable(ctx, b)
	})
	if err != nil {
		return fail(err)
	}
	detail, err := p.explain(ctx, k)
	if err != nil {
		return fail(err)
	}
	return detail, nil
}

// Analyze implements Analyzer.
func (a *analyzer) Analyze(ctx context.Context, b model.Bundle) (model.Analysis, error) {
	fail := func(err error) (model.Analysis, error) {
		return model.Analysis{}, fmt.Errorf("core: analyze: %w", err)
	}
	dictionary, err := check(ctx, b)
	if err != nil {
		return fail(err)
	}
	p, err := a.prepare(ctx, b)
	if err != nil {
		return fail(err)
	}
	p.before = dictionary
	out := a.envelope(b)
	out.Profile = p.profile
	for _, n := range p.nodes {
		out.Endpoints = append(out.Endpoints, n.Endpoint)
	}
	before := compared(b)
	var old beforeRows
	var steps sourceSteps
	if before != nil {
		out.Base = before.ID
		old = beforeRows{dictionary: p.before, packets: before.Paths.Packets}
		steps.comparer = newComparer(p.space, before.Endpoints, out.Endpoints)
	}
	steps.judging = p.openJudging(b.Rules, b.Sources, out.Endpoints, before)
	// The writer names out by its Fingerprint and Base, so both are set by now.
	steps.rows = pathset.NewWriter(out)
	if before != nil {
		// It names the set as steps.rows does.
		steps.verdicts = newVerdictList(*before, out)
	}
	reached, err := p.run(ctx, a.opts.Limits, old, steps.visit)
	if err != nil {
		return fail(err)
	}
	if out.Paths, err = steps.rows.Finish(); err != nil {
		return fail(err)
	}
	if before != nil {
		if out.Transition, err = steps.verdicts.transition(); err != nil {
			return fail(err)
		}
	}
	findings, raised := steps.judging.close()
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	out.Findings = findings
	out.Problems, out.Status = report(slices.Concat(p.problems, reached, raised))
	return out, nil
}

// prepared is what steps 1 to 3 make of a Bundle.
type prepared struct {
	merged
	profile model.ClusterProfile
	labels  namespaceSources
	// nodes are the endpoints sorted by Key.
	nodes []*node
	needs limitNeeds
	// space is the analysis's one Space; step 5 reuses it between the windows
	// of step 4, whose workers never touch it.
	space sets.Space
	// views are the labels of every workload namespace.
	views     map[string]labelView
	overrides overrides
	// before opens the packets of the Before, nil when none is compared.
	before *pathset.Dictionary
}

// check errors for a Bundle this build cannot analyze at all. It returns the
// opened dictionary of the Before to compare, nil when there is none.
func check(ctx context.Context, b model.Bundle) (*pathset.Dictionary, error) {
	if b.SchemaVersion != model.SchemaVersion || b.AlgorithmVersion != model.AlgorithmVersion {
		return nil, fmt.Errorf("%w: schema %d, algorithm %d", ErrVersion, b.SchemaVersion, b.AlgorithmVersion)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := checkRules(b.Rules); err != nil {
		return nil, err
	}
	if before := compared(b); before != nil {
		return checkBefore(before)
	}
	return nil, nil
}

// prepare takes the serial steps that come before any pair is evaluated, for
// a Bundle that passed check.
func (a *analyzer) prepare(ctx context.Context, b model.Bundle) (*prepared, error) {
	fragments, err := a.translate(ctx, b)
	if err != nil {
		return nil, err
	}
	p := &prepared{merged: merge(b, fragments)}
	profile, problems, err := mergeProfile(b.Profile, fragments)
	if err != nil {
		return nil, err
	}
	p.profile = profile
	p.problems = append(p.problems, problems...)
	labels, problems := namespaceLabels(b, fragments, p.merged, profile)
	p.labels = labels
	p.problems = append(p.problems, problems...)
	// One Space serves the whole analysis: only these serial steps and step 5 build sets.
	space := a.newSpace()
	p.space = space
	p.nodes, p.needs = buildEndpoints(space, p.merged, profile, a.opts.Limits)
	egress := p.indexTargets(space)
	p.problems = append(p.problems, p.unresolvedPorts(egress)...)
	p.applyProblems(b)
	return p, nil
}

// envelope is the result with everything that is copied from the Bundle and
// the options, and every list that must not be nil empty. Paths are left out.
func (a *analyzer) envelope(b model.Bundle) model.Analysis {
	out := model.Analysis{
		Kind:             b.Kind,
		Environment:      b.Environment,
		Fingerprint:      b.Fingerprint,
		ToolVersion:      b.ToolVersion,
		SchemaVersion:    b.SchemaVersion,
		AlgorithmVersion: b.AlgorithmVersion,
		RuleSetVersion:   b.Rules.Version,
		Limits:           a.opts.Limits,
		Inputs:           make([]model.SnapshotRef, 0, len(b.Snapshots)),
		UsedNamespaces:   b.UsedNamespaces,
		Endpoints:        []model.Endpoint{},
		// Sorted by value.
		Unexamined: []model.Unexamined{
			model.UnexaminedApplication, model.UnexaminedCloudLayer, model.UnexaminedHostFirewall,
			model.UnexaminedIPv6, model.UnexaminedTLS, model.UnexaminedPairs,
		},
	}
	if b.PullRequest != nil {
		pr := *b.PullRequest
		out.PullRequest = &pr
	}
	for _, s := range b.Snapshots {
		out.Inputs = append(out.Inputs, model.SnapshotRef{Key: s.Key, Revision: s.Revision, Digest: s.Digest})
	}
	slices.SortFunc(out.Inputs, func(p, q model.SnapshotRef) int {
		return cmp.Or(cmp.Compare(p.Key.Source, q.Key.Source), cmp.Compare(p.Key.PullRequest, q.Key.PullRequest))
	})
	return out
}

// report returns the problems in canonical order, sharing no memory with
// their sources, and the status they give the analysis.
func report(problems []sourced) ([]model.Problem, model.AnalysisStatus) {
	status := model.AnalysisDone
	var out []model.Problem
	for _, p := range problems {
		q := p.Problem
		if q.Origin != nil {
			origin := *q.Origin
			q.Origin = &origin
		}
		if level := model.LevelOf(q.Reason); level == model.LevelInput || level == model.LevelPartial {
			status = model.AnalysisPartial
		}
		out = append(out, q)
	}
	slices.SortFunc(out, compareProblem)
	return out, status
}
