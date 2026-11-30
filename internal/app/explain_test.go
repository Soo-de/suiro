package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// denied is the path of np-deny-all-ingress that the lab profile denies.
const denied = "k8s:apps/Deployment/default/client → k8s:apps/Deployment/default/web : tcp/0-65535"

func analysisOf(t *testing.T, file string) model.Analysis {
	t.Helper()
	return decodeAnalysis(t, runCLI(t, "analyze", "--bundle", file, "--format", "json").stdout)
}

// classPairs is the number of class pairs of p, as model.Path derives them
// without an AWS layer.
func classPairs(t *testing.T, a model.Analysis, p model.Path) int {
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
func explainBoth(t *testing.T, file string, a model.Analysis, p model.Path) {
	t.Helper()
	key := p.Key.String()
	ascii := strings.Replace(key, " → ", " -> ", 1)

	r := runCLI(t, "analyze", "--bundle", file, "--format", "json", "--explain", key)
	if r.code != ExitOK {
		t.Fatalf("%s: exit %d, stderr %q", key, r.code, r.stderr)
	}
	var d model.PathDetail
	decodeStrict(t, r.stdout, &d)
	if d.Key != p.Key || d.Verdict != p.Verdict || !slices.Equal(d.Reasons, p.Reasons) {
		t.Errorf("detail %s %s %v, summary %s %s %v", d.Key, d.Verdict, d.Reasons, p.Key, p.Verdict, p.Reasons)
	}
	if want := classPairs(t, a, p); len(d.Classes) != want {
		t.Errorf("%s: %d class entries, want %d", key, len(d.Classes), want)
	}
	for _, c := range d.Classes {
		if c.Outcome == model.Block {
			t.Errorf("%s: a class pair is blocked in local mode", key)
		}
	}
	checkEncoding(t, r.stdout, d)
	if other := runCLI(t, "analyze", "--bundle", file, "--format", "json", "--explain", ascii); other.code != ExitOK || other.stdout != r.stdout {
		t.Errorf("%s with ->: exit %d, output %q, want %q", key, other.code, other.stdout, r.stdout)
	}

	table := runCLI(t, "analyze", "--bundle", file, "--explain", key)
	if table.code != ExitOK {
		t.Fatalf("%s: table exit %d, stderr %q", key, table.code, table.stderr)
	}
	if other := runCLI(t, "analyze", "--bundle", file, "--explain", ascii); other.code != ExitOK || other.stdout != table.stdout {
		t.Errorf("%s with ->: table differs:\n%s\nwant:\n%s", key, other.stdout, table.stdout)
	}
	checkExplainTable(t, table.stdout, d)
}

func checkExplainTable(t *testing.T, out string, d model.PathDetail) {
	t.Helper()
	got := sections(t, out)
	want := 2
	if len(d.GateOrigins) > 0 {
		want = 3
	}
	if len(got) != want {
		t.Fatalf("%d sections, want %d with %d gate origins:\n%s", len(got), want, len(d.GateOrigins), out)
	}
	head := squeezeAll(got[0])
	if len(head) != 3 || head[0] != "path "+d.Key.String() || head[1] != "verdict "+string(d.Verdict) {
		t.Fatalf("header lines %q", head)
	}
	reasons, ok := strings.CutPrefix(head[2], "reasons ")
	listed := strings.FieldsFunc(reasons, func(r rune) bool { return r == ',' || r == ' ' })
	wanted := []string{"-"}
	if len(d.Reasons) > 0 {
		wanted = strings.Split(joinCodes(d.Reasons, ","), ",")
	}
	if !ok || !slices.Equal(listed, wanted) {
		t.Errorf("reasons line %q, want %v", head[2], wanted)
	}

	if h := squeeze(got[1][0]); h != "PAIR CHAIN STEP GATE OUTCOME REASON" {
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
		if h := squeeze(got[2][0]); h != "GATE OBJECT ORIGIN" {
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
			file := writeBundle(t, scenario(t, name))
			a := analysisOf(t, file)
			if len(a.Paths) == 0 {
				t.Fatal("no paths")
			}
			for _, p := range a.Paths {
				explainBoth(t, file, a, p)
			}
		})
	}
}

func TestExplainIgnoresTheProfile(t *testing.T) {
	plain := scenario(t, "np-deny-all-ingress")
	full := scenario(t, "np-deny-all-ingress")
	full.Profile = testutil.LabProfile()
	full.Rules = model.RuleSet{Version: 2, Forbidden: []model.Expectation{forbiddenEverything()}}
	plainFile, fullFile := writeBundle(t, plain), writeBundle(t, full)
	for _, format := range []string{"table", "json"} {
		want := runCLI(t, "analyze", "--bundle", plainFile, "--format", format, "--explain", denied)
		got := runCLI(t, "analyze", "--bundle", fullFile, "--format", format, "--explain", denied)
		if want.code != ExitOK || got.code != ExitOK || got.stdout != want.stdout {
			t.Errorf("%s: exit %d and %d, output:\n%s\nwithout the profile:\n%s", format, want.code, got.code, got.stdout, want.stdout)
		}
		if !hasLine(got.stderr, ignoredNotice) || strings.Contains(want.stderr, "local mode ignores") {
			t.Errorf("%s: stderr %q with the profile, %q without", format, got.stderr, want.stderr)
		}
	}
	r := runCLI(t, "analyze", "--bundle", fullFile, "--format", "json", "--explain", denied)
	var d model.PathDetail
	decodeStrict(t, r.stdout, &d)
	if d.Verdict != model.Unknown || !slices.Contains(d.Reasons, model.ReasonPolicyEnforcementUnknown) {
		t.Errorf("verdict %s %v", d.Verdict, d.Reasons)
	}
}

func TestExplainRejectsOtherKeys(t *testing.T) {
	file := writeBundle(t, scenario(t, "np-deny-all-ingress"))
	// Both keys are paths, so each case below is wrong in its own way only.
	a := analysisOf(t, file)
	i := slices.IndexFunc(a.Paths, func(p model.Path) bool { return p.Key.Destination == "internet" })
	if i < 0 {
		t.Fatal("no path to the internet")
	}
	toInternet := a.Paths[i].Key.String()
	for _, key := range []string{denied, toInternet} {
		if r := runCLI(t, "analyze", "--bundle", file, "--explain", key); r.code != ExitOK {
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
				wantNoResult(t, runCLI(t, "analyze", "--bundle", file, "--format", format, "--explain", key))
			})
		}
	}
}

func TestExplainOfAnUnusableBundle(t *testing.T) {
	b := scenario(t, "np-deny-all-ingress")
	b.SchemaVersion++
	wantNoResult(t, runCLI(t, "analyze", "--bundle", writeBundle(t, b), "--explain", denied))
	wantNoResult(t, runCLI(t, "analyze", "--bundle", writeFile(t, []byte("{")), "--explain", denied))
	wantNoResult(t, runCLI(t, "analyze", "--explain", denied))
}
