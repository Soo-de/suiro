package inputs_test

import (
	"encoding/json"
	"maps"
	"net/netip"
	"reflect"
	"slices"
	"testing"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
	"github.com/Soo-de/suiro/internal/version"
)

var testLimits = model.Limits{
	Endpoints: 100, Rules: 1000, PrefixesPerEndpoint: 10,
	PortRangesPerPair: 10, Evaluations: 10000,
}

const testNamespacedDocs = `apiVersion: v1
kind: Service
metadata: {name: one, namespace: zulu}
---
apiVersion: v1
kind: Service
metadata: {name: two, namespace: alpha}
---
apiVersion: v1
kind: Service
metadata: {name: three, namespace: zulu}
---
apiVersion: v1
kind: Namespace
metadata: {name: declared-only}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: reader}
`

func testGitSource(id model.SourceID) model.Source {
	return model.Source{
		ID: id, Kind: model.SourceGit, Environment: "prod",
		Git: &model.GitSource{
			RepoURL: "https://github.com/acme/payments", Path: ".", TargetRevision: "main",
			Render: model.RenderPlain, Namespace: "payments",
		},
	}
}

func testAWSSource() model.Source {
	return model.Source{ID: "aws/prod", Kind: model.SourceAWS, Environment: "prod", AWS: &model.AWSSource{Region: "r", VPCID: "v"}}
}

func testClusterSource() model.Source {
	return model.Source{ID: "cluster/prod", Kind: model.SourceCluster, Environment: "prod", Cluster: &model.ClusterSource{}}
}

// testSnapshot is a complete read of id holding one Service in namespace.
func testSnapshot(t *testing.T, id model.SourceID, namespace string) model.Snapshot {
	t.Helper()
	return testutil.Snapshot(t, model.ReadKey{Source: id}, "app.yaml",
		"apiVersion: v1\nkind: Service\nmetadata: {name: svc, namespace: "+namespace+"}\n")
}

func testBaseline(sources []model.Source, snapshots ...model.Snapshot) inputs.BundleInput {
	return inputs.BundleInput{
		Kind: model.AnalysisBaseline, Environment: "prod",
		Sources: sources, Snapshots: snapshots,
	}
}

func testPR() *model.PullRequest {
	return &model.PullRequest{
		RepoURL: "https://github.com/acme/payments", Number: 7,
		HeadSHA: "head", MergeSHA: "merge", TargetBranch: "main",
	}
}

func testAssemble(t *testing.T, in inputs.BundleInput) model.Bundle {
	t.Helper()
	b, err := inputs.Assemble(in, testLimits)
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	return b
}

type testProblemID struct {
	reason  model.ReasonCode
	subject string
}

func testProblemIDs(problems []model.Problem) []testProblemID {
	var out []testProblemID
	for _, p := range problems {
		out = append(out, testProblemID{p.Reason, p.Subject})
	}
	return out
}

func TestAssembleSorts(t *testing.T) {
	sources := []model.Source{testGitSource("prod/t/b"), testAWSSource(), testGitSource("prod/t/a"), testClusterSource()}
	snapshots := []model.Snapshot{testSnapshot(t, "prod/t/b", "b"), testSnapshot(t, "prod/t/a", "a")}
	problems := []model.Problem{
		{Reason: model.ReasonSourceStale, Subject: "prod/t/b", Message: "second"},
		{Reason: model.ReasonRegistrationOverlap, Subject: "prod/t/b", Message: "m"},
		{Reason: model.ReasonSourceStale, Subject: "prod/t/a", Message: "m"},
		{Reason: model.ReasonRegistrationOverlap, Subject: "prod/t/a", Message: "m"},
		{Reason: model.ReasonSourceStale, Subject: "prod/t/b", Message: "first"},
		{Reason: model.ReasonAccessDenied, Subject: "cluster/prod", Message: "m"},
		{Reason: model.ReasonAccessDenied, Subject: "aws/prod", Message: "m"},
	}
	used := map[model.SourceID][]string{"prod/t/a": {"z", "m"}, "prod/t/b": {"y", "c"}}

	in := testBaseline(sources, snapshots...)
	in.Problems = problems
	in.UsedNamespaces = used
	first := testAssemble(t, in)

	wantIDs := []model.SourceID{"aws/prod", "cluster/prod", "prod/t/a", "prod/t/b"}
	if got := testSourceIDs(first.Sources); !slices.Equal(got, wantIDs) {
		t.Errorf("Sources = %q, want %q", got, wantIDs)
	}
	if len(first.Snapshots) != 2 || first.Snapshots[0].Key.Source != "prod/t/a" || first.Snapshots[1].Key.Source != "prod/t/b" {
		t.Errorf("Snapshots are not prod/t/a, prod/t/b: %+v", first.Snapshots)
	}
	wantProblems := []testProblemID{
		{model.ReasonAccessDenied, "aws/prod"},
		{model.ReasonAccessDenied, "cluster/prod"},
		{model.ReasonRegistrationOverlap, "prod/t/a"},
		{model.ReasonRegistrationOverlap, "prod/t/b"},
		{model.ReasonSourceStale, "prod/t/a"},
		{model.ReasonSourceStale, "prod/t/b"},
		{model.ReasonSourceStale, "prod/t/b"},
	}
	if got := testProblemIDs(first.Problems); !slices.Equal(got, wantProblems) {
		t.Errorf("Problems = %v, want %v", got, wantProblems)
	}
	wantUsed := map[model.SourceID][]string{"prod/t/a": {"a", "m", "z"}, "prod/t/b": {"b", "c", "y"}}
	if !maps.EqualFunc(first.UsedNamespaces, wantUsed, slices.Equal[[]string]) {
		t.Errorf("UsedNamespaces = %v, want %v", first.UsedNamespaces, wantUsed)
	}

	// Rotations and the reversal of every list give the identical Bundle.
	for shift := range len(problems) {
		for _, reverse := range []bool{false, true} {
			again := testBaseline(testShuffle(sources, shift, reverse), testShuffle(snapshots, shift, reverse)...)
			again.Problems = testShuffle(problems, shift, reverse)
			again.UsedNamespaces = map[model.SourceID][]string{
				"prod/t/a": testShuffle(used["prod/t/a"], shift, reverse),
				"prod/t/b": testShuffle(used["prod/t/b"], shift, reverse),
			}
			if got := testAssemble(t, again); !reflect.DeepEqual(got, first) {
				t.Fatalf("shift %d reverse %v gives another Bundle:\n got %+v\nwant %+v", shift, reverse, got, first)
			}
		}
	}
}

func TestAssembleProblemSortOrigin(t *testing.T) {
	base := model.Origin{Source: "prod/t/a", File: "f.yaml", Line: 5, Resource: "r-2", Locator: "l-2"}
	vary := map[string]func(o model.Origin) model.Origin{
		"line":     func(o model.Origin) model.Origin { o.Line = 9; return o },
		"resource": func(o model.Origin) model.Origin { o.Resource = "r-3"; return o },
		"locator":  func(o model.Origin) model.Origin { o.Locator = "l-3"; return o },
	}
	for name, f := range vary {
		t.Run(name, func(t *testing.T) {
			o1, o2 := base, f(base)
			p1 := model.Problem{Reason: model.ReasonSourceStale, Subject: "prod/t/a", Origin: &o1}
			p2 := model.Problem{Reason: model.ReasonSourceStale, Subject: "prod/t/a", Origin: &o2}
			var results [2]model.Bundle
			for i, ps := range [][]model.Problem{{p1, p2}, {p2, p1}} {
				in := testBaseline([]model.Source{testGitSource("prod/t/a")}, testSnapshot(t, "prod/t/a", "a"))
				in.Problems = ps
				results[i] = testAssemble(t, in)
			}
			if !reflect.DeepEqual(results[0].Problems, results[1].Problems) {
				t.Errorf("order depends on input:\n %+v\n %+v", results[0].Problems, results[1].Problems)
			}
		})
	}
}

// testShuffle returns a rotated, optionally reversed copy of s.
func testShuffle[T any](s []T, shift int, reverse bool) []T {
	n := shift % len(s)
	out := append(slices.Clone(s[n:]), s[:n]...)
	if reverse {
		slices.Reverse(out)
	}
	return out
}

func TestAssembleUnreadSources(t *testing.T) {
	tests := []struct {
		name     string
		problems []model.Problem
		unread   bool
	}{
		{"no problem", nil, true},
		{"access-denied names it", []model.Problem{{Reason: model.ReasonAccessDenied, Subject: "prod/t/b"}}, false},
		{"another input-level problem names it", []model.Problem{{Reason: model.ReasonRenderFailed, Subject: "prod/t/b"}}, false},
		{"a warning names it", []model.Problem{{Reason: model.ReasonSourceStale, Subject: "prod/t/b"}}, true},
		{"an input-level problem names another source", []model.Problem{{Reason: model.ReasonAccessDenied, Subject: "prod/t/a"}}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := testBaseline([]model.Source{testGitSource("prod/t/a"), testGitSource("prod/t/b")}, testSnapshot(t, "prod/t/a", "a"))
			in.Problems = tt.problems
			b := testAssemble(t, in)

			want := testProblemIDs(tt.problems)
			if tt.unread {
				want = append(want, testProblemID{model.ReasonSourceUnread, "prod/t/b"})
			}
			got := testProblemIDs(b.Problems)
			for _, w := range want {
				if !slices.Contains(got, w) {
					t.Errorf("Problems = %v, missing %v", got, w)
				}
			}
			if len(got) != len(want) {
				t.Errorf("Problems = %v, want exactly %v", got, want)
			}
		})
	}
}

func TestAssembleUnreadEveryKind(t *testing.T) {
	b := testAssemble(t, testBaseline([]model.Source{testGitSource("prod/t/a"), testClusterSource(), testAWSSource()}))
	want := []testProblemID{
		{model.ReasonSourceUnread, "aws/prod"},
		{model.ReasonSourceUnread, "cluster/prod"},
		{model.ReasonSourceUnread, "prod/t/a"},
	}
	if got := testProblemIDs(b.Problems); !slices.Equal(got, want) {
		t.Errorf("Problems = %v, want %v", got, want)
	}
	if b.UsedNamespaces != nil {
		t.Errorf("UsedNamespaces = %v, want nil", b.UsedNamespaces)
	}
}

func TestAssembleUsedNamespaces(t *testing.T) {
	full := testutil.Snapshot(t, model.ReadKey{Source: "prod/t/a"}, "a.yaml", testNamespacedDocs)
	full.Objects = append(full.Objects, model.Object{
		Kind:   model.KindExpectation,
		Key:    model.NewObjectKey(model.KindExpectation, "", "prod/t/a#e"),
		Origin: model.Origin{Source: "prod/t/a"},
		Body:   json.RawMessage(`{"name":"e","sources":{"self":true},"destinations":{"namespaces":{"matchLabels":{"a":"b"}}}}`),
	})

	failed := testSnapshot(t, "prod/t/a", "failed-ns")
	failed.Problems = []model.Problem{{Reason: model.ReasonRenderFailed, Subject: "prod/t/a"}}
	warned := testSnapshot(t, "prod/t/a", "warned-ns")
	warned.Problems = []model.Problem{{Reason: model.ReasonRegistrationOverlap, Subject: "prod/t/a"}}
	clusterScoped := testutil.Snapshot(t, model.ReadKey{Source: "prod/t/a"}, "a.yaml",
		"apiVersion: v1\nkind: Namespace\nmetadata: {name: declared}\n")

	one := func(ns ...string) map[model.SourceID][]string {
		return map[model.SourceID][]string{"prod/t/a": ns}
	}
	tests := []struct {
		name      string
		snapshots []model.Snapshot
		extra     map[model.SourceID][]string
		want      map[model.SourceID][]string
	}{
		{"sorted and unique; cluster-scoped and expectation objects add none", []model.Snapshot{full}, nil, one("alpha", "zulu")},
		{"caller entries merged", []model.Snapshot{full}, one("mike", "zulu", "mike"), one("alpha", "mike", "zulu")},
		{"render-failed adds none", []model.Snapshot{failed}, nil, nil},
		{"the caller's entries stay for an unusable read", []model.Snapshot{failed}, one("old"), one("old")},
		{"the caller's entries stay for an unread source", nil, one("b", "a", "b"), one("a", "b")},
		{"a warning leaves the read usable", []model.Snapshot{warned}, nil, one("warned-ns")},
		{"only cluster-scoped objects", []model.Snapshot{clusterScoped}, nil, nil},
		{"empty caller list", []model.Snapshot{clusterScoped}, map[model.SourceID][]string{"prod/t/a": {}}, nil},
		{"empty caller map", nil, map[model.SourceID][]string{}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := testBaseline([]model.Source{testGitSource("prod/t/a")}, tt.snapshots...)
			in.UsedNamespaces = tt.extra
			got := testAssemble(t, in).UsedNamespaces
			if tt.want == nil {
				if got != nil {
					t.Errorf("UsedNamespaces = %#v, want nil", got)
				}
				return
			}
			if !maps.EqualFunc(got, tt.want, slices.Equal[[]string]) {
				t.Errorf("UsedNamespaces = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestAssembleUsedNamespacesOnlyForGit(t *testing.T) {
	// An aws or cluster read never contributes, whatever its bodies say.
	aws := testSnapshot(t, "aws/prod", "from-aws")
	cluster := testSnapshot(t, "cluster/prod", "from-cluster")
	in := testBaseline([]model.Source{testAWSSource(), testClusterSource(), testGitSource("prod/t/a")},
		aws, cluster, testSnapshot(t, "prod/t/a", "a"))
	got := testAssemble(t, in).UsedNamespaces
	want := map[model.SourceID][]string{"prod/t/a": {"a"}}
	if !maps.EqualFunc(got, want, slices.Equal[[]string]) {
		t.Errorf("UsedNamespaces = %v, want %v", got, want)
	}
}

func TestAssembleHeader(t *testing.T) {
	old := version.Version
	version.Version = "v9.9.9-test"
	t.Cleanup(func() { version.Version = old })

	profile := testutil.LabProfile()
	profile.NamespaceLabels = map[string]map[string]string{"a": {"k": "v"}}
	profile.NotInternet = []netip.Prefix{netip.MustParsePrefix("203.0.114.0/24")}
	rules := model.RuleSet{Version: 3}
	before := &model.Analysis{ID: 12, Fingerprint: "sha256:before"}

	for _, kind := range []model.AnalysisKind{model.AnalysisBaseline, model.AnalysisPullRequest} {
		t.Run(string(kind), func(t *testing.T) {
			in := testBaseline([]model.Source{testGitSource("prod/t/a")}, testSnapshot(t, "prod/t/a", "a"))
			in.Kind = kind
			if kind == model.AnalysisPullRequest {
				in.PullRequest = testPR()
			}
			in.Profile, in.Rules, in.Before = profile, rules, before
			b := testAssemble(t, in)

			if b.SchemaVersion != model.SchemaVersion || b.AlgorithmVersion != model.AlgorithmVersion {
				t.Errorf("versions = %d, %d, want %d, %d", b.SchemaVersion, b.AlgorithmVersion, model.SchemaVersion, model.AlgorithmVersion)
			}
			if b.ToolVersion != "v9.9.9-test" {
				t.Errorf("ToolVersion = %q, want version.Version", b.ToolVersion)
			}
			if b.Kind != kind || b.Environment != "prod" {
				t.Errorf("Kind, Environment = %q, %q", b.Kind, b.Environment)
			}
			if !reflect.DeepEqual(b.PullRequest, in.PullRequest) {
				t.Errorf("PullRequest = %+v, want %+v", b.PullRequest, in.PullRequest)
			}
			if !reflect.DeepEqual(b.Profile, profile) {
				t.Errorf("Profile = %+v, want %+v", b.Profile, profile)
			}
			if !reflect.DeepEqual(b.Rules, rules) {
				t.Errorf("Rules = %+v, want %+v", b.Rules, rules)
			}
			if !reflect.DeepEqual(b.Before, before) {
				t.Errorf("Before = %+v, want %+v", b.Before, before)
			}
			want, err := model.ComputeFingerprint(b, testLimits)
			if err != nil {
				t.Fatal(err)
			}
			if b.Fingerprint != want {
				t.Errorf("Fingerprint = %q, want %q", b.Fingerprint, want)
			}

			other := testLimits
			other.Evaluations++
			c, err := inputs.Assemble(in, other)
			if err != nil {
				t.Fatal(err)
			}
			wantOther, err := model.ComputeFingerprint(c, other)
			if err != nil {
				t.Fatal(err)
			}
			if c.Fingerprint != wantOther || c.Fingerprint == b.Fingerprint {
				t.Errorf("Fingerprint under other limits = %q, want %q", c.Fingerprint, wantOther)
			}
		})
	}
}

func TestAssembleAcceptsPullRequestKeys(t *testing.T) {
	base := testSnapshot(t, "prod/t/a", "a")
	preview := testSnapshot(t, "prod/t/b", "b")
	preview.Key.PullRequest = 7
	preview.PullRequest = testPR()

	in := testBaseline([]model.Source{testGitSource("prod/t/a"), testGitSource("prod/t/b")}, preview, base)
	in.Kind, in.PullRequest = model.AnalysisPullRequest, testPR()
	b := testAssemble(t, in)
	want := []model.ReadKey{{Source: "prod/t/a"}, {Source: "prod/t/b", PullRequest: 7}}
	var got []model.ReadKey
	for _, s := range b.Snapshots {
		got = append(got, s.Key)
	}
	if !slices.Equal(got, want) {
		t.Errorf("snapshot keys = %v, want %v", got, want)
	}
	if len(b.Problems) != 0 {
		t.Errorf("Problems = %+v, want none", b.Problems)
	}
}

func TestAssembleErrors(t *testing.T) {
	snap := testSnapshot(t, "prod/t/a", "a")
	keyed := func(number int) model.Snapshot {
		s := snap
		s.Key.PullRequest = number
		return s
	}
	withBody := func(body string) model.Snapshot {
		s := snap
		s.Objects = slices.Clone(snap.Objects)
		s.Objects[0].Body = json.RawMessage(body)
		return s
	}
	valid := func() inputs.BundleInput {
		return testBaseline([]model.Source{testGitSource("prod/t/a")}, snap)
	}
	pr := func(in *inputs.BundleInput) {
		in.Kind, in.PullRequest = model.AnalysisPullRequest, testPR()
	}
	tooLarge := testLimits
	tooLarge.Evaluations = 1 << 60
	if _, err := model.ComputeFingerprint(model.Bundle{}, tooLarge); err == nil {
		t.Fatal("the fixture's limits do not make the fingerprint fail")
	}
	testAssemble(t, valid())

	tests := []struct {
		name   string
		change func(*inputs.BundleInput)
		limits model.Limits
	}{
		{"empty kind", func(in *inputs.BundleInput) { in.Kind = "" }, testLimits},
		{"unknown kind", func(in *inputs.BundleInput) { in.Kind = "preview" }, testLimits},
		{"baseline with a pull request", func(in *inputs.BundleInput) { in.PullRequest = testPR() }, testLimits},
		{"pr without a pull request", func(in *inputs.BundleInput) { in.Kind = model.AnalysisPullRequest }, testLimits},
		{"no sources", func(in *inputs.BundleInput) { in.Sources, in.Snapshots = nil, nil }, testLimits},
		{"duplicate source", func(in *inputs.BundleInput) { in.Sources = append(in.Sources, testGitSource("prod/t/a")) }, testLimits},
		{"source of another environment", func(in *inputs.BundleInput) {
			other := testGitSource("prod/t/b")
			other.Environment = "dev"
			in.Sources = append(in.Sources, other)
		}, testLimits},
		{"snapshot of an unlisted source", func(in *inputs.BundleInput) {
			s := snap
			s.Key.Source = "prod/t/unlisted"
			in.Snapshots = append(in.Snapshots, s)
		}, testLimits},
		{"two snapshots of one source", func(in *inputs.BundleInput) { in.Snapshots = append(in.Snapshots, snap) }, testLimits},
		{"target and pull request snapshot of one source", func(in *inputs.BundleInput) {
			pr(in)
			in.Snapshots = append(in.Snapshots, keyed(7))
		}, testLimits},
		{"pull request snapshot in a baseline", func(in *inputs.BundleInput) { in.Snapshots = []model.Snapshot{keyed(7)} }, testLimits},
		{"snapshot of another pull request", func(in *inputs.BundleInput) {
			pr(in)
			in.Snapshots = []model.Snapshot{keyed(8)}
		}, testLimits},
		{"body is not JSON", func(in *inputs.BundleInput) { in.Snapshots = []model.Snapshot{withBody("{nope")} }, testLimits},
		{"body namespace is not a string", func(in *inputs.BundleInput) {
			in.Snapshots = []model.Snapshot{withBody(`{"metadata":{"namespace":5}}`)}
		}, testLimits},
		{"fingerprint error", func(*inputs.BundleInput) {}, tooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := valid()
			tt.change(&in)
			if _, err := inputs.Assemble(in, tt.limits); err == nil {
				t.Error("Assemble succeeded, want an error")
			}
		})
	}
}

func TestAssembleLeavesInputUnchanged(t *testing.T) {
	build := func() inputs.BundleInput {
		in := testBaseline(
			[]model.Source{testGitSource("prod/t/b"), testGitSource("prod/t/c"), testGitSource("prod/t/a")},
			testSnapshot(t, "prod/t/b", "b"), testSnapshot(t, "prod/t/a", "a"))
		// Spare capacity shows an append into the caller's array.
		in.Problems = make([]model.Problem, 2, 8)
		in.Problems[0] = model.Problem{Reason: model.ReasonSourceStale, Subject: "prod/t/b"}
		in.Problems[1] = model.Problem{Reason: model.ReasonRegistrationOverlap, Subject: "prod/t/a"}
		list := make([]string, 2, 8)
		list[0], list[1] = "z", "m"
		in.UsedNamespaces = map[model.SourceID][]string{"prod/t/a": list, "prod/t/c": {"y", "x", "y"}}
		return in
	}
	in, want := build(), build()
	first := testAssemble(t, in)

	if !reflect.DeepEqual(in, want) {
		t.Errorf("the input changed:\n got %+v\nwant %+v", in, want)
	}
	if spare := in.Problems[:cap(in.Problems)][2:]; !reflect.DeepEqual(spare, make([]model.Problem, len(spare))) {
		t.Errorf("Assemble wrote past the caller's Problems: %+v", spare)
	}
	list := in.UsedNamespaces["prod/t/a"]
	if spare := list[:cap(list)][2:]; !slices.Equal(spare, make([]string, len(spare))) {
		t.Errorf("Assemble wrote past the caller's namespace list: %q", spare)
	}
	if second := testAssemble(t, in); !reflect.DeepEqual(first, second) {
		t.Errorf("equal input gave another Bundle:\n got %+v\nwant %+v", second, first)
	}
}

func TestAssembleCopiesPullRequest(t *testing.T) {
	pr := testPR()
	in := testBaseline([]model.Source{testGitSource("prod/t/a")}, testSnapshot(t, "prod/t/a", "a"))
	in.Kind = model.AnalysisPullRequest
	in.PullRequest = pr
	b := testAssemble(t, in)
	want := *testPR()
	pr.Number = 99
	pr.HeadSHA = "changed"
	if b.PullRequest == nil || *b.PullRequest != want {
		t.Errorf("PullRequest = %+v after the caller changed theirs, want %+v", b.PullRequest, want)
	}
}

func TestAssembleProblemTieBreakByOrigin(t *testing.T) {
	a := model.Problem{Reason: model.ReasonSourceStale, Subject: "prod/t/a", Message: "m",
		Origin: &model.Origin{Source: "prod/t/a", File: "a.yaml", Line: 1}}
	b := model.Problem{Reason: model.ReasonSourceStale, Subject: "prod/t/a", Message: "m",
		Origin: &model.Origin{Source: "prod/t/a", File: "b.yaml", Line: 2}}
	none := model.Problem{Reason: model.ReasonSourceStale, Subject: "prod/t/a", Message: "m"}
	all := []model.Problem{a, b, none}
	snap := testSnapshot(t, "prod/t/a", "a")
	var first model.Bundle
	for i, order := range [][]int{{0, 1, 2}, {2, 1, 0}, {1, 2, 0}, {1, 0, 2}, {0, 2, 1}, {2, 0, 1}} {
		in := testBaseline([]model.Source{testGitSource("prod/t/a")}, snap)
		for _, j := range order {
			in.Problems = append(in.Problems, all[j])
		}
		got := testAssemble(t, in)
		if i == 0 {
			first = got
			continue
		}
		if !reflect.DeepEqual(got.Problems, first.Problems) {
			t.Fatalf("order %v gives\n %+v\nwant\n %+v", order, got.Problems, first.Problems)
		}
	}
}
