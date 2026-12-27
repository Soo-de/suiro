package core_test

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/core/adapter/k8s"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

const (
	sourceA = model.SourceID("team/a")
	sourceB = model.SourceID("team/b")
	sourceC = model.SourceID("team/c")
)

var (
	inAlpha = dep("alpha", "a")
	inExtra = dep("extra", "x")
	inBeta  = dep("beta", "b")
	inGamma = dep("gamma", "c")
)

// threeSources are sources a, b and c, registered on alpha, beta and gamma,
// with one workload each; a also uses namespace extra. docs are added to the
// source they are listed under.
func threeSources(t *testing.T, docs map[model.SourceID][]string) *testutil.Bundle {
	t.Helper()
	x := testutil.NewBundle("lab").Profile(testutil.LabProfile())
	own := map[model.SourceID][]string{
		sourceA: {deploy("alpha", "a", "", ""), deploy("extra", "x", "", "")},
		sourceB: {deploy("beta", "b", "", "")},
		sourceC: {deploy("gamma", "c", "", "")},
	}
	for id, namespace := range map[model.SourceID]string{sourceA: "alpha", sourceB: "beta", sourceC: "gamma"} {
		x.Git(snap(t, id, slices.Concat(own[id], docs[id])...), namespace)
	}
	return x
}

// wantCovered checks that exactly the pairs with a covered end are Unknown
// for the reasons, with no outcomes, and that every other pair is allowed.
func wantCovered(t *testing.T, a testutil.Listed, covered []model.EndpointKey, reasons ...model.ReasonCode) {
	t.Helper()
	for _, p := range a.Paths {
		if !slices.Contains(covered, p.Key.Source) && !slices.Contains(covered, p.Key.Destination) {
			if p.Verdict != model.Allow || p.Reasons != nil {
				t.Errorf("%s: %s %v, want an uncovered allow", p.Key, p.Verdict, p.Reasons)
			}
			continue
		}
		if p.Verdict != model.Unknown || p.Outcomes != "" || !slices.Equal(p.Reasons, reasons) {
			t.Errorf("%s: %s %q %v, want unknown %v", p.Key, p.Verdict, p.Outcomes, p.Reasons, reasons)
		}
	}
	if len(a.Paths) == 0 {
		t.Error("no paths")
	}
}

func TestBundleProblemCoversItsSource(t *testing.T) {
	failed := model.Problem{Reason: model.ReasonRenderFailed, Subject: string(sourceA)}
	a := analyze(t, threeSources(t, nil).Problem(failed).Build(t))
	wantCovered(t, a, []model.EndpointKey{inAlpha, inExtra}, model.ReasonRenderFailed)
	if a.Status != model.AnalysisPartial {
		t.Errorf("status %s", a.Status)
	}
}

func TestInputReasonOverridesGates(t *testing.T) {
	docs := map[model.SourceID][]string{sourceA: {denyIngress("alpha"), denyEgress("alpha")}}
	failed := model.Problem{Reason: model.ReasonRenderFailed, Subject: string(sourceA)}
	a := analyze(t, threeSources(t, docs).Problem(failed).Build(t))
	wantAll(t, a, inBeta, inAlpha, model.Unknown, model.ReasonRenderFailed)
	wantAll(t, a, inAlpha, inBeta, model.Unknown, model.ReasonRenderFailed)
}

func TestUnreadSourceCoversItsNamespaces(t *testing.T) {
	// Source b writes into the namespaces source a is registered on and has
	// used before.
	docs := map[model.SourceID][]string{sourceB: {deploy("alpha", "other", "", ""), deploy("old", "yard", "", "")}}
	b := threeSources(t, docs).
		Problem(model.Problem{Reason: model.ReasonSourceUnread, Subject: string(sourceA)}).Build(t)
	b.Snapshots = slices.DeleteFunc(b.Snapshots, func(s model.Snapshot) bool { return s.Key.Source == sourceA })
	b.UsedNamespaces[sourceA] = []string{"old"}
	a := analyze(t, b)
	wantCovered(t, a, []model.EndpointKey{dep("alpha", "other"), dep("old", "yard")}, model.ReasonSourceUnread)
}

func TestSnapshotProblemCoversItsSource(t *testing.T) {
	b := threeSources(t, nil).Build(t)
	for i, s := range b.Snapshots {
		if s.Key.Source == sourceA {
			b.Snapshots[i] = withSnapshotProblem(t, s,
				model.Problem{Reason: model.ReasonRenderTimeout, Subject: string(sourceA)})
		}
	}
	a := analyze(t, b)
	wantCovered(t, a, []model.EndpointKey{inAlpha, inExtra}, model.ReasonRenderTimeout)
	if len(problems(a, model.ReasonRenderTimeout)) != 1 {
		t.Errorf("problems %+v", a.Problems)
	}
}

func TestFragmentProblemCoversItsSource(t *testing.T) {
	adapter := fakeAdapter{change: func(f *model.Fragment) {
		if f.Source == sourceA {
			f.Problems = append(f.Problems,
				model.Problem{Reason: model.ReasonIPFamilyUnsupported, Subject: string(sourceA)})
		}
	}}
	an := newAnalyzerWith(t, []core.Adapter{adapter, k8s.NewCluster()}, roomy())
	a, err := try(context.Background(), t, an, threeSources(t, nil).Build(t))
	if err != nil {
		t.Fatal(err)
	}
	wantCovered(t, testutil.List(t, a), []model.EndpointKey{inAlpha, inExtra}, model.ReasonIPFamilyUnsupported)
}

func TestInvalidObject(t *testing.T) {
	t.Run("namespaced covers its namespace only", func(t *testing.T) {
		bad := policy("extra", "bad", "podSelector: {}, ingres: []")
		a := analyze(t, threeSources(t, map[model.SourceID][]string{sourceA: {bad}}).Build(t))
		wantCovered(t, a, []model.EndpointKey{inExtra}, model.ReasonObjectInvalid)
	})
	t.Run("cluster scoped covers its source", func(t *testing.T) {
		bad := namespaceDoc("zeta", `team: "not a label value!"`)
		a := analyze(t, threeSources(t, map[model.SourceID][]string{sourceA: {bad}}).Build(t))
		wantCovered(t, a, []model.EndpointKey{inAlpha, inExtra}, model.ReasonObjectInvalid)
	})
}

func TestProblemsThatCoverNoPath(t *testing.T) {
	cluster := snap(t, clusterSource, namespaceDoc("alpha", ""), namespaceDoc("beta", ""), namespaceDoc("gamma", ""))
	tests := map[string]model.Problem{
		"cluster input problem": {Reason: model.ReasonAccessDenied, Subject: string(clusterSource)},
		"cluster unknown code":  {Reason: "from-a-newer-build", Subject: string(clusterSource)},
		"warning":               {Reason: model.ReasonSourceStale, Subject: string(sourceA)},
	}
	for name, problem := range tests {
		t.Run(name, func(t *testing.T) {
			a := analyze(t, threeSources(t, nil).Cluster(cluster).Problem(problem).Build(t))
			wantCovered(t, a, nil)
		})
	}
	t.Run("cluster snapshot problem", func(t *testing.T) {
		broken := withSnapshotProblem(t, cluster,
			model.Problem{Reason: model.ReasonSnapshotLimit, Subject: string(clusterSource)})
		wantCovered(t, analyze(t, threeSources(t, nil).Cluster(broken).Build(t)), nil)
	})
}

func TestUnknownReasonCode(t *testing.T) {
	const code = model.ReasonCode("from-a-newer-build")
	t.Run("about a source", func(t *testing.T) {
		a := analyze(t, threeSources(t, nil).
			Problem(model.Problem{Reason: code, Subject: string(sourceB)}).Build(t))
		wantCovered(t, a, []model.EndpointKey{inBeta}, code)
	})
	t.Run("in a snapshot", func(t *testing.T) {
		b := threeSources(t, nil).Build(t)
		for i, s := range b.Snapshots {
			if s.Key.Source == sourceB {
				b.Snapshots[i] = withSnapshotProblem(t, s, model.Problem{Reason: code, Subject: "something"})
			}
		}
		// It covers at least the source that carried it.
		a := analyze(t, b)
		wantAll(t, a, inAlpha, inBeta, model.Unknown, code)
		wantAll(t, a, inBeta, model.EndpointInternet, model.Unknown, code)
	})
	t.Run("about no source", func(t *testing.T) {
		a := analyze(t, threeSources(t, nil).Problem(model.Problem{Reason: code, Subject: "nobody"}).Build(t))
		wantCovered(t, a, []model.EndpointKey{inAlpha, inExtra, inBeta, inGamma}, code)
	})
}

func TestEveryCoveringReasonIsListed(t *testing.T) {
	b := threeSources(t, nil).
		Problem(model.Problem{Reason: model.ReasonSourceUnread, Subject: string(sourceA)}).
		Problem(model.Problem{Reason: model.ReasonRenderFailed, Subject: string(sourceA)}).
		Problem(model.Problem{Reason: model.ReasonAccessDenied, Subject: string(sourceB)}).
		Build(t)
	a := analyze(t, b)
	wantAll(t, a, inAlpha, inBeta, model.Unknown,
		model.ReasonAccessDenied, model.ReasonRenderFailed, model.ReasonSourceUnread)
	wantAll(t, a, inAlpha, inGamma, model.Unknown, model.ReasonRenderFailed, model.ReasonSourceUnread)
	wantAll(t, a, inGamma, inBeta, model.Unknown, model.ReasonAccessDenied)
}

func TestEqualDuplicates(t *testing.T) {
	// a ships the same policy and workload of namespace gamma as c does.
	shared := []string{denyIngress("gamma"), deploy("gamma", "c", "", "")}
	once := analyze(t, threeSources(t, map[model.SourceID][]string{sourceC: {denyIngress("gamma")}}).Build(t))
	a := analyze(t, threeSources(t, map[model.SourceID][]string{
		sourceA: shared, sourceC: {denyIngress("gamma")},
	}).Build(t))
	// Two keys, each from two sources.
	if n := len(problems(a, model.ReasonDuplicateResource)); n != 4 {
		t.Errorf("%d duplicate-resource problems, want one per key and source: %+v", n, a.Problems)
	}
	if len(problems(a, model.ReasonConflictingResource)) != 0 || a.Status != model.AnalysisDone {
		t.Errorf("status %s problems %+v", a.Status, a.Problems)
	}
	if !reflect.DeepEqual(a.Paths, once.Paths) {
		t.Errorf("paths changed:\n%+v\n%+v", a.Paths, once.Paths)
	}
	if got, expected := keys(a), keys(once); !slices.Equal(got, expected) {
		t.Errorf("endpoints %v, want %v", got, expected)
	}
	wantAll(t, a, inAlpha, inGamma, model.Deny)
}

func TestConflictingResources(t *testing.T) {
	inDelta, other := dep("delta", "d"), dep("delta", "e")
	tests := map[string][2]string{
		"policy":   {denyIngress("shared"), policy("shared", "deny-ingress", "podSelector: {}, policyTypes: [Egress]")},
		"workload": {deploy("shared", "w", "", ""), deploy("shared", "w", "tier: other", "")},
	}
	for name, bodies := range tests {
		t.Run(name, func(t *testing.T) {
			x := threeSources(t, map[model.SourceID][]string{sourceA: {bodies[0]}, sourceB: {bodies[1]}})
			x.Git(snap(t, "team/d", deploy("delta", "d", "", ""), deploy("delta", "e", "", "")), "delta")
			a := analyze(t, x.Build(t))

			var subjects []string
			for _, p := range problems(a, model.ReasonConflictingResource) {
				subjects = append(subjects, p.Subject)
				if p.Origin == nil || string(p.Origin.Source) != p.Subject {
					t.Errorf("problem about %s has origin %+v", p.Subject, p.Origin)
				}
			}
			if !slices.Equal(subjects, []string{string(sourceA), string(sourceB)}) {
				t.Errorf("subjects %v, want both sources once", subjects)
			}
			if a.Status != model.AnalysisPartial {
				t.Errorf("status %s", a.Status)
			}
			reason := model.ReasonConflictingResource
			for _, covered := range []model.EndpointKey{inAlpha, inExtra, inBeta} {
				wantAll(t, a, covered, inDelta, model.Unknown, reason)
				wantAll(t, a, inDelta, covered, model.Unknown, reason)
			}
			wantAll(t, a, inDelta, other, model.Allow)
			wantAll(t, a, inGamma, inDelta, model.Allow)
		})
	}
}

func TestNamespaceObjectsNeverConflictAsResources(t *testing.T) {
	x := threeSources(t, map[model.SourceID][]string{sourceA: {namespaceDoc("alpha", "team: x")}})
	x.Cluster(snap(t, clusterSource, namespaceDoc("alpha", "team: z"), namespaceDoc("beta", ""),
		namespaceDoc("gamma", "")))
	a := analyze(t, x.Build(t))
	wantCovered(t, a, nil)
	if n := len(problems(a, model.ReasonConflictingResource)) + len(problems(a, model.ReasonDuplicateResource)); n != 0 {
		t.Errorf("git and cluster declarations raised %+v", a.Problems)
	}
}

// A problem about a file or a chart belongs to the source that carried it.
func TestSnapshotProblemAboutNoSourceCoversItsCarrier(t *testing.T) {
	b := threeSources(t, nil).Build(t)
	for i, s := range b.Snapshots {
		if s.Key.Source == sourceA {
			b.Snapshots[i] = withSnapshotProblem(t, s,
				model.Problem{Reason: model.ReasonRenderFailed, Subject: "charts/app"})
		}
	}
	wantCovered(t, analyze(t, b), []model.EndpointKey{inAlpha, inExtra}, model.ReasonRenderFailed)
}

// A source-wide or unknown code covers the source that carried it together
// with the source its Subject names.
func TestCoverageByCarrierAndSubject(t *testing.T) {
	both := []model.EndpointKey{inAlpha, inExtra, inBeta}
	carrier := []model.EndpointKey{inAlpha, inExtra}
	for _, code := range []model.ReasonCode{"from-a-newer-build", model.ReasonRenderFailed} {
		for name, tt := range map[string]struct {
			subject string
			covered []model.EndpointKey
		}{
			"another source": {string(sourceB), both},
			"no source":      {"nobody", carrier},
		} {
			problem := model.Problem{Reason: code, Subject: tt.subject}
			t.Run(string(code)+" in a snapshot about "+name, func(t *testing.T) {
				b := threeSources(t, nil).Build(t)
				for i, s := range b.Snapshots {
					if s.Key.Source == sourceA {
						b.Snapshots[i] = withSnapshotProblem(t, s, problem)
					}
				}
				wantCovered(t, analyze(t, b), tt.covered, code)
			})
		}
	}
	for name, tt := range map[string]struct {
		subject string
		covered []model.EndpointKey
	}{
		"another source": {string(sourceB), both},
		"no source":      {"nobody", carrier},
	} {
		t.Run("in a fragment about "+name, func(t *testing.T) {
			adapter := fakeAdapter{change: func(f *model.Fragment) {
				if f.Source == sourceA {
					f.Problems = append(f.Problems,
						model.Problem{Reason: model.ReasonIPFamilyUnsupported, Subject: tt.subject})
				}
			}}
			an := newAnalyzerWith(t, []core.Adapter{adapter, k8s.NewCluster()}, roomy())
			a, err := try(context.Background(), t, an, threeSources(t, nil).Build(t))
			if err != nil {
				t.Fatal(err)
			}
			wantCovered(t, testutil.List(t, a), tt.covered, model.ReasonIPFamilyUnsupported)
		})
	}
	t.Run("in the Bundle about no source", func(t *testing.T) {
		const code = model.ReasonCode("from-a-newer-build")
		a := analyze(t, threeSources(t, nil).Problem(model.Problem{Reason: code, Subject: "nobody"}).Build(t))
		wantCovered(t, a, []model.EndpointKey{inAlpha, inExtra, inBeta, inGamma}, code)
		for _, p := range a.Paths {
			if p.Verdict != model.Unknown {
				t.Errorf("%s: %s, want every path unknown", p.Key, p.Verdict)
			}
		}
	})
}

// clusterAdapter reads cluster snapshots and adds a problem to the fragment.
type clusterAdapter struct{ problem model.Problem }

func (c clusterAdapter) Kind() model.SourceKind { return model.SourceCluster }

func (c clusterAdapter) Translate(ctx context.Context, s model.Snapshot) (model.Fragment, error) {
	out, err := k8s.NewCluster().Translate(ctx, s)
	out.Problems = append(out.Problems, c.problem)
	return out, err
}

func TestClusterFragmentProblemMakesTheReadUnusable(t *testing.T) {
	adapter := clusterAdapter{model.Problem{Reason: model.ReasonIPFamilyUnsupported, Subject: "namespaces"}}
	an := newAnalyzerWith(t, []core.Adapter{k8s.New(), adapter}, roomy())
	worker := dep("jobs", "worker")
	tests := map[string]struct {
		profile map[string]map[string]string
		verdict model.Verdict
		reasons []model.ReasonCode
	}{
		"nothing to fall back to": {verdict: model.Unknown,
			reasons: []model.ReasonCode{model.ReasonNamespaceLabelsUnknown}},
		"profile": {profile: map[string]map[string]string{"jobs": {"team": "z"}}, verdict: model.Deny},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			p := testutil.LabProfile()
			p.NamespaceLabels = tt.profile
			b := testutil.NewBundle("lab").Profile(p).
				Git(snap(t, appSource, deploy("default", "server", "", ""), deploy("jobs", "worker", "", ""),
					ingressFrom("default", "in", "server", unlabelledPeer)), "default").
				Cluster(snap(t, clusterSource, namespaceDoc("default", ""), namespaceDoc("jobs", "team: x"))).
				Build(t)
			a, err := try(context.Background(), t, an, b)
			if err != nil {
				t.Fatal(err)
			}
			wantAll(t, testutil.List(t, a), worker, server, tt.verdict, tt.reasons...)
			wantAll(t, testutil.List(t, a), server, worker, model.Allow)
		})
	}
}

func TestDuplicateServiceIsListedOnce(t *testing.T) {
	shared := service("gamma", "api", "c", "{port: 80}")
	a := analyze(t, threeSources(t, map[model.SourceID][]string{sourceA: {shared}, sourceC: {shared}}).Build(t))
	got := endpoint(t, a, inGamma).Services
	if len(got) != 1 || got[0].Name != "gamma/api" || len(got[0].Mappings) != 1 {
		t.Errorf("services %+v, want gamma/api once", got)
	}
	if n := len(problems(a, model.ReasonDuplicateResource)); n != 2 {
		t.Errorf("%d duplicate-resource problems, want one per source: %+v", n, a.Problems)
	}
}

// undeterminedPeers are the two peers whose match against the pod jobs/worker
// cannot be told, each for its own reason.
const (
	unlabelledPeer = "{namespaceSelector: {matchLabels: {team: x}}}"
	podBlockPeer   = "{ipBlock: {cidr: 10.0.0.0/8}}"
)

// Neighboring ports with one verdict but different reasons stay apart.
func TestDifferentReasonsDoNotMerge(t *testing.T) {
	in := policy("default", "in", "podSelector: {matchLabels: {app: server}}, policyTypes: [Ingress], ingress: ["+
		"{from: ["+unlabelledPeer+"], ports: [{port: 80}]}, {from: ["+podBlockPeer+"], ports: [{port: 81}]}]")
	a := run(t, deploy("default", "server", "", ""), deploy("jobs", "worker", "", ""), in)
	worker := dep("jobs", "worker")
	got := ranges(a, worker, server)
	expected := []string{"tcp/0-79=deny", "tcp/80-80=unknown", "tcp/81-81=unknown", "tcp/82-65535=deny",
		"udp/0-65535=deny"}
	if !slices.Equal(got, expected) {
		t.Fatalf("ranges %v, want %v", got, expected)
	}
	wantTCP(t, a, worker, server, 80, model.Unknown, model.ReasonNamespaceLabelsUnknown)
	wantTCP(t, a, worker, server, 81, model.Unknown, model.ReasonIPBlockPodMatchUnknown)
}

func TestEveryUndeterminedPeerGivesItsReason(t *testing.T) {
	for name, peers := range map[string]string{
		"selector first": unlabelledPeer + ", " + podBlockPeer,
		"block first":    podBlockPeer + ", " + unlabelledPeer,
	} {
		t.Run(name, func(t *testing.T) {
			a := run(t, deploy("default", "server", "", ""), deploy("jobs", "worker", "", ""),
				ingressFrom("default", "in", "server", peers))
			wantAll(t, a, dep("jobs", "worker"), server, model.Unknown,
				model.ReasonIPBlockPodMatchUnknown, model.ReasonNamespaceLabelsUnknown)
		})
	}
}

func TestInputAndStepReasonsAreBothListed(t *testing.T) {
	lone := podKey("default", "lone")
	b := testutil.NewBundle("lab").Profile(testutil.LabProfile()).
		Git(snap(t, appSource, deploy("default", "client", "", ""), barePod("default", "lone")), "default").
		Problem(model.Problem{Reason: model.ReasonRenderFailed, Subject: string(appSource)}).Build(t)
	a := analyze(t, b)
	wantAll(t, a, dep("default", "client"), lone, model.Unknown,
		model.ReasonRenderFailed, model.ReasonStandalonePod)
	wantAll(t, a, lone, model.EndpointInternet, model.Unknown,
		model.ReasonRenderFailed, model.ReasonStandalonePod)
	wantAll(t, a, dep("default", "client"), model.EndpointInternet, model.Unknown, model.ReasonRenderFailed)
}

// One endpoint step per endpoint carries every code that puts it there.
func TestEndpointStepListsEveryCode(t *testing.T) {
	lone := podKey("default", "lone")
	loadBalancer := `apiVersion: v1
kind: Service
metadata: {name: public, namespace: default}
spec: {type: LoadBalancer, selector: {app: lone}, ports: [{port: 80}]}`
	pod := barePod("default", "lone")
	effect, alone, kind := model.ReasonAWSControllerEffect, model.ReasonStandalonePod,
		model.ReasonWorkloadKindUnsupported

	t.Run("standalone pod beside an unsupported kind", func(t *testing.T) {
		a := run(t, pod, rollout("default"))
		wantAll(t, a, model.EndpointInternet, lone, model.Unknown, alone, kind)
		wantAll(t, a, lone, model.EndpointInternet, model.Unknown, alone, kind)
	})
	t.Run("exposed standalone pod", func(t *testing.T) {
		a := run(t, pod, loadBalancer)
		wantAll(t, a, model.EndpointInternet, lone, model.Unknown, effect, alone)
		wantAll(t, a, lone, model.EndpointInternet, model.Unknown, alone)
	})
	t.Run("all three", func(t *testing.T) {
		a := run(t, pod, loadBalancer, rollout("default"))
		wantAll(t, a, model.EndpointInternet, lone, model.Unknown, effect, alone, kind)
	})
}

// A cut-off pair says nothing about its steps.
func TestCutOffPairDropsStepReasons(t *testing.T) {
	x := testutil.NewBundle("lab").Profile(testutil.LabProfile()).
		Git(snap(t, appSource, barePod("default", "lone")), "default")
	cut := limited(func(l *model.Limits) { l.Evaluations = 1 })
	a := analyzeLimits(t, x.Build(t), cut)
	wantAll(t, a, podKey("default", "lone"), model.EndpointInternet, model.Unknown, model.ReasonAnalysisLimit)
	wantAll(t, a, model.EndpointInternet, podKey("default", "lone"), model.Unknown, model.ReasonAnalysisLimit)

	x.Problem(model.Problem{Reason: model.ReasonRenderFailed, Subject: string(appSource)})
	a = analyzeLimits(t, x.Build(t), cut)
	wantAll(t, a, model.EndpointInternet, podKey("default", "lone"), model.Unknown,
		model.ReasonAnalysisLimit, model.ReasonRenderFailed)
}

func TestCoveredPathToASplitNetworkHasNoOutcomes(t *testing.T) {
	b := testutil.NewBundle("lab").Profile(testutil.LabProfile()).
		Git(snap(t, appSource, deploy("default", "web", "", ""), egressTo("out", "{cidr: 10.0.0.0/24}")), "default").
		Problem(model.Problem{Reason: model.ReasonRenderFailed, Subject: string(appSource)}).Build(t)
	a := analyze(t, b)
	if n := len(endpoint(t, a, model.EndpointExternalPrivate).Classes); n != 2 {
		t.Fatalf("%d classes, want a split network", n)
	}
	p := at(t, a, dep("default", "web"), model.EndpointExternalPrivate, model.ProtocolTCP, 80)
	if p.Verdict != model.Unknown || p.Outcomes != "" ||
		!slices.Equal(p.Reasons, []model.ReasonCode{model.ReasonRenderFailed}) {
		t.Errorf("%+v, want unknown render-failed without outcomes", p)
	}
}

// A carrier with no registered and no used namespace covers every path, even
// when the problem's Subject names another source.
func TestCarrierWithNoNamespaceCoversEveryPath(t *testing.T) {
	const bare = model.SourceID("team/d")
	carrier := withSnapshotProblem(t, snap(t, bare),
		model.Problem{Reason: model.ReasonRenderFailed, Subject: string(sourceB)})
	b := threeSources(t, nil).Git(carrier, "").Build(t)
	if used := b.UsedNamespaces[bare]; len(used) != 0 {
		t.Fatalf("carrier uses namespaces %v, want none", used)
	}
	a := analyze(t, b)
	wantCovered(t, a, []model.EndpointKey{inAlpha, inExtra, inBeta, inGamma}, model.ReasonRenderFailed)
	// Neither the carrier nor the Subject holds these.
	for _, third := range []model.EndpointKey{inAlpha, inGamma} {
		wantAll(t, a, third, model.EndpointInternet, model.Unknown, model.ReasonRenderFailed)
		wantAll(t, a, model.EndpointInternet, third, model.Unknown, model.ReasonRenderFailed)
	}
	wantAll(t, a, inAlpha, inGamma, model.Unknown, model.ReasonRenderFailed)
	wantAll(t, a, inGamma, inAlpha, model.Unknown, model.ReasonRenderFailed)
}
