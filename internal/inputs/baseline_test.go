package inputs_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/testutil"
)

// fakeLoopReads wraps a ReadStore whose Snapshot can report chosen digests as
// gone (store.ErrNotFound) or fail for every digest.
type fakeLoopReads struct {
	store.ReadStore

	mu      sync.Mutex
	missing map[model.Digest]bool
	err     error
}

func (s *fakeLoopReads) Snapshot(ctx context.Context, key model.ReadKey, d model.Digest) (model.Snapshot, error) {
	s.mu.Lock()
	gone, err := s.missing[d], s.err
	s.mu.Unlock()
	if err != nil {
		return model.Snapshot{}, err
	}
	if gone {
		return model.Snapshot{}, store.ErrNotFound
	}
	return s.ReadStore.Snapshot(ctx, key, d)
}

func (s *fakeLoopReads) setMissing(d model.Digest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.missing[d] = true
}

func (s *fakeLoopReads) setErr(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

// testLoopStartReads is testLoopStart with a read store whose Snapshot the
// test controls.
func testLoopStartReads(t *testing.T, yaml string, mods ...func(*inputs.Config)) (*testLoopRun, *fakeWatch, *fakeLoopReads) {
	t.Helper()
	h := testServiceSetup(t, yaml)
	rs := &fakeLoopReads{ReadStore: h.reads, missing: map[model.Digest]bool{}}
	all := append([]func(*inputs.Config){func(c *inputs.Config) { c.ReadStore = rs }}, mods...)
	lr := h.startLoop(t, all...)
	return lr, h.git.nextWatch(t), rs
}

// testLoopFireUntilLog fires QuietPeriod waits as the worker asks for them
// until it has logged msg n times. A wait the worker asked for after that
// log is returned unfired; nil when none was taken yet.
func testLoopFireUntilLog(t *testing.T, lr *testLoopRun, msg string, n int) *fakeTimer {
	t.Helper()
	pending := lr.h.clock.pending(inputs.QuietPeriod)
	deadline := time.After(fakeDeadline)
	for {
		if len(lr.logs.named(msg)) >= n {
			return nil
		}
		select {
		case tm := <-pending:
			if len(lr.logs.named(msg)) >= n {
				return tm
			}
			tm.fire()
		case <-time.After(time.Millisecond):
		case <-deadline:
			t.Fatalf("timed out waiting for log %q; have %v", msg, fakeAllRecords(lr.logs))
		}
	}
}

// testLoopRetryWait returns the QuietPeriod wait the worker asked for after a
// postponed run, given what testLoopFireUntilLog returned.
func testLoopRetryWait(t *testing.T, lr *testLoopRun, got *fakeTimer) *fakeTimer {
	t.Helper()
	if got != nil {
		return got
	}
	return lr.h.clock.next(t, inputs.QuietPeriod)
}

func testLoopSameApp(name string) testApp {
	return testApp{"t", name, "prod", fakeRepo, "deploy", "shared"}
}

// testLoopUnsorted is a profile whose lists are unsorted, with a repeat.
func testLoopUnsorted() model.ClusterProfile {
	return model.ClusterProfile{
		NetworkPolicyEnforcement: model.ToggleOn,
		NodeGroups: []model.NodeGroup{{
			Name: "workers", Subnets: []string{"subnet-b", "subnet-a", "subnet-b"}, SecurityGroups: []string{"sg-1", "sg-2"},
		}},
	}
}

// testLoopSorted is testLoopUnsorted as the Bundle must carry it.
func testLoopSorted() model.ClusterProfile {
	p := testLoopUnsorted()
	p.NodeGroups = []model.NodeGroup{{
		Name: "workers", Subnets: []string{"subnet-a", "subnet-b"}, SecurityGroups: []string{"sg-1", "sg-2"},
	}}
	return p
}

func TestServiceBundleFromTheView(t *testing.T) {
	yaml := testRegistrations([]string{"prod"}, testLoopSameApp("a"), testLoopSameApp("b"),
		fakeApp("c", "prod"))
	lr, w := testLoopStart(t, yaml)
	a, b := fakeSnapshot(t, "prod/t/a", "shared"), fakeSnapshot(t, "prod/t/b", "shared")
	lr.publish(t, w, a, 1)
	lr.propagate()
	lr.publish(t, w, b, 1)
	lr.propagate()
	w.emit(t, fakeError("prod/t/c", model.SourceReadError, model.ReasonSourcePathMissing, "path missing"))
	lr.propagate()
	lr.h.clock.next(t, inputs.FirstBaselineWait)

	got := lr.untilAnalysis(t)
	lr.awaitSave(t)

	if want := testSources(t, testLoad(t, yaml), "prod", model.ClusterProfile{}); !reflect.DeepEqual(got.Sources, want) {
		t.Errorf("Sources = %+v, want the View's %+v", got.Sources, want)
	}
	var digests []model.Digest
	for _, s := range got.Snapshots {
		digests = append(digests, s.Digest)
	}
	if want := []model.Digest{a.Digest, b.Digest}; !slices.Equal(digests, want) {
		t.Errorf("snapshot digests = %v, want the held reads %v", digests, want)
	}
	if got.Kind != model.AnalysisBaseline || got.Environment != "prod" {
		t.Errorf("Kind, Environment = %q, %q", got.Kind, got.Environment)
	}
	if got := testLoopReasons(got, "prod/t/c"); !slices.Contains(got, model.ReasonSourceUnread) {
		t.Errorf("problems of prod/t/c = %v, want source-unread", got)
	}
	overlaps := 0
	for _, p := range got.Problems {
		if p.Reason == model.ReasonRegistrationOverlap {
			overlaps++
		}
	}
	if overlaps != 2 {
		t.Errorf("%d registration-overlap problems, want 2: %+v", overlaps, got.Problems)
	}
	fp, err := model.ComputeFingerprint(got, testServiceLimits)
	if err != nil {
		t.Fatal(err)
	}
	if got.Fingerprint == "" || got.Fingerprint != fp {
		t.Errorf("Fingerprint = %q, want ComputeFingerprint %q", got.Fingerprint, fp)
	}
	if got.SchemaVersion != model.SchemaVersion || got.AlgorithmVersion != model.AlgorithmVersion {
		t.Errorf("versions = %d, %d, want the build's", got.SchemaVersion, got.AlgorithmVersion)
	}
}

func TestServiceBundleProfile(t *testing.T) {
	t.Run("Profiles without a ProfileStore", func(t *testing.T) {
		lr, w := testLoopStart(t, testLoopTwoSources(), func(c *inputs.Config) {
			c.Profiles = map[string]model.ClusterProfile{"prod": testLoopUnsorted()}
		})
		lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")
		lr.propagate()
		got := lr.untilAnalysis(t)
		if !reflect.DeepEqual(got.Profile, testLoopSorted()) {
			t.Errorf("Profile = %#v, want %#v", got.Profile, testLoopSorted())
		}
	})
	t.Run("the ProfileStore wins and its Sources are dropped", func(t *testing.T) {
		stored := testLoopUnsorted()
		stored.CNI = "from-store"
		stored.Sources = map[string]model.ProfileSource{"cni": model.ProfileFromAdmin}
		lr, w := testLoopStart(t, testLoopTwoSources(), func(c *inputs.Config) {
			c.Profiles = map[string]model.ClusterProfile{"prod": {CNI: "from-map"}}
			c.ProfileStore = fakeProfileStore{profiles: map[string]model.ClusterProfile{"prod": stored}}
		})
		lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")
		lr.propagate()
		got := lr.untilAnalysis(t)
		want := testLoopSorted()
		want.CNI = "from-store"
		if !reflect.DeepEqual(got.Profile, want) {
			t.Errorf("Profile = %#v, want %#v", got.Profile, want)
		}
		if got.Profile.Sources != nil {
			t.Errorf("Profile.Sources = %v, want nil", got.Profile.Sources)
		}
	})
	t.Run("changing Profiles after New changes no Bundle", func(t *testing.T) {
		profiles := map[string]model.ClusterProfile{"prod": testLoopUnsorted()}
		lr, w := testLoopStart(t, testLoopTwoSources(), func(c *inputs.Config) { c.Profiles = profiles })
		profiles["prod"] = model.ClusterProfile{CNI: "changed"}
		profiles["dev"] = model.ClusterProfile{CNI: "other"}
		lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")
		lr.propagate()
		got := lr.untilAnalysis(t)
		if !reflect.DeepEqual(got.Profile, testLoopSorted()) {
			t.Errorf("Profile = %#v, want the one given to New, %#v", got.Profile, testLoopSorted())
		}
	})
	t.Run("no profile at all", func(t *testing.T) {
		lr, w := testLoopStart(t, testLoopTwoSources())
		lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")
		lr.propagate()
		got := lr.untilAnalysis(t)
		if !reflect.DeepEqual(got.Profile, model.ClusterProfile{}) {
			t.Errorf("Profile = %#v, want the zero profile", got.Profile)
		}
	})
}

func TestServiceBundleRules(t *testing.T) {
	t.Run("the rule store is asked for version 0", func(t *testing.T) {
		rs := model.RuleSet{Version: 7}
		rules := &fakeRuleStore{get: func(int64) (model.RuleSet, error) { return rs, nil }}
		lr, w := testLoopStart(t, testLoopTwoSources(), func(c *inputs.Config) { c.RuleStore = rules })
		lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")
		lr.propagate()
		got := lr.untilAnalysis(t)
		saved := lr.awaitSave(t)
		if !reflect.DeepEqual(got.Rules, rs) {
			t.Errorf("Rules = %+v, want %+v", got.Rules, rs)
		}
		if saved.analysis.RuleSetVersion != 7 {
			t.Errorf("saved RuleSetVersion = %d, want 7", saved.analysis.RuleSetVersion)
		}
		if asked := rules.calls(); len(asked) == 0 || slices.ContainsFunc(asked, func(v int64) bool { return v != 0 }) {
			t.Errorf("RuleSet asked for versions %v, want only 0", asked)
		}
	})
	t.Run("no rule store", func(t *testing.T) {
		lr, w := testLoopStart(t, testLoopTwoSources())
		lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")
		lr.propagate()
		got := lr.untilAnalysis(t)
		if !reflect.DeepEqual(got.Rules, model.RuleSet{}) {
			t.Errorf("Rules = %+v, want the empty rule set", got.Rules)
		}
	})
}

func TestServiceBundleBeforeIsTheBaselineInForce(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")
	lr.propagate()
	first := lr.firstBaseline(t)
	lr.quiesce(t)
	if b := lr.an.calls()[0]; b.Before != nil {
		t.Errorf("first Bundle's Before = %+v, want nil", b.Before)
	}
	if first.Base != 0 {
		t.Errorf("first baseline's Base = %d, want 0", first.Base)
	}

	lr.publish(t, w, fakeSnapshot(t, "prod/t/a", "other"), 2)
	lr.propagate()
	second := lr.untilAnalysis(t)
	saved := lr.awaitSave(t)
	if second.Before == nil || second.Before.ID == 0 || second.Before.ID != first.ID {
		t.Fatalf("second Bundle's Before = %+v, want the saved baseline %d", second.Before, first.ID)
	}
	if saved.analysis.Base != first.ID {
		t.Errorf("second baseline's Base = %d, want %d", saved.analysis.Base, first.ID)
	}
}

func TestServiceBundleHeldReadMissingFromTheStore(t *testing.T) {
	lr, w, rs := testLoopStartReads(t, testLoopTwoSources())
	a, b := fakeSnapshot(t, "prod/t/a", "x"), fakeSnapshot(t, "prod/t/b", "x")
	lr.publish(t, w, a, 1)
	lr.propagate()
	lr.publish(t, w, b, 1)
	lr.propagate()
	rs.setMissing(a.Digest)

	got := lr.untilAnalysis(t)
	if len(got.Snapshots) != 1 || got.Snapshots[0].Key.Source != "prod/t/b" {
		t.Errorf("Snapshots = %v, want only prod/t/b's", got.Snapshots)
	}
	if reasons := testLoopReasons(got, "prod/t/a"); !slices.Contains(reasons, model.ReasonSourceUnread) {
		t.Errorf("problems of prod/t/a = %v, want source-unread", reasons)
	}
	logged := fakeAwaitLog(t, lr.logs, "held read missing from the store", 1)[0]
	if logged.level != slog.LevelWarn || logged.attrs["environment"] != "prod" ||
		logged.attrs["source"] != "prod/t/a" || logged.attrs["digest"] != string(a.Digest) {
		t.Errorf("record = %v, want a Warn naming prod, prod/t/a and its digest", logged)
	}
}

func TestServiceBundleStoreErrorsPostponeTheRun(t *testing.T) {
	boom := errors.New("disk on fire")
	tests := []struct {
		name string
		fail func(*fakeLoopRetry, error)
		heal func(*fakeLoopRetry)
	}{
		{"Snapshot error",
			func(r *fakeLoopRetry, err error) { r.reads.setErr(err) },
			func(r *fakeLoopRetry) { r.reads.setErr(nil) }},
		{"LatestBaseline error",
			func(r *fakeLoopRetry, err error) { r.lr.st.setLatestErr(err) },
			func(r *fakeLoopRetry) { r.lr.st.setLatestErr(nil) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lr, w, rs := testLoopStartReads(t, testLoopTwoSources())
			r := &fakeLoopRetry{lr: lr, reads: rs}
			lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")
			lr.propagate()
			tt.fail(r, boom)

			tm := testLoopRetryWait(t, lr, testLoopFireUntilLog(t, lr, "baseline postponed", 1))
			if n := lr.an.callCount(); n != 0 {
				t.Fatalf("Analyze called %d times while the store fails", n)
			}
			logged := lr.logs.named("baseline postponed")[0]
			if logged.level != slog.LevelWarn || logged.attrs["environment"] != "prod" ||
				!strings.Contains(logged.attrs["err"], "disk on fire") {
				t.Errorf("record = %v, want a Warn naming prod and the error", logged)
			}

			tt.heal(r)
			testLoopFireUntilCall(t, lr, tm)
			lr.awaitSave(t)
		})
	}
}

// fakeLoopRetry bundles what a store-failure case changes.
type fakeLoopRetry struct {
	lr    *testLoopRun
	reads *fakeLoopReads
}

func TestServiceSkipWhenOnlyAProblemMessageChanges(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	a, b := fakeSnapshot(t, "prod/t/a", "x"), fakeSnapshot(t, "prod/t/b", "x")
	lr.publish(t, w, a, 1)
	lr.propagate()
	lr.publish(t, w, b, 1)
	lr.propagate()
	lr.firstBaseline(t)
	lr.quiesce(t)

	// A failed attempt over the held read adds a source-stale problem.
	w.emit(t, fakeError("prod/t/a", model.SourceReadError, "throttled-x", "slow down", fakeTarget(a.Digest, 1)))
	lr.propagate()
	lr.untilAnalysis(t)
	lr.awaitSave(t)
	lr.quiesce(t)

	w.emit(t, fakeError("prod/t/a", model.SourceReadError, "throttled-x", "slow down much more", fakeTarget(a.Digest, 1)))
	lr.propagate()
	testLoopFireUntilLog(t, lr, "baseline unchanged", 1)
	got := lr.logs.named("baseline unchanged")[0]
	if got.level != slog.LevelDebug || got.attrs["environment"] != "prod" || got.attrs["analysis"] == "" {
		t.Errorf("record = %v, want a Debug naming prod and the analysis", got)
	}
	if n := lr.an.callCount(); n != 2 {
		t.Errorf("Analyze called %d times, want 2 (none for the message change)", n)
	}
	if n := len(lr.st.saves()); n != 2 {
		t.Errorf("%d saves, want 2", n)
	}
}

func TestServiceSkipNotWhenADigestChanges(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")
	lr.propagate()
	lr.firstBaseline(t)
	lr.quiesce(t)

	lr.publish(t, w, fakeSnapshot(t, "prod/t/b", "z"), 2)
	lr.propagate()
	lr.untilAnalysis(t)
	lr.awaitSave(t)
	lr.quiesce(t)
	if n := lr.an.callCount(); n != 2 {
		t.Errorf("Analyze called %d times, want 2", n)
	}
	if got := lr.logs.named("baseline unchanged"); len(got) != 0 {
		t.Errorf("logged %v for a new digest", got)
	}
}

// testLoopFailedFixture is overlapping registrations, so the Bundle's
// problems are not empty.
func testLoopFailedFixture() string {
	return testRegistrations([]string{"prod"}, testLoopSameApp("a"), testLoopSameApp("b"))
}

func TestServiceFailedRecordOnAnalyzerError(t *testing.T) {
	boom := errors.New("analyzer exploded")
	profile := testLoopUnsorted()
	lr, w := testLoopStart(t, testLoopFailedFixture(), func(c *inputs.Config) {
		c.Profiles = map[string]model.ClusterProfile{"prod": profile}
		c.RuleStore = &fakeRuleStore{get: func(int64) (model.RuleSet, error) { return model.RuleSet{Version: 5}, nil }}
	})
	lr.an.failWith(boom)
	lr.publishAll(t, w, 1, "shared", "prod/t/a", "prod/t/b")
	lr.propagate()
	bundle := lr.untilAnalysis(t)
	rec := lr.awaitSave(t)
	if rec.err != nil {
		t.Fatalf("SaveAnalysis: %v", rec.err)
	}
	a := testutil.List(t, rec.analysis)

	if a.Status != model.AnalysisFailed {
		t.Errorf("Status = %q, want failed", a.Status)
	}
	if a.Kind != model.AnalysisBaseline || a.Environment != "prod" || a.PullRequest != nil {
		t.Errorf("Kind, Environment, PullRequest = %q, %q, %v", a.Kind, a.Environment, a.PullRequest)
	}
	if a.Fingerprint != bundle.Fingerprint || a.Fingerprint == "" {
		t.Errorf("Fingerprint = %q, want the Bundle's %q", a.Fingerprint, bundle.Fingerprint)
	}
	if a.ToolVersion != bundle.ToolVersion || a.SchemaVersion != bundle.SchemaVersion || a.AlgorithmVersion != bundle.AlgorithmVersion {
		t.Errorf("versions = %q %d %d, want the Bundle's %q %d %d", a.ToolVersion, a.SchemaVersion, a.AlgorithmVersion,
			bundle.ToolVersion, bundle.SchemaVersion, bundle.AlgorithmVersion)
	}
	if a.RuleSetVersion != 5 {
		t.Errorf("RuleSetVersion = %d, want 5", a.RuleSetVersion)
	}
	wantInputs := []model.SnapshotRef{}
	for _, s := range bundle.Snapshots {
		wantInputs = append(wantInputs, model.SnapshotRef{Key: s.Key, Revision: s.Revision, Digest: s.Digest})
	}
	if len(wantInputs) != 2 || !reflect.DeepEqual(a.Inputs, wantInputs) {
		t.Errorf("Inputs = %+v, want %+v", a.Inputs, wantInputs)
	}
	if !reflect.DeepEqual(a.Profile, bundle.Profile) || !reflect.DeepEqual(a.Profile, testLoopSorted()) {
		t.Errorf("Profile = %#v, want the Bundle's %#v", a.Profile, bundle.Profile)
	}
	if a.Endpoints == nil || len(a.Endpoints) != 0 || a.Paths == nil || len(a.Paths) != 0 ||
		a.Unexamined == nil || len(a.Unexamined) != 0 {
		t.Errorf("Endpoints, Paths, Unexamined = %#v, %#v, %#v, want empty and not nil", a.Endpoints, a.Paths, a.Unexamined)
	}
	if a.Limits != testServiceLimits {
		t.Errorf("Limits = %+v, want Config.Limits", a.Limits)
	}
	if len(bundle.Problems) == 0 || !reflect.DeepEqual(a.Problems, bundle.Problems) {
		t.Errorf("Problems = %+v, want the Bundle's %+v", a.Problems, bundle.Problems)
	}
	if slices.ContainsFunc(a.Problems, func(p model.Problem) bool { return p.Reason == model.ReasonAnalysisTimeout }) {
		t.Errorf("Problems hold analysis-timeout for an error that is no timeout")
	}
	if err := a.Validate(); err != nil {
		t.Errorf("failed record does not validate: %v", err)
	}

	logged := fakeAwaitLog(t, lr.logs, "baseline failed", 1)[0]
	if logged.level != slog.LevelError || logged.attrs["environment"] != "prod" ||
		!strings.Contains(logged.attrs["err"], "analyzer exploded") {
		t.Errorf("record = %v, want an Error naming prod and the error text", logged)
	}
	if got := lr.logs.named("baseline timed out"); len(got) != 0 {
		t.Errorf("logged a timeout for an ordinary error: %v", got)
	}

	// The failure leaves LatestBaseline alone and nothing retries it.
	if _, err := lr.h.analyses.LatestBaseline(context.Background(), "prod"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("LatestBaseline = %v, want ErrNotFound after a failed record", err)
	}
	lr.quiesce(t)
	if n := lr.an.callCount(); n != 1 {
		t.Errorf("Analyze called %d times without a change, want 1", n)
	}
}

func TestServiceFailedRecordWithoutProblemsHasNilProblems(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	lr.an.failWith(errors.New("analyzer exploded"))
	lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")
	lr.propagate()
	bundle := lr.untilAnalysis(t)
	a := testutil.List(t, lr.awaitSave(t).analysis)
	if len(bundle.Problems) != 0 {
		t.Fatalf("Bundle problems = %+v, want none", bundle.Problems)
	}
	if a.Problems != nil {
		t.Errorf("Problems = %#v, want nil", a.Problems)
	}
}

func TestServiceFailedRecordOnTimeout(t *testing.T) {
	const timeout = 20 * time.Millisecond
	lr, w := testLoopStart(t, testLoopFailedFixture(), func(c *inputs.Config) { c.AnalysisTimeout = timeout })
	lr.an.blockUntilCtxDone()
	lr.publishAll(t, w, 1, "shared", "prod/t/a", "prod/t/b")
	lr.propagate()
	bundle := lr.untilAnalysis(t)
	a := testutil.List(t, lr.awaitSave(t).analysis)

	if a.Status != model.AnalysisFailed || a.Fingerprint != bundle.Fingerprint {
		t.Errorf("Status, Fingerprint = %q, %q, want failed and the Bundle's", a.Status, a.Fingerprint)
	}
	want := slices.Clone(bundle.Problems)
	want = append(want, model.Problem{
		Reason: model.ReasonAnalysisTimeout, Subject: "prod",
		Message: "the analysis did not finish within " + timeout.String(),
	})
	slices.SortStableFunc(want, func(x, y model.Problem) int {
		if c := strings.Compare(string(x.Reason), string(y.Reason)); c != 0 {
			return c
		}
		return strings.Compare(x.Subject, y.Subject)
	})
	if !reflect.DeepEqual(a.Problems, want) {
		t.Errorf("Problems = %+v, want %+v", a.Problems, want)
	}
	if err := a.Validate(); err != nil {
		t.Errorf("failed record does not validate: %v", err)
	}
	logged := fakeAwaitLog(t, lr.logs, "baseline timed out", 1)[0]
	if logged.level != slog.LevelWarn || logged.attrs["environment"] != "prod" || logged.attrs["timeout"] != timeout.String() {
		t.Errorf("record = %v, want a Warn naming prod and the timeout", logged)
	}
	if got := lr.logs.named("baseline failed"); len(got) != 0 {
		t.Errorf("logged %v for a timeout", got)
	}
}

func TestServiceFailedRecordNeverCausesASkip(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	a, b := fakeSnapshot(t, "prod/t/a", "x"), fakeSnapshot(t, "prod/t/b", "x")
	lr.publish(t, w, a, 1)
	lr.propagate()
	lr.publish(t, w, b, 1)
	lr.propagate()
	lr.firstBaseline(t)
	lr.quiesce(t)

	// A stale read makes a new Bundle, and its analysis fails.
	lr.an.failWith(errors.New("analyzer exploded"))
	w.emit(t, fakeError("prod/t/a", model.SourceReadError, "throttled-x", "slow down", fakeTarget(a.Digest, 1)))
	lr.propagate()
	lr.untilAnalysis(t)
	failed := lr.awaitSave(t).analysis
	if failed.Status != model.AnalysisFailed {
		t.Fatalf("Status = %q, want failed", failed.Status)
	}
	lr.quiesce(t)

	// Another message, the same fingerprint as the failed record: analyzed
	// again, since only the baseline in force counts.
	lr.an.failWith(nil)
	w.emit(t, fakeError("prod/t/a", model.SourceReadError, "throttled-x", "slow down again", fakeTarget(a.Digest, 1)))
	lr.propagate()
	lr.untilAnalysis(t)
	again := lr.awaitSave(t).analysis
	if again.Status == model.AnalysisFailed || again.Fingerprint != failed.Fingerprint {
		t.Errorf("Status, Fingerprint = %q, %q, want a finished analysis of the failed record's fingerprint %q",
			again.Status, again.Fingerprint, failed.Fingerprint)
	}
	if n := lr.an.callCount(); n != 3 {
		t.Errorf("Analyze called %d times, want 3", n)
	}
}

func TestServiceSkipWhenInputsRevertAfterAFailure(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	a, b := fakeSnapshot(t, "prod/t/a", "x"), fakeSnapshot(t, "prod/t/b", "x")
	lr.publish(t, w, a, 1)
	lr.propagate()
	lr.publish(t, w, b, 1)
	lr.propagate()
	lr.firstBaseline(t)
	lr.quiesce(t)

	lr.an.failWith(errors.New("analyzer exploded"))
	w.emit(t, fakeError("prod/t/a", model.SourceReadError, "throttled-x", "slow down", fakeTarget(a.Digest, 1)))
	lr.propagate()
	lr.untilAnalysis(t)
	lr.awaitSave(t)
	lr.quiesce(t)

	// The status clears: the inputs are the baseline in force again.
	lr.an.failWith(nil)
	w.emit(t, fakeStatus("prod/t/a", model.SourceConnected, fakeTarget(a.Digest, 1)))
	lr.propagate()
	testLoopFireUntilLog(t, lr, "baseline unchanged", 1)
	if n := lr.an.callCount(); n != 2 {
		t.Errorf("Analyze called %d times, want 2", n)
	}
	if n := len(lr.st.saves()); n != 2 {
		t.Errorf("%d saves, want the baseline and the failed record", n)
	}
}

func TestServiceFailedLimitsDifferSavesNothing(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	other := testServiceLimits
	other.Evaluations++
	lr.an.returnLimits(other)
	lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")
	lr.propagate()
	lr.untilAnalysis(t)
	logged := fakeAwaitLog(t, lr.logs, "analyzer limits differ from Config.Limits", 1)[0]
	if logged.level != slog.LevelError || logged.attrs["environment"] != "prod" {
		t.Errorf("record = %v, want an Error naming prod", logged)
	}
	lr.quiesce(t)
	lr.stop(t)
	if got := lr.st.saves(); len(got) != 0 {
		t.Errorf("saved %+v, want nothing (no failed record either)", got)
	}
}

func TestServiceSaveErrorIsLoggedAndNotRetried(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	lr.st.setSaveErr(errors.New("database is gone"))
	lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")
	lr.propagate()
	lr.untilAnalysis(t)
	rec := lr.awaitSave(t)
	if rec.err == nil {
		t.Fatal("the fake did not fail the save")
	}
	logged := fakeAwaitLog(t, lr.logs, "saving the baseline failed", 1)[0]
	if logged.level != slog.LevelError || logged.attrs["environment"] != "prod" ||
		!strings.Contains(logged.attrs["err"], "database is gone") {
		t.Errorf("record = %v, want an Error naming prod and the error", logged)
	}
	lr.quiesce(t)
	lr.stop(t)
	if n := lr.an.callCount(); n != 1 {
		t.Errorf("Analyze called %d times, want 1", n)
	}
	if n := len(lr.st.saves()); n != 1 {
		t.Errorf("%d save attempts, want 1", n)
	}
}

func TestServiceSkipAgainstAPartialBaseline(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	lr.publish(t, w, fakeSnapshot(t, "prod/t/a", "x"), 1)
	w.emit(t, fakeError("prod/t/b", model.SourceReadError, "throttled-x", "slow down"))
	lr.propagate()
	first := lr.firstBaseline(t)
	if first.Status != model.AnalysisPartial {
		t.Fatalf("first baseline's Status = %q, want partial (prod/t/b is unread)", first.Status)
	}
	lr.quiesce(t)

	w.emit(t, fakeError("prod/t/b", model.SourceReadError, "throttled-x", "slow down much more"))
	lr.propagate()
	testLoopFireUntilLog(t, lr, "baseline unchanged", 1)
	if n := lr.an.callCount(); n != 1 {
		t.Errorf("Analyze called %d times, want 1 (a partial baseline is skipped too)", n)
	}
	if n := len(lr.st.saves()); n != 1 {
		t.Errorf("%d saves, want 1", n)
	}
}

// fakeLoopCorrupt serves a held read whose first object body is not JSON, so
// Assemble refuses it, while on is set.
type fakeLoopCorrupt struct {
	store.ReadStore

	mu sync.Mutex
	on bool
}

func (s *fakeLoopCorrupt) set(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.on = on
}

func (s *fakeLoopCorrupt) Snapshot(ctx context.Context, key model.ReadKey, d model.Digest) (model.Snapshot, error) {
	snap, err := s.ReadStore.Snapshot(ctx, key, d)
	s.mu.Lock()
	on := s.on
	s.mu.Unlock()
	if err != nil || !on || len(snap.Objects) == 0 {
		return snap, err
	}
	snap.Objects = slices.Clone(snap.Objects)
	snap.Objects[0].Body = json.RawMessage("{nope")
	return snap, nil
}

func TestServiceAssembleErrorIsLoggedAndNotRetried(t *testing.T) {
	h := testServiceSetup(t, testLoopTwoSources())
	rs := &fakeLoopCorrupt{ReadStore: h.reads}
	lr := h.startLoop(t, func(c *inputs.Config) { c.ReadStore = rs })
	w := h.git.nextWatch(t)
	lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")
	lr.propagate()
	rs.set(true)

	if tm := testLoopFireUntilLog(t, lr, "assembling the baseline failed", 1); tm != nil {
		t.Error("a QuietPeriod wait was requested after an Assemble error, want no retry")
	}
	logged := lr.logs.named("assembling the baseline failed")[0]
	if logged.level != slog.LevelError || logged.attrs["environment"] != "prod" || logged.attrs["err"] == "" {
		t.Errorf("record = %v, want an Error naming prod and the error", logged)
	}
	lr.propagate()
	select {
	case <-lr.h.clock.pending(inputs.QuietPeriod):
		t.Error("a QuietPeriod wait was requested after an Assemble error, want no retry")
	default:
	}
	if n := lr.an.callCount(); n != 0 {
		t.Errorf("Analyze called %d times after an Assemble error", n)
	}
	if got := lr.logs.named("baseline postponed"); len(got) != 0 {
		t.Errorf("logged %v, want no postponement", got)
	}

	// The next change retries.
	rs.set(false)
	lr.publish(t, w, fakeSnapshot(t, "prod/t/b", "other"), 2)
	lr.propagate()
	lr.untilAnalysis(t)
	lr.awaitSave(t)
}

func TestServiceFailedRecordWithoutSnapshotsHasEmptyInputs(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	lr.an.failWith(errors.New("analyzer exploded"))
	fbw := lr.h.clock.next(t, inputs.FirstBaselineWait)
	quiet := lr.nudge(t, w, "prod/t/a", 0)
	fbw.fire()
	quiet.fire()

	bundle := lr.an.awaitCall(t)
	if len(bundle.Snapshots) != 0 {
		t.Fatalf("Bundle snapshots = %+v, want none", bundle.Snapshots)
	}
	a := testutil.List(t, lr.awaitSave(t).analysis)
	if a.Status != model.AnalysisFailed {
		t.Fatalf("Status = %q, want failed", a.Status)
	}
	if a.Inputs == nil || len(a.Inputs) != 0 {
		t.Errorf("Inputs = %#v, want empty and not nil", a.Inputs)
	}
	if err := a.Validate(); err != nil {
		t.Errorf("failed record does not validate: %v", err)
	}
}

func TestServiceFailedRecordSaveErrorIsLogged(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	lr.an.failWith(errors.New("analyzer exploded"))
	lr.st.setSaveErr(errors.New("database is gone"))
	lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")
	lr.propagate()
	lr.untilAnalysis(t)
	rec := lr.awaitSave(t)
	if rec.err == nil || rec.analysis.Status != model.AnalysisFailed {
		t.Fatalf("save = %+v, want a failing save of a failed record", rec)
	}
	logged := fakeAwaitLog(t, lr.logs, "saving the failed baseline failed", 1)[0]
	if logged.level != slog.LevelError || logged.attrs["environment"] != "prod" ||
		!strings.Contains(logged.attrs["err"], "database is gone") {
		t.Errorf("record = %v, want an Error naming prod and the error", logged)
	}
	lr.quiesce(t)
	lr.stop(t)
	if n := len(lr.st.saves()); n != 1 {
		t.Errorf("%d save attempts, want 1 (no retry)", n)
	}
}
