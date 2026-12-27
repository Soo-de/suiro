package inputs

// The expectations follow the causes table of the contract of state changes.

import (
	"encoding/json"
	"net/netip"
	"reflect"
	"slices"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
)

// testCauseAnalysis is a stored result with every input the causes read. Each
// call shares nothing with another.
func testCauseAnalysis() model.Analysis {
	return model.Analysis{
		ID: 1, Kind: model.AnalysisBaseline, Environment: "lab", Status: model.AnalysisDone,
		ToolVersion: "v1", SchemaVersion: 3, AlgorithmVersion: 4, RuleSetVersion: 7,
		Inputs: []model.SnapshotRef{
			{Key: model.ReadKey{Source: "aws/lab"}, Digest: "d-aws"},
			{Key: model.ReadKey{Source: "lab/t/a"}, Revision: "r1", Digest: "d-a"},
			{Key: model.ReadKey{Source: "lab/t/b"}, Revision: "r2", Digest: "d-b"},
		},
		Sources: []model.AnalyzedSource{
			testCauseAnalyzed(testCauseAWS()),
			testCauseAnalyzed(testCauseGit("lab/t/a")),
			testCauseAnalyzed(testCauseGit("lab/t/b")),
		},
		Profile: model.ClusterProfile{
			CNI: "vpc-cni", NetworkPolicyEnforcement: model.ToggleOn,
			PodCIDRs: []netip.Prefix{netip.MustParsePrefix("10.244.0.0/16")},
			Sources: map[string]model.ProfileSource{
				"cni": model.ProfileFromAdmin, "networkPolicyEnforcement": model.ProfileFromAdmin,
				"podCIDRs": model.ProfileFromAdmin,
			},
		},
		Limits: model.Limits{Endpoints: 10, Rules: 10, PrefixesPerEndpoint: 10, PortRangesPerPair: 10, Evaluations: 10},
	}
}

func testCauseAWS() model.Source {
	return model.Source{ID: "aws/lab", Kind: model.SourceAWS, Environment: "lab",
		AWS: &model.AWSSource{Region: "eu-central-1", VPCID: "vpc-1"}}
}

// testCauseAnalyzed is what an analysis keeps of src, which holds no number
// and so cannot be refused.
func testCauseAnalyzed(src model.Source) model.AnalyzedSource {
	out, err := model.NewAnalyzedSource(src)
	if err != nil {
		panic(err)
	}
	return out
}

// testCauseRedefine replaces source i of a, one of testCauseAnalysis, by
// that registration changed by edit.
func testCauseRedefine(a *model.Analysis, i int, edit func(*model.Source)) {
	src := []model.Source{testCauseAWS(), testCauseGit("lab/t/a"), testCauseGit("lab/t/b")}[i]
	edit(&src)
	a.Sources[i] = testCauseAnalyzed(src)
}

func testCauseGit(id model.SourceID) model.Source {
	return model.Source{ID: id, Kind: model.SourceGit, Environment: "lab",
		Owner: model.Owner{Team: "t", Application: string(id)},
		Git: &model.GitSource{RepoURL: "https://github.com/example/x", Path: ".", TargetRevision: "main",
			Render: model.RenderPlain, Namespace: "default"}}
}

func testCauseProblem(reason model.ReasonCode, subject string) model.Problem {
	return model.Problem{Reason: reason, Subject: subject}
}

func testWantCauses(t *testing.T, before, after model.Analysis, want ...model.Cause) {
	t.Helper()
	got := causes(before, after)
	if len(got) == 0 && len(want) == 0 {
		if got != nil {
			t.Errorf("causes = %#v, want nil", got)
		}
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("causes =\n%+v\nwant\n%+v", got, want)
	}
}

func testCause(kind model.CauseKind, subject, before, after string) model.Cause {
	return model.Cause{Kind: kind, Subject: subject, Before: before, After: after}
}

// testRoundTrip is a as a store gives it back.
func testRoundTrip(t *testing.T, a model.Analysis) model.Analysis {
	t.Helper()
	data, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	var out model.Analysis
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCausesTable(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, after func(a *model.Analysis)
		want          []model.Cause
	}{
		{name: "equal results"},
		{name: "a ToolVersion alone", after: func(a *model.Analysis) { a.ToolVersion = "v2" }},
		{name: "a revision alone", after: func(a *model.Analysis) { a.Inputs[1].Revision = "r9" }},
		{name: "header fields that are no input", after: func(a *model.Analysis) {
			a.ID, a.Status, a.Fingerprint, a.Base = 9, model.AnalysisPartial, "other", 1
		}},

		{name: "commit", after: func(a *model.Analysis) { a.Inputs[1].Revision, a.Inputs[1].Digest = "r9", "d9" },
			want: []model.Cause{testCause(model.CauseCommit, "lab/t/a", "r1", "r9")}},
		{name: "commit, same revision", after: func(a *model.Analysis) { a.Inputs[1].Digest = "d9" },
			want: []model.Cause{testCause(model.CauseCommit, "lab/t/a", "r1", "r1")}},
		{name: "commit without revisions", after: func(a *model.Analysis) { a.Inputs[0].Digest = "d9" },
			want: []model.Cause{testCause(model.CauseCommit, "aws/lab", "", "")}},
		{name: "an input only after", after: func(a *model.Analysis) {
			a.Inputs = append(a.Inputs, model.SnapshotRef{Key: model.ReadKey{Source: "lab/t/c"}, Digest: "d-c"})
		}},
		{name: "an input only before", after: func(a *model.Analysis) { a.Inputs = a.Inputs[:2] }},

		{name: "source unreadable", after: func(a *model.Analysis) {
			a.Problems = []model.Problem{testCauseProblem(model.ReasonSourceStale, "lab/t/a")}
		}, want: []model.Cause{testCause(model.CauseSource, "lab/t/a", "", "source-stale")}},
		{name: "source back", before: func(a *model.Analysis) {
			a.Problems = []model.Problem{testCauseProblem(model.ReasonSourceUnread, "lab/t/a")}
		}, want: []model.Cause{testCause(model.CauseSource, "lab/t/a", "source-unread", "")}},
		{name: "source codes sorted and unique", before: func(a *model.Analysis) {
			a.Problems = []model.Problem{testCauseProblem(model.ReasonSourceStale, "lab/t/a")}
		}, after: func(a *model.Analysis) {
			a.Problems = []model.Problem{
				testCauseProblem(model.ReasonSourceUnread, "lab/t/a"),
				testCauseProblem(model.ReasonSourceStale, "lab/t/a"),
				{Reason: model.ReasonSourceStale, Subject: "lab/t/a", Message: "again"},
				testCauseProblem(model.ReasonDigestMismatch, "lab/t/a"),
				testCauseProblem(model.ReasonContractVersionUnknown, "lab/t/a"),
				testCauseProblem(model.ReasonRenderFailed, "lab/t/a"),
			}
		}, want: []model.Cause{testCause(model.CauseSource, "lab/t/a", "source-stale",
			"contract-version-unknown,digest-mismatch,source-stale,source-unread")}},
		{name: "same codes, other message and order", before: func(a *model.Analysis) {
			a.Problems = []model.Problem{testCauseProblem(model.ReasonSourceStale, "lab/t/a"),
				testCauseProblem(model.ReasonDigestMismatch, "lab/t/a")}
		}, after: func(a *model.Analysis) {
			a.Problems = []model.Problem{{Reason: model.ReasonDigestMismatch, Subject: "lab/t/a", Message: "m"},
				testCauseProblem(model.ReasonSourceStale, "lab/t/a"),
				testCauseProblem(model.ReasonSourceStale, "lab/t/a")}
		}},
		{name: "other reasons", after: func(a *model.Analysis) {
			a.Problems = []model.Problem{testCauseProblem(model.ReasonRenderFailed, "lab/t/a"),
				testCauseProblem(model.ReasonBeforeOutdated, "1")}
		}},

		{name: "registered", after: func(a *model.Analysis) { a.Sources = append(a.Sources, testCauseAnalyzed(testCauseGit("lab/t/c"))) },
			want: []model.Cause{testCause(model.CauseRegistration, "lab/t/c", "", "")}},
		{name: "removed", after: func(a *model.Analysis) { a.Sources = a.Sources[:2] },
			want: []model.Cause{testCause(model.CauseRegistration, "lab/t/b", "", "")}},
		{name: "redefined path", after: func(a *model.Analysis) {
			testCauseRedefine(a, 1, func(s *model.Source) { s.Git.Path = "deploy" })
		},
			want: []model.Cause{testCause(model.CauseRegistration, "lab/t/a", "", "")}},
		{name: "redefined owner", after: func(a *model.Analysis) {
			testCauseRedefine(a, 1, func(s *model.Source) { s.Owner.Team = "other" })
		},
			want: []model.Cause{testCause(model.CauseRegistration, "lab/t/a", "", "")}},
		{name: "redefined helm parameter", before: func(a *model.Analysis) {
			testCauseRedefine(a, 1, func(s *model.Source) {
				s.Git.Render, s.Git.Helm = model.RenderHelm, &model.HelmSource{Parameters: []model.HelmParameter{{Name: "p", Value: "1"}}}
			})
		}, after: func(a *model.Analysis) {
			testCauseRedefine(a, 1, func(s *model.Source) {
				s.Git.Render, s.Git.Helm = model.RenderHelm, &model.HelmSource{Parameters: []model.HelmParameter{{Name: "p", Value: "2"}}}
			})
		}, want: []model.Cause{testCause(model.CauseRegistration, "lab/t/a", "", "")}},
		{name: "redefined vpc", after: func(a *model.Analysis) {
			testCauseRedefine(a, 0, func(s *model.Source) { s.AWS.VPCID = "vpc-2" })
		},
			want: []model.Cause{testCause(model.CauseRegistration, "aws/lab", "", "")}},
		{name: "kept tag keys", after: func(a *model.Analysis) { a.Sources[0].KeptTagKeys = []string{"team"} },
			want: []model.Cause{testCause(model.CauseSettings, "profile", "", "")}},
		{name: "kept tag keys and redefined", after: func(a *model.Analysis) {
			testCauseRedefine(a, 0, func(s *model.Source) { s.KeptTagKeys, s.AWS.Region = []string{"team"}, "eu-west-1" })
		}, want: []model.Cause{testCause(model.CauseRegistration, "aws/lab", "", ""),
			testCause(model.CauseSettings, "profile", "", "")}},
		{name: "kept tag keys and profile give one cause", after: func(a *model.Analysis) {
			a.Sources[0].KeptTagKeys, a.Profile.CNI = []string{"team"}, "calico"
		}, want: []model.Cause{testCause(model.CauseSettings, "profile", "", "")}},
		{name: "no sources before", before: func(a *model.Analysis) { a.Sources = nil },
			after: func(a *model.Analysis) { a.Sources[0].KeptTagKeys = []string{"team"}; a.Sources = a.Sources[:2] }},
		{name: "no sources after", before: func(a *model.Analysis) { a.Sources[0].KeptTagKeys = []string{"team"} },
			after: func(a *model.Analysis) { a.Sources = nil }},

		{name: "limits", after: func(a *model.Analysis) { a.Limits.Evaluations++ },
			want: []model.Cause{testCause(model.CauseSettings, "limits", "", "")}},
		{name: "admin profile", after: func(a *model.Analysis) { a.Profile.CNI = "calico" },
			want: []model.Cause{testCause(model.CauseSettings, "profile", "", "")}},
		{name: "admin profile list", after: func(a *model.Analysis) { a.Profile.PodCIDRs = nil },
			want: []model.Cause{testCause(model.CauseSettings, "profile", "", "")}},
		{name: "a field aws marks on both sides", before: func(a *model.Analysis) {
			a.Profile.Sources["podCIDRs"] = model.ProfileFromAWS
		}, after: func(a *model.Analysis) {
			a.Profile.Sources["podCIDRs"] = model.ProfileFromAWS
			a.Profile.PodCIDRs = []netip.Prefix{netip.MustParsePrefix("10.9.0.0/16")}
		}},
		{name: "a field aws marks before only", before: func(a *model.Analysis) {
			a.Profile.Sources["podCIDRs"] = model.ProfileFromAWS
		}, after: func(a *model.Analysis) { a.Profile.PodCIDRs = nil }},
		{name: "a field aws marks after only", after: func(a *model.Analysis) {
			a.Profile.Sources["cni"], a.Profile.CNI = model.ProfileFromAWS, "cilium"
		}},
		{name: "another field than the aws one", before: func(a *model.Analysis) {
			a.Profile.Sources["podCIDRs"] = model.ProfileFromAWS
		}, after: func(a *model.Analysis) {
			a.Profile.Sources["podCIDRs"], a.Profile.CNI = model.ProfileFromAWS, "calico"
		}, want: []model.Cause{testCause(model.CauseSettings, "profile", "", "")}},
		{name: "profile sources alone", after: func(a *model.Analysis) { a.Profile.Sources = nil }},
		// A failed record holds the admin profile with no sources map, a
		// successful analysis the merged one.
		{name: "failed record against a successful analysis", before: func(a *model.Analysis) {
			a.Profile.Sources["nodeGroups"] = model.ProfileFromAWS
			a.Profile.NodeGroups = []model.NodeGroup{{Name: "w"}}
		}, after: func(a *model.Analysis) {
			a.Status, a.Profile.Sources = model.AnalysisFailed, nil
		}},

		{name: "rules", after: func(a *model.Analysis) { a.RuleSetVersion = 12 },
			want: []model.Cause{testCause(model.CauseSettings, "rules", "7", "12")}},
		{name: "first rules", before: func(a *model.Analysis) { a.RuleSetVersion = 0 },
			want: []model.Cause{testCause(model.CauseSettings, "rules", "0", "7")}},

		{name: "schema version", after: func(a *model.Analysis) { a.SchemaVersion++ },
			want: []model.Cause{testCause(model.CauseVersion, "", "v1", "v1")}},
		{name: "algorithm version", after: func(a *model.Analysis) { a.AlgorithmVersion, a.ToolVersion = 5, "v2" },
			want: []model.Cause{testCause(model.CauseVersion, "", "v1", "v2")}},
		{name: "both versions are one cause", after: func(a *model.Analysis) {
			a.SchemaVersion, a.AlgorithmVersion, a.ToolVersion = 9, 9, "v2"
		}, want: []model.Cause{testCause(model.CauseVersion, "", "v1", "v2")}},

		{name: "everything, by kind then subject", after: func(a *model.Analysis) {
			a.AlgorithmVersion, a.ToolVersion, a.RuleSetVersion = 5, "v2", 8
			a.Limits.Rules++
			a.Profile.CNI = "calico"
			a.Inputs[2].Digest, a.Inputs[2].Revision = "d9", "r9"
			a.Inputs[1].Digest, a.Inputs[1].Revision = "d8", "r8"
			a.Problems = []model.Problem{testCauseProblem(model.ReasonSourceStale, "lab/t/b"),
				testCauseProblem(model.ReasonSourceStale, "aws/lab")}
			testCauseRedefine(a, 1, func(s *model.Source) { s.Git.Path = "x" })
			testCauseRedefine(a, 2, func(s *model.Source) { s.Git.Path = "x" })
		}, want: []model.Cause{
			testCause(model.CauseCommit, "lab/t/a", "r1", "r8"),
			testCause(model.CauseCommit, "lab/t/b", "r2", "r9"),
			testCause(model.CauseRegistration, "lab/t/a", "", ""),
			testCause(model.CauseRegistration, "lab/t/b", "", ""),
			testCause(model.CauseSettings, "limits", "", ""),
			testCause(model.CauseSettings, "profile", "", ""),
			testCause(model.CauseSettings, "rules", "7", "8"),
			testCause(model.CauseSource, "aws/lab", "", "source-stale"),
			testCause(model.CauseSource, "lab/t/b", "", "source-stale"),
			testCause(model.CauseVersion, "", "v1", "v2"),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, after := testCauseAnalysis(), testCauseAnalysis()
			if tc.before != nil {
				tc.before(&before)
			}
			if tc.after != nil {
				tc.after(&after)
			}
			testWantCauses(t, before, after, tc.want...)
			testWantCauses(t, testRoundTrip(t, before), after, tc.want...)
		})
	}
}

// A nil and an empty omitempty list are equal: a stored analysis is read back
// from JSON.
func TestCausesNilAgainstEmptyLists(t *testing.T) {
	full := testCauseAnalysis()
	full.Sources[0].KeptTagKeys = []string{}
	testCauseRedefine(&full, 1, func(s *model.Source) { s.Git.Helm = &model.HelmSource{} })
	full.Profile.ExcludeSNATCIDRs = []netip.Prefix{}
	full.Profile.NotInternet = []netip.Prefix{}
	full.Profile.NodeGroups = []model.NodeGroup{}
	full.Profile.PrivateNetworks = []model.NamedNetwork{}
	full.Profile.LinkLocalNetworks = []model.NamedNetwork{}
	full.Profile.NamespaceLabels = map[string]map[string]string{}
	full.Profile.KeptTagKeys = []string{}
	stored := testRoundTrip(t, full)
	if reflect.DeepEqual(stored.Profile, full.Profile) {
		t.Fatal("setup: the round trip changed no list")
	}
	testWantCauses(t, stored, full)
	testWantCauses(t, full, stored)
}

func TestCausesDoNotModifyTheResults(t *testing.T) {
	before, after := testCauseAnalysis(), testCauseAnalysis()
	before.Profile.Sources["podCIDRs"] = model.ProfileFromAWS
	after.Sources = slices.Clone(after.Sources)
	after.Limits.Rules++
	wantBefore, wantAfter := testRoundTrip(t, before), testRoundTrip(t, after)
	causes(before, after)
	if !reflect.DeepEqual(testRoundTrip(t, before), wantBefore) || !reflect.DeepEqual(testRoundTrip(t, after), wantAfter) {
		t.Error("causes modified an argument")
	}
}
