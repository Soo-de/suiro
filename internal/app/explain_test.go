package app

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// denied is the path of np-deny-all-ingress that the lab profile denies.
const testDeniedKey = "k8s:apps/Deployment/default/client → k8s:apps/Deployment/default/web : tcp/0-65535"

func testAnalysisOf(t *testing.T, file string) testutil.Listed {
	t.Helper()
	return testDecodeAnalysis(t, testRunCLI(t, "analyze", "--bundle", file, "--format", "json").stdout)
}

// classPairs is the number of class pairs of p, as model.Path derives them
// without an AWS layer.
func wantClassPairs(t *testing.T, a testutil.Listed, p model.Path) int {
	t.Helper()
	if p.Outcomes != "" {
		return len(p.Outcomes)
	}
	n := 1
	for _, key := range []model.EndpointKey{p.Key.Source, p.Key.Destination} {
		i := slices.IndexFunc(a.Endpoints, func(e model.Endpoint) bool { return e.Key == key })
		if i < 0 {
			t.Fatalf("endpoint %s is not listed", key)
		}
		n *= max(len(a.Endpoints[i].Classes), 1)
	}
	return n
}

// explainBoth explains p with both arrows and both formats and checks the
// detail against the path's summary.
func testExplainBoth(t *testing.T, file string, a testutil.Listed, p model.Path) {
	t.Helper()
	key := p.Key.String()
	ascii := strings.Replace(key, " → ", " -> ", 1)

	r := testRunCLI(t, "analyze", "--bundle", file, "--format", "json", "--explain", key)
	if r.code != ExitOK {
		t.Fatalf("%s: exit %d, stderr %q", key, r.code, r.stderr)
	}
	var d model.PathDetail
	testDecodeStrict(t, r.stdout, &d)
	if d.Key != p.Key || d.Verdict != p.Verdict || !slices.Equal(d.Reasons, p.Reasons) {
		t.Errorf("detail %s %s %v, summary %s %s %v", d.Key, d.Verdict, d.Reasons, p.Key, p.Verdict, p.Reasons)
	}
	if want := wantClassPairs(t, a, p); len(d.Classes) != want {
		t.Errorf("%s: %d class entries, want %d", key, len(d.Classes), want)
	}
	for _, c := range d.Classes {
		if c.Outcome == model.Block {
			t.Errorf("%s: a class pair is blocked in local mode", key)
		}
	}
	wantEncoding(t, r.stdout, d)
	if other := testRunCLI(t, "analyze", "--bundle", file, "--format", "json", "--explain", ascii); other.code != ExitOK || other.stdout != r.stdout {
		t.Errorf("%s with ->: exit %d, output %q, want %q", key, other.code, other.stdout, r.stdout)
	}

	table := testRunCLI(t, "analyze", "--bundle", file, "--explain", key)
	if table.code != ExitOK {
		t.Fatalf("%s: table exit %d, stderr %q", key, table.code, table.stderr)
	}
	if other := testRunCLI(t, "analyze", "--bundle", file, "--explain", ascii); other.code != ExitOK || other.stdout != table.stdout {
		t.Errorf("%s with ->: table differs:\n%s\nwant:\n%s", key, other.stdout, table.stdout)
	}
	wantExplainTable(t, table.stdout, d)
}

func wantExplainTable(t *testing.T, out string, d model.PathDetail) {
	t.Helper()
	got := testSections(t, out)
	want := 2
	if len(d.GateOrigins) > 0 {
		want = 3
	}
	if len(got) != want {
		t.Fatalf("%d sections, want %d with %d gate origins:\n%s", len(got), want, len(d.GateOrigins), out)
	}
	head := testSqueezeAll(got[0])
	if len(head) != 3 || head[0] != "path "+d.Key.String() || head[1] != "verdict "+string(d.Verdict) {
		t.Fatalf("header lines %q", head)
	}
	reasons, ok := strings.CutPrefix(head[2], "reasons ")
	listed := strings.FieldsFunc(reasons, func(r rune) bool { return r == ',' || r == ' ' })
	wanted := []string{"-"}
	if len(d.Reasons) > 0 {
		wanted = strings.Split(testJoinCodes(d.Reasons, ","), ",")
	}
	if !ok || !slices.Equal(listed, wanted) {
		t.Errorf("reasons line %q, want %v", head[2], wanted)
	}

	if h := testSqueeze(got[1][0]); h != "PAIR CHAIN STEP GATE OUTCOME REASON" {
		t.Errorf("steps header %q", h)
	}
	steps := 0
	for _, c := range d.Classes {
		steps += len(c.Gates)
	}
	if steps > 0 && len(got[1]) < 2 {
		t.Errorf("no step rows for %d steps:\n%s", steps, out)
	}
	rows := strings.Join(got[1][1:], "\n")
	for _, c := range d.Classes {
		for _, g := range c.Gates {
			if !strings.Contains(rows, string(g.Outcome)) || !strings.Contains(rows, string(g.Reason)) {
				t.Errorf("step rows lack outcome %q or reason %q:\n%s", g.Outcome, g.Reason, rows)
			}
		}
	}

	if want == 3 {
		if h := testSqueeze(got[2][0]); h != "GATE OBJECT ORIGIN" {
			t.Errorf("origins header %q", h)
		}
		origins := strings.Join(got[2][1:], "\n")
		for _, o := range d.GateOrigins {
			if !strings.Contains(origins, string(o.ID)) || !strings.Contains(origins, string(o.Object)) {
				t.Errorf("origin rows lack %s of %s:\n%s", o.ID, o.Object, origins)
			}
		}
	}
}

func TestExplainEveryPath(t *testing.T) {
	// np-invalid is partial: explaining one of its paths still succeeds.
	for _, name := range []string{"np-deny-all-ingress", "expectations", "np-invalid", "svc-mapping"} {
		t.Run(name, func(t *testing.T) {
			file := testWriteBundle(t, testScenario(t, name))
			a := testAnalysisOf(t, file)
			if len(a.Paths) == 0 {
				t.Fatal("no paths")
			}
			for _, p := range a.Paths {
				testExplainBoth(t, file, a, p)
			}
		})
	}
}

func TestExplainIgnoresTheProfile(t *testing.T) {
	plain := testScenario(t, "np-deny-all-ingress")
	full := testScenario(t, "np-deny-all-ingress")
	full.Profile = testutil.LabProfile()
	full.Rules = model.RuleSet{Version: 2, Forbidden: []model.Expectation{testForbiddenEverything()}}
	plainFile, fullFile := testWriteBundle(t, plain), testWriteBundle(t, full)
	for _, format := range []string{"table", "json"} {
		want := testRunCLI(t, "analyze", "--bundle", plainFile, "--format", format, "--explain", testDeniedKey)
		got := testRunCLI(t, "analyze", "--bundle", fullFile, "--format", format, "--explain", testDeniedKey)
		if want.code != ExitOK || got.code != ExitOK || got.stdout != want.stdout {
			t.Errorf("%s: exit %d and %d, output:\n%s\nwithout the profile:\n%s", format, want.code, got.code, got.stdout, want.stdout)
		}
		if !testHasLine(got.stderr, testIgnoredNotice) || strings.Contains(want.stderr, "local mode ignores") {
			t.Errorf("%s: stderr %q with the profile, %q without", format, got.stderr, want.stderr)
		}
	}
	r := testRunCLI(t, "analyze", "--bundle", fullFile, "--format", "json", "--explain", testDeniedKey)
	var d model.PathDetail
	testDecodeStrict(t, r.stdout, &d)
	if d.Verdict != model.Unknown || !slices.Contains(d.Reasons, model.ReasonPolicyEnforcementUnknown) {
		t.Errorf("verdict %s %v", d.Verdict, d.Reasons)
	}
}

func TestExplainRejectsOtherKeys(t *testing.T) {
	file := testWriteBundle(t, testScenario(t, "np-deny-all-ingress"))
	// Both keys are paths, so each case below is wrong in its own way only.
	a := testAnalysisOf(t, file)
	i := slices.IndexFunc(a.Paths, func(p model.Path) bool { return p.Key.Destination == "internet" })
	if i < 0 {
		t.Fatal("no path to the internet")
	}
	toInternet := a.Paths[i].Key.String()
	for _, key := range []string{testDeniedKey, toInternet} {
		if r := testRunCLI(t, "analyze", "--bundle", file, "--explain", key); r.code != ExitOK {
			t.Fatalf("%s: exit %d, stderr %q", key, r.code, r.stderr)
		}
	}
	const pair = "k8s:apps/Deployment/default/client → k8s:apps/Deployment/default/web"
	cases := map[string]string{
		"single port inside a path": pair + " : tcp/80",
		"sub-range":                 pair + " : tcp/1-65535",
		"shorter end":               pair + " : tcp/0-65534",
		"unknown endpoint":          "k8s:apps/Deployment/default/ghost → internet : tcp/443",
		"pair not computed":         "internet → external-private : tcp/443",
		"same endpoint":             "internet → internet : tcp/443",
		"words":                     "nonsense",
		"no ports":                  pair,
		"no destination":            "internet : tcp/443",
		"no arrow spaces":           "k8s:apps/Deployment/default/web->internet : tcp/443",
		"two ascii arrows":          "internet -> internet -> internet : tcp/443",
		"other protocol":            pair + " : sctp/0-65535",
		"range of one port":         "k8s:apps/Deployment/default/web → internet : tcp/443-443",
		"reversed range":            pair + " : tcp/65535-0",
		"port too large":            pair + " : tcp/65536",
		"trailing space":            toInternet + " ",
	}
	for name, key := range cases {
		for _, format := range []string{"table", "json"} {
			t.Run(name+"/"+format, func(t *testing.T) {
				wantNoResult(t, testRunCLI(t, "analyze", "--bundle", file, "--format", format, "--explain", key))
			})
		}
	}
}

func TestExplainOfAnEmptyKey(t *testing.T) {
	file := testWriteBundle(t, testScenario(t, "np-deny-all-ingress"))
	for _, format := range []string{"table", "json"} {
		for name, flag := range map[string][]string{
			"separate value": {"--explain", ""},
			"joined value":   {"--explain="},
		} {
			t.Run(name+"/"+format, func(t *testing.T) {
				args := append([]string{"analyze", "--bundle", file, "--format", format}, flag...)
				wantNoResult(t, testRunCLI(t, args...))
			})
		}
	}
}

func TestExplainTableOrigins(t *testing.T) {
	cases := map[string]func(o *model.Origin){
		"as read":      func(*model.Origin) {},
		"without line": func(o *model.Origin) { o.Line = 0 },
		"later line":   func(o *model.Origin) { o.Line = 4711 },
		"without file": func(o *model.Origin) { o.File, o.Line = "", 0 },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			b := testScenario(t, "np-deny-all-ingress")
			for i := range b.Snapshots {
				s := &b.Snapshots[i]
				for j := range s.Objects {
					change(&s.Objects[j].Origin)
				}
				s.Digest = testDigestOf(t, *s)
			}
			file := testWriteBundle(t, b)
			asJSON := testRunCLI(t, "analyze", "--bundle", file, "--format", "json", "--explain", testDeniedKey)
			table := testRunCLI(t, "analyze", "--bundle", file, "--explain", testDeniedKey)
			if asJSON.code != ExitOK || table.code != ExitOK {
				t.Fatalf("exit %d and %d, stderr %q and %q", asJSON.code, table.code, asJSON.stderr, table.stderr)
			}
			var d model.PathDetail
			testDecodeStrict(t, asJSON.stdout, &d)
			if len(d.GateOrigins) == 0 {
				t.Fatal("no gate origins")
			}
			got := testSections(t, table.stdout)
			if len(got) != 3 || len(got[2]) != len(d.GateOrigins)+1 {
				t.Fatalf("want an origins section of %d rows:\n%s", len(d.GateOrigins), table.stdout)
			}
			column := strings.Index(got[2][0], "ORIGIN")
			if column < 0 {
				t.Fatalf("origins header %q", got[2][0])
			}
			column = utf8.RuneCountInString(got[2][0][:column])
			cells := make(map[string]string)
			for _, row := range got[2][1:] {
				r := []rune(row)
				if len(r) <= column {
					t.Fatalf("row %q has no ORIGIN cell", row)
				}
				cells[testSqueeze(string(r[:column]))] = strings.TrimSpace(string(r[column:]))
			}
			for _, o := range d.GateOrigins {
				want := "-"
				if o.Origin.File != "" {
					want = o.Origin.File
					if o.Origin.Line > 0 {
						want += ":" + strconv.Itoa(o.Origin.Line)
					}
				}
				key := testSqueeze(string(o.ID) + " " + string(o.Object))
				if cell, ok := cells[key]; !ok || cell != want {
					t.Errorf("origin of %q reads %q, want %q:\n%s", key, cell, want, table.stdout)
				}
			}
			// The cases above only mean something if the origins carry the change.
			first := d.GateOrigins[0].Origin
			switch name {
			case "as read", "later line":
				if first.File == "" || first.Line <= 0 {
					t.Errorf("origin %+v lacks a file or line", first)
				}
			case "without line":
				if first.File == "" || first.Line != 0 {
					t.Errorf("origin %+v, want a file only", first)
				}
			case "without file":
				if first.File != "" {
					t.Errorf("origin %+v, want no file", first)
				}
			}
		})
	}
}

func TestExplainOfAnUnusableBundle(t *testing.T) {
	b := testScenario(t, "np-deny-all-ingress")
	b.SchemaVersion++
	wantNoResult(t, testRunCLI(t, "analyze", "--bundle", testWriteBundle(t, b), "--explain", testDeniedKey))
	wantNoResult(t, testRunCLI(t, "analyze", "--bundle", testWriteFile(t, []byte("{")), "--explain", testDeniedKey))
	wantNoResult(t, testRunCLI(t, "analyze", "--explain", testDeniedKey))
}
