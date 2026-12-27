package app

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/conformance"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
	"github.com/Soo-de/suiro/internal/version"
)

const testIgnoredNotice = "suiro: local mode ignores the bundle's cluster profile, rule set and before side"

var wantLimits = model.Limits{
	Endpoints:           1 << 20,
	Rules:               1 << 20,
	PrefixesPerEndpoint: 1 << 20,
	PortRangesPerPair:   1 << 20,
	Evaluations:         1 << 30,
}

// scenarioBundles builds every conformance scenario's bundle with no profile,
// by name.
func testScenarioBundles(t *testing.T) (names []string, bundles map[string]model.Bundle) {
	t.Helper()
	bundles = make(map[string]model.Bundle)
	for _, s := range conformance.Load(t, "k8s") {
		b := testutil.NewBundle("lab")
		for _, src := range s.Sources {
			if src.Kind == model.SourceCluster {
				b.Cluster(src.Snapshot)
			} else {
				b.Git(src.Snapshot, src.Namespace)
			}
		}
		names = append(names, s.Name)
		bundles[s.Name] = b.Build(t)
	}
	return names, bundles
}

func testScenario(t *testing.T, name string) model.Bundle {
	t.Helper()
	_, bundles := testScenarioBundles(t)
	b, ok := bundles[name]
	if !ok {
		t.Fatalf("no scenario %s", name)
	}
	return b
}

func testForbiddenEverything() model.Expectation {
	return model.Expectation{
		ID: "test.everything", Kind: model.ExpectForbidden, Name: "everything",
		Sources: model.EndpointSelector{All: true}, Destinations: model.EndpointSelector{All: true},
		Ports: []model.PortRange{{Protocol: model.ProtocolTCP, From: 0, To: 65535}},
		Mode:  model.ModeBlock,
	}
}

// ignoredContent is every kind of content local mode drops, one per case and
// all together.
func testIgnoredContent(t *testing.T) map[string]func(b *model.Bundle) {
	hygiene := model.HygieneRule{ID: "test.np", Name: "np", Check: model.CheckNamespaceWithoutPolicy}
	before := testutil.Listed{Analysis: model.Analysis{
		ID: 7, Kind: model.AnalysisBaseline, Environment: "lab", Status: model.AnalysisDone,
		SchemaVersion: model.SchemaVersion, AlgorithmVersion: model.AlgorithmVersion,
		Inputs: []model.SnapshotRef{}, Endpoints: []model.Endpoint{},
		Unexamined: []model.Unexamined{},
	}, Paths: []model.Path{}}.ToModel(t)
	cases := map[string]func(b *model.Bundle){
		"lab profile": func(b *model.Bundle) { b.Profile = testutil.LabProfile() },
		"profile with only a CNI": func(b *model.Bundle) {
			b.Profile = model.ClusterProfile{CNI: "calico"}
		},
		"profile with only pod CIDRs": func(b *model.Bundle) {
			b.Profile = model.ClusterProfile{PodCIDRs: []netip.Prefix{netip.MustParsePrefix("10.244.0.0/16")}}
		},
		"rule set version": func(b *model.Bundle) { b.Rules = model.RuleSet{Version: 4} },
		"forbidden rule": func(b *model.Bundle) {
			b.Rules = model.RuleSet{Forbidden: []model.Expectation{testForbiddenEverything()}}
		},
		"hygiene rule": func(b *model.Bundle) { b.Rules = model.RuleSet{Hygiene: []model.HygieneRule{hygiene}} },
		"before side":  func(b *model.Bundle) { b.Before = &before },
		"pull request with a before side": func(b *model.Bundle) {
			pr := testPullRequest
			b.Kind, b.PullRequest, b.Before = model.AnalysisPullRequest, &pr, &before
		},
	}
	cases["everything"] = func(b *model.Bundle) {
		b.Profile = testutil.LabProfile()
		b.Rules = model.RuleSet{
			Version: 4, Forbidden: []model.Expectation{testForbiddenEverything()}, Hygiene: []model.HygieneRule{hygiene},
		}
		b.Before = &before
	}
	return cases
}

func TestLocalModeIgnoresProfileRulesAndBefore(t *testing.T) {
	for _, name := range []string{"np-deny-all-ingress", "expectations", "np-invalid"} {
		for content, add := range testIgnoredContent(t) {
			t.Run(name+"/"+content, func(t *testing.T) {
				plain := testScenario(t, name)
				full := testScenario(t, name)
				add(&full)
				// The kind and pull request stay part of the result.
				plain.Kind, plain.PullRequest = full.Kind, full.PullRequest
				plainFile, fullFile := testWriteBundle(t, plain), testWriteBundle(t, full)
				for _, format := range []string{"table", "json"} {
					want := testRunCLI(t, "analyze", "--bundle", plainFile, "--format", format)
					got := testRunCLI(t, "analyze", "--bundle", fullFile, "--format", format)
					if want.code != ExitOK && want.code != ExitPartial {
						t.Fatalf("%s: exit %d, stderr %q", format, want.code, want.stderr)
					}
					if got.code != want.code {
						t.Errorf("%s: exit %d with the content, %d without; stderr %q", format, got.code, want.code, got.stderr)
					}
					if got.stdout != want.stdout {
						t.Errorf("%s: stdout differs:\n%s\nwithout:\n%s", format, got.stdout, want.stdout)
					}
					if !testHasLine(got.stderr, testIgnoredNotice) {
						t.Errorf("%s: stderr %q lacks the notice", format, got.stderr)
					}
					if strings.Contains(want.stderr, "local mode ignores") {
						t.Errorf("%s: a bundle with nothing to ignore prints the notice: %q", format, want.stderr)
					}
					if format != "json" {
						continue
					}
					a := testDecodeAnalysis(t, got.stdout)
					if a.RuleSetVersion != 0 || a.Base != 0 || len(a.Changes) != 0 {
						t.Errorf("ruleSetVersion %d, base %d, %d changes, want none", a.RuleSetVersion, a.Base, len(a.Changes))
					}
					for _, f := range a.Findings {
						if f.Kind == model.FindingForbidden || f.Kind == model.FindingHygiene || f.Rule == "test.everything" || f.Rule == "test.np" {
							t.Errorf("finding %+v of an ignored rule", f)
						}
					}
				}
			})
		}
	}
}

func TestNoticeComesBeforeCoreRefusesTheBundle(t *testing.T) {
	cases := map[string]func(t *testing.T) model.Bundle{
		"schema version": func(t *testing.T) model.Bundle {
			b := testValidBundle(t)
			b.SchemaVersion++
			return b
		},
		"algorithm version": func(t *testing.T) model.Bundle {
			b := testValidBundle(t)
			b.AlgorithmVersion++
			return b
		},
		"aws source": func(t *testing.T) model.Bundle {
			aws := testutil.Snapshot(t, model.ReadKey{Source: "aws/lab"}, "aws", "")
			return testValidBuilder(t).AWS(aws).Build(t)
		},
	}
	for name, build := range cases {
		for _, format := range []string{"table", "json"} {
			t.Run(name+"/"+format, func(t *testing.T) {
				b := build(t)
				plain := testRunCLI(t, "analyze", "--bundle", testWriteBundle(t, b), "--format", format)
				wantNoResult(t, plain)
				if strings.Contains(plain.stderr, "local mode ignores") {
					t.Errorf("a bundle with nothing to ignore prints the notice: %q", plain.stderr)
				}
				b.Profile = testutil.LabProfile()
				r := testRunCLI(t, "analyze", "--bundle", testWriteBundle(t, b), "--format", format)
				wantNoResult(t, r)
				if !testHasLine(r.stderr, testIgnoredNotice) {
					t.Errorf("stderr %q lacks the notice", r.stderr)
				}
			})
		}
	}
}

func TestJSONOutput(t *testing.T) {
	old := version.Version
	version.Version = "v9.8.7-test"
	t.Cleanup(func() { version.Version = old })

	names, bundles := testScenarioBundles(t)
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			b := bundles[name]
			zeroed := b
			b.Profile = testutil.LabProfile()
			b.Rules = model.RuleSet{Version: 3, Forbidden: []model.Expectation{testForbiddenEverything()}}
			b.ToolVersion = "from-the-file"
			b.Fingerprint = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
			want, err := model.ComputeFingerprint(zeroed, wantLimits)
			if err != nil {
				t.Fatal(err)
			}
			r := testRunCLI(t, "analyze", "--bundle", testWriteBundle(t, b), "--format", "json")
			if r.code != ExitOK && r.code != ExitPartial {
				t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
			}
			a := testDecodeAnalysis(t, r.stdout)
			if a.ToolVersion != "v9.8.7-test" {
				t.Errorf("toolVersion %q", a.ToolVersion)
			}
			if a.Fingerprint != want {
				t.Errorf("fingerprint %s, want %s", a.Fingerprint, want)
			}
			if a.Limits != wantLimits {
				t.Errorf("limits %+v", a.Limits)
			}
			var raw map[string]json.RawMessage
			testDecodeStrict(t, r.stdout, &raw)
			if got := string(raw["profile"]); got != "{}" {
				t.Errorf("profile %s, want {}", got)
			}
			wantEncoding(t, r.stdout, a)
		})
	}
}

// checkEncoding checks that stdout is v indented two spaces, HTML not
// escaped, followed by a newline.
func wantEncoding(t *testing.T, stdout string, v any) {
	t.Helper()
	var want bytes.Buffer
	e := json.NewEncoder(&want)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	if err := e.Encode(v); err != nil {
		t.Fatal(err)
	}
	if stdout != want.String() {
		t.Errorf("output is not the indented encoding:\n%s\nwant:\n%s", stdout, want.String())
	}
}

func TestJSONDoesNotEscapeHTML(t *testing.T) {
	b := testValidBundle(t)
	b.Problems = []model.Problem{{Reason: model.ReasonSourceStale, Subject: "shop/front", Message: "<old> & stale"}}
	r := testRunCLI(t, "analyze", "--bundle", testWriteBundle(t, b), "--format", "json")
	if r.code != ExitOK {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	if !strings.Contains(r.stdout, `"<old> & stale"`) {
		t.Errorf("message is missing or escaped: %s", r.stdout)
	}
}

func TestOutputIsDeterministic(t *testing.T) {
	names, bundles := testScenarioBundles(t)
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			file := testWriteBundle(t, bundles[name])
			for _, format := range []string{"table", "json"} {
				first := testRunCLI(t, "analyze", "--bundle", file, "--format", format)
				if first.stdout == "" {
					t.Fatalf("%s: no output, exit %d, stderr %q", format, first.code, first.stderr)
				}
				for range 4 {
					next := testRunCLI(t, "analyze", "--bundle", file, "--format", format)
					if next.stdout != first.stdout || next.code != first.code {
						t.Fatalf("%s: runs differ:\n%s\nand:\n%s", format, first.stdout, next.stdout)
					}
				}
			}
		})
	}
}

func TestTableIsTheDefaultFormat(t *testing.T) {
	file := testWriteBundle(t, testScenario(t, "expectations"))
	def := testRunCLI(t, "analyze", "--bundle", file)
	table := testRunCLI(t, "analyze", "--bundle="+file, "--format=table")
	asJSON := testRunCLI(t, "analyze", "--bundle", file, "--format=json")
	if def.code != ExitOK || def.stdout != table.stdout || !strings.HasPrefix(def.stdout, "status") {
		t.Errorf("exit %d, default output:\n%s\ntable output:\n%s", def.code, def.stdout, table.stdout)
	}
	if !strings.HasPrefix(asJSON.stdout, "{\n") {
		t.Errorf("--format=json: %q", asJSON.stdout)
	}
	if got := testDecodeAnalysis(t, asJSON.stdout); got.Status != model.AnalysisDone {
		t.Errorf("status %q, want done", got.Status)
	}
}
