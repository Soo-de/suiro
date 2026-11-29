package core_test

import (
	"context"
	"errors"
	"maps"
	"net/netip"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/core/adapter/k8s"
	"github.com/Soo-de/suiro/internal/core/sets"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// fakeAdapter stands in for a source format: it fails with err, or returns
// the k8s fragment after change.
type fakeAdapter struct {
	err    error
	change func(*model.Fragment)
}

func (f fakeAdapter) Kind() model.SourceKind { return model.SourceGit }

func (f fakeAdapter) Translate(ctx context.Context, s model.Snapshot) (model.Fragment, error) {
	if f.err != nil {
		return model.Fragment{}, f.err
	}
	out, err := k8s.New().Translate(ctx, s)
	if err == nil && f.change != nil {
		f.change(&out)
	}
	return out, err
}

func TestNewAnalyzerRejects(t *testing.T) {
	space := sets.NewIntervalSpace
	type input struct {
		adapters []core.Adapter
		space    func() sets.Space
		limits   model.Limits
	}
	limit := func(change func(*model.Limits)) input {
		l := roomy()
		change(&l)
		return input{adapters(), space, l}
	}
	tests := map[string]input{
		"nil adapter":              {[]core.Adapter{nil}, space, roomy()},
		"nil adapter among others": {[]core.Adapter{k8s.New(), nil}, space, roomy()},
		"two adapters of one kind": {[]core.Adapter{k8s.New(), k8s.New()}, space, roomy()},
		"duplicate cluster kind":   {[]core.Adapter{k8s.NewCluster(), k8s.New(), k8s.NewCluster()}, space, roomy()},
		"nil newSpace":             {adapters(), nil, roomy()},
		"zero endpoints":           limit(func(l *model.Limits) { l.Endpoints = 0 }),
		"negative endpoints":       limit(func(l *model.Limits) { l.Endpoints = -1 }),
		"zero rules":               limit(func(l *model.Limits) { l.Rules = 0 }),
		"negative rules":           limit(func(l *model.Limits) { l.Rules = -1 }),
		"zero prefixes":            limit(func(l *model.Limits) { l.PrefixesPerEndpoint = 0 }),
		"negative prefixes":        limit(func(l *model.Limits) { l.PrefixesPerEndpoint = -1 }),
		"zero port ranges":         limit(func(l *model.Limits) { l.PortRangesPerPair = 0 }),
		"negative port ranges":     limit(func(l *model.Limits) { l.PortRangesPerPair = -1 }),
		"zero evaluations":         limit(func(l *model.Limits) { l.Evaluations = 0 }),
		"negative evaluations":     limit(func(l *model.Limits) { l.Evaluations = -1 }),
		"zero limits":              {adapters(), space, model.Limits{}},
	}
	for name, in := range tests {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("NewAnalyzer panicked: %v", r)
				}
			}()
			if _, err := core.NewAnalyzer(in.adapters, in.space, core.Options{Limits: in.limits}); err == nil {
				t.Error("no error")
			}
		})
	}
}

func TestNewAnalyzerAccepts(t *testing.T) {
	newAnalyzerWith(t, adapters(), roomy())
	smallest := model.Limits{Endpoints: 1, Rules: 1, PrefixesPerEndpoint: 1, PortRangesPerPair: 1, Evaluations: 1}
	newAnalyzerWith(t, []core.Adapter{k8s.New()}, smallest)
}

func plainBundle(t *testing.T) model.Bundle {
	t.Helper()
	return app(t, testutil.LabProfile(), deploy("default", "web", "", ""))
}

func TestAnalyzeCannotRun(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer stop()
	adapterFailure := errors.New("adapter failure")

	awsBundle := func(t *testing.T) model.Bundle {
		return testutil.NewBundle("lab").
			AWS(model.Snapshot{Key: model.ReadKey{Source: "aws/lab"}, ContractVersion: model.ContractVersion,
				Digest: "sha256:0000", Objects: []model.Object{}}).
			Build(t)
	}

	tests := []struct {
		name     string
		ctx      context.Context
		adapters []core.Adapter
		bundle   func(t *testing.T) model.Bundle
		is       error
	}{
		{name: "newer schema version", is: core.ErrVersion, bundle: func(t *testing.T) model.Bundle {
			b := plainBundle(t)
			b.SchemaVersion++
			return b
		}},
		{name: "no schema version", is: core.ErrVersion, bundle: func(t *testing.T) model.Bundle {
			b := plainBundle(t)
			b.SchemaVersion = 0
			return b
		}},
		{name: "newer algorithm version", is: core.ErrVersion, bundle: func(t *testing.T) model.Bundle {
			b := plainBundle(t)
			b.AlgorithmVersion++
			return b
		}},
		{name: "no algorithm version", is: core.ErrVersion, bundle: func(t *testing.T) model.Bundle {
			b := plainBundle(t)
			b.AlgorithmVersion = 0
			return b
		}},
		{name: "canceled context", ctx: canceled, is: context.Canceled, bundle: plainBundle},
		{name: "expired context", ctx: expired, is: context.DeadlineExceeded, bundle: plainBundle},
		{name: "aws source and snapshot", bundle: awsBundle},
		{name: "aws source without snapshot", bundle: func(t *testing.T) model.Bundle {
			b := awsBundle(t)
			b.Snapshots = []model.Snapshot{}
			return b
		}},
		{name: "source of a kind no adapter reads", adapters: []core.Adapter{k8s.NewCluster()}, bundle: plainBundle},
		{name: "snapshot of a source not in Sources", bundle: func(t *testing.T) model.Bundle {
			b := plainBundle(t)
			b.Sources = []model.Source{}
			return b
		}},
		{name: "adapter error", adapters: []core.Adapter{fakeAdapter{err: adapterFailure}}, bundle: plainBundle},
		{name: "invalid fragment", adapters: []core.Adapter{fakeAdapter{change: func(f *model.Fragment) {
			f.Gates = append(f.Gates, model.Gate{ID: "broken", Layer: model.LayerKubernetes, Type: model.GateTransform})
		}}}, bundle: plainBundle},
		{name: "before side", bundle: func(t *testing.T) model.Bundle {
			b := plainBundle(t)
			b.Before = &model.Analysis{ID: 3, SchemaVersion: model.SchemaVersion, AlgorithmVersion: model.AlgorithmVersion}
			return b
		}},
		{name: "forbidden rules", bundle: func(t *testing.T) model.Bundle {
			b := plainBundle(t)
			b.Rules = model.RuleSet{Version: 1, Forbidden: []model.Expectation{{
				ID: "no-internet", Kind: model.ExpectForbidden, Name: "no internet",
				Sources:      model.EndpointSelector{Internet: true},
				Destinations: model.EndpointSelector{All: true},
				Ports:        []model.PortRange{model.AllPorts()},
			}}}
			return b
		}},
		{name: "hygiene rules", bundle: func(t *testing.T) model.Bundle {
			b := plainBundle(t)
			b.Rules = model.RuleSet{Version: 1, Hygiene: []model.HygieneRule{{
				ID: "host", Name: "host network", Check: model.CheckHostNetworkPod,
			}}}
			return b
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, list := tt.ctx, tt.adapters
			if ctx == nil {
				ctx = context.Background()
			}
			if list == nil {
				list = adapters()
			}
			a, err := try(ctx, t, newAnalyzerWith(t, list, roomy()), tt.bundle(t))
			if err == nil {
				t.Fatal("no error")
			}
			if tt.is != nil && !errors.Is(err, tt.is) {
				t.Errorf("error %v is not %v", err, tt.is)
			}
			if !reflect.DeepEqual(a, model.Analysis{}) {
				t.Errorf("a result came with the error: %+v", a)
			}
		})
	}
}

func TestExplainIsNotBuiltYet(t *testing.T) {
	an := newAnalyzerWith(t, adapters(), roomy())
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("Explain panicked: %v", r)
		}
	}()
	key := model.PathKey{Source: dep("default", "web"), Destination: model.EndpointInternet,
		Ports: model.PortRange{Protocol: model.ProtocolTCP, From: 0, To: 65535}}
	_, err := an.Explain(context.Background(), plainBundle(t), key)
	if err == nil {
		t.Fatal("Explain returned no error")
	}
	if errors.Is(err, core.ErrNoPath) {
		t.Errorf("Explain returned ErrNoPath: %v", err)
	}
}

func TestRulesWithOnlyAVersion(t *testing.T) {
	b := plainBundle(t)
	b.Rules = model.RuleSet{Version: 7}
	if a := analyze(t, b); a.RuleSetVersion != 7 {
		t.Errorf("RuleSetVersion %d, want 7", a.RuleSetVersion)
	}
}

func TestResultEnvelope(t *testing.T) {
	pr := model.PullRequest{RepoURL: "https://github.com/example/app", Number: 12, HeadSHA: "aaa",
		MergeSHA: "bbb", TargetBranch: "main"}
	changed := testutil.Snapshot(t, model.ReadKey{Source: appSource, PullRequest: 12}, "manifests.yaml",
		deploy("default", "web", "", ""))
	changed.PullRequest, changed.Revision = &pr, "bbb"
	other := snap(t, "team/other", deploy("other", "api", "", ""))
	other.Revision = "ccc"

	// Added out of Key order: the builder sorts, and so must Inputs.
	b := testutil.NewBundle("lab").PullRequest(pr).Profile(testutil.LabProfile()).
		Git(other, "other").Git(changed, "default").Rules(model.RuleSet{Version: 4}).Build(t)
	b.Fingerprint, b.ToolVersion = "sha256:feedface", "v0.9.1"

	limits := model.Limits{Endpoints: 100, Rules: 101, PrefixesPerEndpoint: 102, PortRangesPerPair: 103, Evaluations: 104000}
	a := analyzeLimits(t, b, limits)

	check := func(field string, got, expected any) {
		t.Helper()
		if !reflect.DeepEqual(got, expected) {
			t.Errorf("%s = %#v, want %#v", field, got, expected)
		}
	}
	check("ID", a.ID, model.AnalysisID(0))
	check("Base", a.Base, model.AnalysisID(0))
	check("Kind", a.Kind, model.AnalysisPullRequest)
	check("Environment", a.Environment, "lab")
	check("PullRequest", a.PullRequest, &pr)
	check("Status", a.Status, model.AnalysisDone)
	check("Fingerprint", a.Fingerprint, model.Digest("sha256:feedface"))
	check("ToolVersion", a.ToolVersion, "v0.9.1")
	check("SchemaVersion", a.SchemaVersion, model.SchemaVersion)
	check("AlgorithmVersion", a.AlgorithmVersion, model.AlgorithmVersion)
	check("RuleSetVersion", a.RuleSetVersion, int64(4))
	check("CreatedAt zero", a.CreatedAt.IsZero(), true)
	check("Limits", a.Limits, limits)
	check("Inputs", a.Inputs, []model.SnapshotRef{
		{Key: changed.Key, Revision: "bbb", Digest: changed.Digest},
		{Key: other.Key, Revision: "ccc", Digest: other.Digest},
	})
	check("Unexamined", a.Unexamined, []model.Unexamined{
		model.UnexaminedApplication, model.UnexaminedAWSLayer, model.UnexaminedHostFirewall,
		model.UnexaminedIPv6, model.UnexaminedTLS, model.UnexaminedPairs,
	})
	check("Findings", len(a.Findings), 0)
	check("Changes", len(a.Changes), 0)
}

func TestEmptyBundle(t *testing.T) {
	a := analyze(t, testutil.NewBundle("lab").Build(t))
	if a.Status != model.AnalysisDone {
		t.Errorf("status %s", a.Status)
	}
	if a.Inputs == nil || len(a.Inputs) != 0 {
		t.Errorf("inputs %#v, want []", a.Inputs)
	}
	if a.Paths == nil || len(a.Paths) != 0 {
		t.Errorf("paths %#v, want []", a.Paths)
	}
	if len(a.Endpoints) != 3 {
		t.Errorf("%d endpoints, want the three network endpoints", len(a.Endpoints))
	}
}

// withSnapshotProblem adds p to s and recomputes the digest.
func withSnapshotProblem(t *testing.T, s model.Snapshot, p model.Problem) model.Snapshot {
	t.Helper()
	s.Problems = append(slices.Clone(s.Problems), p)
	digest, err := model.ComputeDigest(s)
	if err != nil {
		t.Fatal(err)
	}
	s.Digest = digest
	return s
}

func TestStatus(t *testing.T) {
	web := deploy("default", "web", "", "")
	lb := `apiVersion: v1
kind: Service
metadata: {name: public, namespace: default}
spec: {type: LoadBalancer, selector: {app: web}, ports: [{port: 80}]}`
	invalid := policy("default", "bad", "podSelector: {}, ingres: []")
	rollout := `apiVersion: argoproj.io/v1alpha1
kind: Rollout
metadata: {name: canary, namespace: default}
spec: {template: {metadata: {labels: {app: canary}}, spec: {containers: [{name: app}]}}}`
	sgPolicy := `apiVersion: vpcresources.k8s.aws/v1beta1
kind: SecurityGroupPolicy
metadata: {name: pods, namespace: default}
spec: {securityGroups: {groupIds: [sg-0123]}}`

	tests := []struct {
		name    string
		docs    []string
		problem *model.Problem
		want    model.AnalysisStatus
	}{
		{name: "no problem", docs: []string{web}, want: model.AnalysisDone},
		{name: "gate level", docs: []string{hostDeploy("default", "agent")}, want: model.AnalysisDone},
		{name: "gate level aws code", docs: []string{web, sgPolicy}, want: model.AnalysisDone},
		{name: "warning", docs: []string{web, deploy("default", "port", "", "{containerPort: 80, hostPort: 80}")},
			want: model.AnalysisDone},
		{name: "partial: load balancer", docs: []string{web, lb}, want: model.AnalysisPartial},
		{name: "partial: custom workload kind", docs: []string{web, rollout}, want: model.AnalysisPartial},
		{name: "input: invalid object", docs: []string{web, invalid}, want: model.AnalysisPartial},
		{name: "input: bundle problem", docs: []string{web},
			problem: &model.Problem{Reason: model.ReasonRenderFailed, Subject: string(appSource)}, want: model.AnalysisPartial},
		{name: "unknown code", docs: []string{web},
			problem: &model.Problem{Reason: "from-a-newer-build", Subject: string(appSource)}, want: model.AnalysisPartial},
		{name: "bundle warning", docs: []string{web},
			problem: &model.Problem{Reason: model.ReasonSourceStale, Subject: string(appSource)}, want: model.AnalysisDone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := testutil.NewBundle("lab").Profile(testutil.LabProfile()).Git(snap(t, appSource, tt.docs...), "default")
			if tt.problem != nil {
				b.Problem(*tt.problem)
			}
			if a := analyze(t, b.Build(t)); a.Status != tt.want {
				t.Errorf("status %s, want %s; problems %+v", a.Status, tt.want, a.Problems)
			}
		})
	}
}

// Every Bundle, snapshot, fragment and core problem is listed once.
func TestProblemsAreCollected(t *testing.T) {
	s := snap(t, appSource,
		deploy("default", "web", "", "{containerPort: 80, hostPort: 8080}"),
		policy("default", "named", "podSelector: {}, ingress: [{ports: [{port: nothing}]}]"),
	)
	s = withSnapshotProblem(t, s, model.Problem{Reason: model.ReasonSymlinkSkipped, Subject: "docs/link"})
	b := testutil.NewBundle("lab").Profile(testutil.LabProfile()).Git(s, "default").
		Problem(model.Problem{Reason: model.ReasonSourceStale, Subject: string(appSource)}).Build(t)

	a := analyze(t, b)
	got := make(map[model.ReasonCode]int)
	for _, p := range a.Problems {
		got[p.Reason]++
	}
	expected := map[model.ReasonCode]int{
		model.ReasonSymlinkSkipped:      1, // snapshot
		model.ReasonSourceStale:         1, // bundle
		model.ReasonHostPort:            1, // fragment
		model.ReasonNamedPortUnresolved: 1, // core
	}
	if !maps.Equal(got, expected) {
		t.Errorf("problems by reason %v, want %v", got, expected)
	}
	if !slices.IsSortedFunc(a.Problems, func(p, q model.Problem) int {
		switch {
		case p.Reason < q.Reason, p.Reason == q.Reason && p.Subject < q.Subject:
			return -1
		case p.Reason == q.Reason && p.Subject == q.Subject:
			return 0
		}
		return 1
	}) {
		t.Errorf("problems out of order: %+v", a.Problems)
	}
}

func TestProfileSources(t *testing.T) {
	t.Run("empty profile", func(t *testing.T) {
		a := runWith(t, model.ClusterProfile{}, deploy("default", "web", "", ""))
		if a.Profile.Sources != nil {
			t.Errorf("sources %v, want nil", a.Profile.Sources)
		}
		if !reflect.DeepEqual(a.Profile, model.ClusterProfile{}) {
			t.Errorf("profile %+v, want empty", a.Profile)
		}
	})
	t.Run("lab profile", func(t *testing.T) {
		a := run(t, deploy("default", "web", "", ""))
		expected := testutil.LabProfile()
		expected.Sources = map[string]model.ProfileSource{
			"cni": model.ProfileFromAdmin, "networkPolicyEnforcement": model.ProfileFromAdmin,
			"podCIDRs": model.ProfileFromAdmin,
		}
		if !reflect.DeepEqual(a.Profile, expected) {
			t.Errorf("profile %+v, want %+v", a.Profile, expected)
		}
	})
	t.Run("every field, node groups sorted", func(t *testing.T) {
		prefix := func(s string) []netip.Prefix { return []netip.Prefix{netip.MustParsePrefix(s)} }
		p := model.ClusterProfile{
			CNI:                      "vpc-cni",
			NetworkPolicyEnforcement: model.ToggleOn,
			NetworkPolicyMode:        "standard",
			PodSecurityGroups:        model.ToggleOff,
			ExternalSNAT:             model.ToggleOff,
			ExcludeSNATCIDRs:         prefix("10.99.0.0/16"),
			CustomNetworking:         model.ToggleOff,
			EphemeralPorts:           &model.PortRange{Protocol: model.ProtocolTCP, From: 1024, To: 65535},
			NodeGroups: []model.NodeGroup{{
				Name:           "general",
				Subnets:        []string{"subnet-b", "subnet-a", "subnet-b"},
				SecurityGroups: []string{"sg-2", "sg-1", "sg-2"},
			}},
			PodCIDRs:             prefix("10.244.0.0/16"),
			IPBlockAppliesToPods: model.ToggleOn,
			NotInternet:          prefix("11.0.0.0/8"),
			PrivateNetworks:      []model.NamedNetwork{{Name: "office", Prefixes: prefix("10.1.0.0/16")}},
			LinkLocalNetworks:    []model.NamedNetwork{{Name: "imds", Prefixes: prefix("169.254.169.254/32")}},
			NamespaceLabels:      map[string]map[string]string{"default": {"team": "a"}},
			KeptTagKeys:          []string{"env"},
		}
		a := runWith(t, p, deploy("default", "web", "", ""))
		fields := []string{"cni", "networkPolicyEnforcement", "networkPolicyMode", "podSecurityGroups", "externalSNAT",
			"excludeSNATCIDRs", "customNetworking", "ephemeralPorts", "nodeGroups", "podCIDRs", "ipBlockAppliesToPods",
			"notInternet", "privateNetworks", "linkLocalNetworks", "namespaceLabels", "keptTagKeys"}
		sources := make(map[string]model.ProfileSource, len(fields))
		for _, f := range fields {
			sources[f] = model.ProfileFromAdmin
		}
		if !maps.Equal(a.Profile.Sources, sources) {
			t.Errorf("sources %v, want %v", a.Profile.Sources, sources)
		}
		expected := p
		expected.Sources = sources
		expected.NodeGroups = []model.NodeGroup{{
			Name: "general", Subnets: []string{"subnet-a", "subnet-b"}, SecurityGroups: []string{"sg-1", "sg-2"},
		}}
		got := a.Profile
		got.Sources = sources
		if !reflect.DeepEqual(got, expected) {
			t.Errorf("profile %+v, want %+v", got, expected)
		}
		if !slices.Equal(p.NodeGroups[0].Subnets, []string{"subnet-b", "subnet-a", "subnet-b"}) {
			t.Errorf("the input's subnets were changed: %v", p.NodeGroups[0].Subnets)
		}
	})
	t.Run("node group without lists", func(t *testing.T) {
		p := testutil.LabProfile()
		p.NodeGroups = []model.NodeGroup{{Name: "general"}}
		a := runWith(t, p, deploy("default", "web", "", ""))
		expected := []model.NodeGroup{{Name: "general", Subnets: []string{}, SecurityGroups: []string{}}}
		// Both lists encode as [], never null.
		if !reflect.DeepEqual(a.Profile.NodeGroups, expected) {
			t.Errorf("node groups %#v, want %#v", a.Profile.NodeGroups, expected)
		}
		if g := p.NodeGroups[0]; g.Subnets != nil || g.SecurityGroups != nil {
			t.Errorf("the input's node group was changed: %#v", g)
		}
	})
}

// A value a snapshot reveals beats the admin's, and the difference is
// reported.
func TestRevealedProfileValueWins(t *testing.T) {
	reveal := fakeAdapter{change: func(f *model.Fragment) {
		f.Profile = &model.ClusterProfile{
			NetworkPolicyEnforcement: model.ToggleOff,
			CustomNetworking:         model.ToggleOff,
		}
	}}
	an := newAnalyzerWith(t, []core.Adapter{reveal, k8s.NewCluster()}, roomy())
	b := app(t, testutil.LabProfile(), clientServer(denyIngress("default"))...)
	a, err := try(context.Background(), t, an, b)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Validate(); err != nil {
		t.Fatalf("result does not validate: %v", err)
	}
	expected := testutil.LabProfile()
	expected.NetworkPolicyEnforcement = model.ToggleOff
	expected.CustomNetworking = model.ToggleOff
	expected.Sources = map[string]model.ProfileSource{
		"cni":                      model.ProfileFromAdmin,
		"podCIDRs":                 model.ProfileFromAdmin,
		"networkPolicyEnforcement": model.ProfileFromAWS,
		"customNetworking":         model.ProfileFromAWS,
	}
	if !reflect.DeepEqual(a.Profile, expected) {
		t.Errorf("profile %+v, want %+v", a.Profile, expected)
	}
	got := problems(a, model.ReasonProfileConflict)
	if len(got) != 1 || got[0].Subject != "networkPolicyEnforcement" {
		t.Errorf("profile-conflict problems %+v, want one about networkPolicyEnforcement", got)
	}
	if a.Status != model.AnalysisDone {
		t.Errorf("status %s", a.Status)
	}
	// The verdicts assume the merged value.
	wantAll(t, a, client, server, model.Allow)
}

func TestProblemsOrderedByOriginAndMessage(t *testing.T) {
	problem := func(line int, message string) model.Problem {
		p := model.Problem{Reason: model.ReasonSourceStale, Subject: string(appSource), Message: message}
		if line != 0 {
			p.Origin = &model.Origin{Source: appSource, File: "manifests.yaml", Line: line}
		}
		return p
	}
	b := plainBundle(t)
	b.Problems = []model.Problem{problem(9, "a"), problem(3, "b"), problem(0, "c"), problem(3, "a")}
	got := problems(analyze(t, b), model.ReasonSourceStale)
	expected := []model.Problem{problem(0, "c"), problem(3, "a"), problem(3, "b"), problem(9, "a")}
	if !reflect.DeepEqual(got, expected) {
		t.Errorf("problems %+v, want %+v", got, expected)
	}
}

func TestCanceledWhileRunning(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	canceling := fakeAdapter{change: func(*model.Fragment) { cancel() }}
	a, err := try(ctx, t, newAnalyzerWith(t, []core.Adapter{canceling}, roomy()), plainBundle(t))
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error %v, want context.Canceled", err)
	}
	if !reflect.DeepEqual(a, model.Analysis{}) {
		t.Errorf("a result came with the error: %+v", a)
	}
}

func TestOneSpacePerAnalysis(t *testing.T) {
	var spaces atomic.Int64
	counting := func() sets.Space {
		spaces.Add(1)
		return sets.NewIntervalSpace()
	}
	an, err := core.NewAnalyzer(adapters(), counting, core.Options{Limits: roomy()})
	if err != nil {
		t.Fatal(err)
	}
	b := busy(t)
	for call := range 3 {
		before := spaces.Load()
		if _, err := try(context.Background(), t, an, b); err != nil {
			t.Fatal(err)
		}
		if n := spaces.Load() - before; n != 1 {
			t.Errorf("call %d made %d spaces, want 1", call, n)
		}
	}
}

// awsAdapter reads any aws snapshot as an empty fragment.
type awsAdapter struct{}

func (awsAdapter) Kind() model.SourceKind { return model.SourceAWS }

func (awsAdapter) Translate(_ context.Context, s model.Snapshot) (model.Fragment, error) {
	return model.Fragment{Source: s.Key.Source}, nil
}

// This build analyzes no AWS layer, whatever adapters it is given.
func TestAWSIsRefusedWithAnAdapter(t *testing.T) {
	bundle := func(t *testing.T) model.Bundle {
		return testutil.NewBundle("lab").Profile(testutil.LabProfile()).
			Git(snap(t, appSource, deploy("default", "web", "", "")), "default").
			AWS(model.Snapshot{Key: model.ReadKey{Source: "aws/lab"}, ContractVersion: model.ContractVersion,
				Digest: "sha256:0000", Objects: []model.Object{}}).
			Build(t)
	}
	tests := map[string]func(*model.Bundle){
		"source and snapshot": func(*model.Bundle) {},
		"source alone": func(b *model.Bundle) {
			b.Snapshots = slices.DeleteFunc(b.Snapshots,
				func(s model.Snapshot) bool { return s.Key.Source == "aws/lab" })
		},
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			b := bundle(t)
			change(&b)
			an := newAnalyzerWith(t, append(adapters(), awsAdapter{}), roomy())
			a, err := try(context.Background(), t, an, b)
			if err == nil {
				t.Fatal("no error")
			}
			if !reflect.DeepEqual(a, model.Analysis{}) {
				t.Errorf("a result came with the error: %+v", a)
			}
		})
	}
}

// newSpace is called after every snapshot is translated, so canceling there
// cancels an analysis whose translation is complete.
func TestCanceledAfterTranslation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var canceled atomic.Bool
	canceling := func() sets.Space {
		cancel()
		canceled.Store(true)
		return sets.NewIntervalSpace()
	}
	an, err := core.NewAnalyzer(adapters(), canceling, core.Options{Limits: roomy()})
	if err != nil {
		t.Fatal(err)
	}
	a, err := try(ctx, t, an, busy(t))
	if !canceled.Load() {
		t.Fatal("newSpace was never called")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error %v, want context.Canceled", err)
	}
	if !reflect.DeepEqual(a, model.Analysis{}) {
		t.Errorf("a result came with the error: %+v", a)
	}
}
