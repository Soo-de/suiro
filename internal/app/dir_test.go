package app

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// Sources: the A1-8a contract (local folder mode). The equivalent bundle of
// a folder is built by hand: the sources the registrations folder derives and
// testutil.Snapshot of each source's files.

const testDirRepo = "https://github.com/acme/shop"

const wantDirAnalyzeHelp = `Usage: suiro analyze --bundle <file> [--profile <file>] [--format table|json]
                     [--explain <path key>]
       suiro analyze --dir <folder> --registrations <folder>
                     [--environment <name>] [--profile <file>] [--format table|json]
                     [--explain <path key>]

Analyzes a bundle file (the JSON of one model.Bundle), or the applications
of a registrations folder, read from a working tree, in process with the
Kubernetes adapters and prints the analysis. Local mode is a test and output
tool; asking the server is the real path. From a source checkout, "make
bundles" writes one bundle per conformance scenario into bin/bundles/.

With --dir the folder is read as one repository's working tree, files git
would ignore included, and every application the registrations folder lists
for the environment is rendered from it at its path, as git-collector
renders it from git. Every file of the registrations folder must load and
be in force, and the applications must be on one repository. Sources of
kind aws are not read, nor, with --dir, the cluster source.

Local mode knows no rule set or before side and ignores those a bundle
carries: no forbidden or hygiene rule is checked and every finding is new.
It knows a cluster profile only from --profile, which replaces any profile
a bundle carries, and with --dir from the environment's registration, which
is used instead of --profile; without one a NetworkPolicy step that would
block is undetermined (policy-enforcement-unknown), so no path is denied.

Flags:
  --bundle <file>         bundle to analyze
  --dir <folder>          folder to read instead of a bundle
  --registrations <folder>
                          registrations folder: one YAML file per environment
                          and per application (with --dir)
  --environment <name>    environment to analyze (with --dir; required when
                          the folder declares more than one)
  --profile <file>        cluster profile: YAML with the fields of the
                          server's cluster profile, as the Helm values hold it
  --format table|json     output format (default table)
  --explain <path key>    print one path's chains instead of the analysis:
                          "<source> → <destination> : <protocol>/<ports>" from a
                          row of the paths table ("->" is accepted for "→")

Exit codes:
  0  the analysis is done and no finding stops a pull request
  1  a new finding of a block-mode rule is violated or unverifiable
  2  usage error, or no result: the input cannot be read, is invalid or
     cannot be analyzed
  3  the analysis is partial: some input was unusable, so it is not clean
`

// testDirFolder writes files, by slash-separated path, into a new folder.
func testDirFolder(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for p, content := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

type testDirApp struct {
	team, name, env, repo, path, render, namespace string
}

// testDirRegistrations writes a registrations folder into a new temporary
// folder and returns it; environments are YAML flow mappings, such as
// "{name: lab}".
func testDirRegistrations(t *testing.T, environments []string, apps ...testDirApp) string {
	t.Helper()
	dir := t.TempDir()
	testutil.WriteRegistrations(t, dir, testDirRegistrationsText(environments, apps...))
	return dir
}

func testDirRegistrationsText(environments []string, apps ...testDirApp) string {
	var b strings.Builder
	b.WriteString("apiVersion: suiro/v1\nkind: Registrations\nenvironments:\n")
	for _, e := range environments {
		fmt.Fprintf(&b, "  - %s\n", e)
	}
	if len(apps) == 0 {
		b.WriteString("applications: []\n")
		return b.String()
	}
	b.WriteString("applications:\n")
	for _, a := range apps {
		repo, render, env := a.repo, a.render, a.env
		if repo == "" {
			repo = testDirRepo
		}
		if render == "" {
			render = "plain"
		}
		if env == "" {
			env = "lab"
		}
		fmt.Fprintf(&b, "  - name: %q\n    team: %q\n    environment: %q\n", a.name, a.team, env)
		fmt.Fprintf(&b, "    source: {repoURL: %q, path: %q, targetRevision: main, render: %s}\n", repo, a.path, render)
		fmt.Fprintf(&b, "    destination: {namespace: %q}\n", a.namespace)
	}
	return b.String()
}

var testDirLab = []string{"{name: lab}"}

// testDirTwoApps is the folder of two plain applications, its registrations
// folder and the equivalent bundle.
func testDirTwoApps(t *testing.T) (folder, registrations string, b model.Bundle) {
	t.Helper()
	folder = testDirFolder(t, map[string]string{
		"api/api.yaml":     testAPIManifests,
		"front/front.yaml": testFrontManifests,
	})
	registrations = testDirRegistrations(t, testDirLab,
		testDirApp{team: "payments", name: "api", path: "api/", namespace: "payments"},
		testDirApp{team: "shop", name: "front", path: "front/", namespace: "shop"})
	b = testutil.NewBundle("lab").
		Git(testutil.Snapshot(t, model.ReadKey{Source: "lab/payments/api"}, "api/api.yaml", testAPIManifests), "payments").
		Git(testutil.Snapshot(t, model.ReadKey{Source: "lab/shop/front"}, "front/front.yaml", testFrontManifests), "shop").
		Build(t)
	for i, path := range []string{"api", "front"} {
		b.Sources[i].Git.RepoURL = testDirRepo
		b.Sources[i].Git.Path = path
		b.Sources[i].Owner = []model.Owner{{Team: "payments", Application: "api"}, {Team: "shop", Application: "front"}}[i]
	}
	return folder, registrations, b
}

func testDirRun(t *testing.T, folder, registrations string, more ...string) testCLIResult {
	t.Helper()
	return testRunCLI(t, append([]string{"analyze", "--dir", folder, "--registrations", registrations}, more...)...)
}

// testDirAnalysis runs a folder as JSON and wants the exit code.
func testDirAnalysis(t *testing.T, code int, folder, registrations string, more ...string) (testutil.Listed, testCLIResult) {
	t.Helper()
	r := testDirRun(t, folder, registrations, append(more, "--format", "json")...)
	if r.code != code || r.stdout == "" {
		t.Fatalf("exit %d, want %d; stderr %q", r.code, code, r.stderr)
	}
	return testDecodeAnalysis(t, r.stdout), r
}

func testDirEndpoints(a testutil.Listed) []model.EndpointKey {
	var out []model.EndpointKey
	for _, e := range a.Endpoints {
		if strings.HasPrefix(string(e.Key), "k8s:") {
			out = append(out, e.Key)
		}
	}
	slices.Sort(out)
	return out
}

func testDirInputs(a testutil.Listed) []model.SourceID {
	var out []model.SourceID
	for _, in := range a.Inputs {
		out = append(out, in.Key.Source)
	}
	slices.Sort(out)
	return out
}

func TestDirPrintsWhatTheEquivalentBundlePrints(t *testing.T) {
	folder, registrations, b := testDirTwoApps(t)
	bundle := testWriteBundle(t, b)
	for _, format := range []string{"json", "table"} {
		t.Run(format, func(t *testing.T) {
			want := testRunCLI(t, "analyze", "--bundle", bundle, "--format", format)
			if want.code != ExitOK || want.stdout == "" {
				t.Fatalf("--bundle: exit %d, stderr %q", want.code, want.stderr)
			}
			got := testDirRun(t, folder, registrations, "--format", format)
			if got.code != want.code {
				t.Errorf("exit %d, want %d; stderr %q", got.code, want.code, got.stderr)
			}
			if got.stdout != want.stdout {
				t.Errorf("stdout:\n%s\nwant, as with --bundle:\n%s", got.stdout, want.stdout)
			}
			if strings.Contains(got.stderr, "does not read") {
				t.Errorf("a notice with nothing left unread: %q", got.stderr)
			}
		})
	}
	t.Run("default format and a named environment", func(t *testing.T) {
		want := testRunCLI(t, "analyze", "--bundle", bundle)
		got := testDirRun(t, folder, registrations, "--environment", "lab")
		if got.code != want.code || got.stdout != want.stdout || got.stdout == "" {
			t.Errorf("exit %d, stderr %q, stdout:\n%s\nwant:\n%s", got.code, got.stderr, got.stdout, want.stdout)
		}
	})
}

func TestDirExplain(t *testing.T) {
	folder, registrations, b := testDirTwoApps(t)
	a, _ := testDirAnalysis(t, ExitOK, folder, registrations)
	const source, destination = "k8s:apps/Deployment/payments/api", "k8s:apps/Deployment/shop/front"
	i := slices.IndexFunc(a.Paths, func(p model.Path) bool {
		return p.Key.Source == source && p.Key.Destination == destination
	})
	if i < 0 {
		t.Fatalf("no path %s → %s", source, destination)
	}
	key := a.Paths[i].Key.String()
	bundle := testWriteBundle(t, b)
	for _, format := range []string{"table", "json"} {
		t.Run(format, func(t *testing.T) {
			want := testRunCLI(t, "analyze", "--bundle", bundle, "--format", format, "--explain", key)
			got := testDirRun(t, folder, registrations, "--format", format, "--explain", key)
			if got.code != ExitOK || got.stdout == "" {
				t.Fatalf("exit %d, stderr %q", got.code, got.stderr)
			}
			if got.stdout != want.stdout {
				t.Errorf("stdout:\n%s\nwant, as with --bundle:\n%s", got.stdout, want.stdout)
			}
		})
	}
}

const testDirDeployment = `apiVersion: apps/v1
kind: Deployment
metadata: {name: %s, namespace: %s}
spec: {template: {metadata: {labels: {app: %s}}, spec: {containers: [{name: app}]}}}
`

func testDirDeploymentOf(namespace, name string) string {
	return fmt.Sprintf(testDirDeployment, name, namespace, name)
}

func TestDirReadsOnlyTheNamedEnvironment(t *testing.T) {
	folder := testDirFolder(t, map[string]string{
		"prod/a.yaml": testDirDeploymentOf("prod", "live"),
		"test/a.yaml": testDirDeploymentOf("test", "trial"),
	})
	// The environments' applications are on different repositories, which
	// matters only within one environment.
	registrations := testDirRegistrations(t, []string{"{name: prod}", "{name: test}"},
		testDirApp{team: "t", name: "live", env: "prod", path: "prod", namespace: "prod"},
		testDirApp{team: "t", name: "trial", env: "test", path: "test", namespace: "test", repo: "https://github.com/acme/other"})
	for env, want := range map[string]struct {
		source   model.SourceID
		endpoint model.EndpointKey
	}{
		"prod": {"prod/t/live", "k8s:apps/Deployment/prod/live"},
		"test": {"test/t/trial", "k8s:apps/Deployment/test/trial"},
	} {
		t.Run(env, func(t *testing.T) {
			a, _ := testDirAnalysis(t, ExitOK, folder, registrations, "--environment", env)
			if a.Environment != env {
				t.Errorf("environment %q, want %q", a.Environment, env)
			}
			if got := testDirInputs(a); !slices.Equal(got, []model.SourceID{want.source}) {
				t.Errorf("inputs %v, want %s", got, want.source)
			}
			if got := testDirEndpoints(a); !slices.Equal(got, []model.EndpointKey{want.endpoint}) {
				t.Errorf("endpoints %v, want %s", got, want.endpoint)
			}
		})
	}
}

func TestDirOneRepositoryInDifferentSpellings(t *testing.T) {
	folder := testDirFolder(t, map[string]string{
		"a/a.yaml": testDirDeploymentOf("one", "a"),
		"b/b.yaml": testDirDeploymentOf("two", "b"),
	})
	registrations := testDirRegistrations(t, testDirLab,
		testDirApp{team: "t", name: "a", path: "a", namespace: "one", repo: "https://github.com/acme/shop"},
		testDirApp{team: "t", name: "b", path: "b", namespace: "two", repo: "https://GitHub.com/Acme/Shop.git"})
	a, _ := testDirAnalysis(t, ExitOK, folder, registrations)
	if got := testDirInputs(a); !slices.Equal(got, []model.SourceID{"lab/t/a", "lab/t/b"}) {
		t.Errorf("inputs %v", got)
	}
}

func TestDirHelmAndKustomize(t *testing.T) {
	folder := testDirFolder(t, map[string]string{
		"chart/Chart.yaml": "apiVersion: v2\nname: web\nversion: 0.1.0\n",
		"chart/templates/deployment.yaml": `apiVersion: apps/v1
kind: Deployment
metadata:
  name: {{ .Release.Name }}
spec: {template: {metadata: {labels: {app: web}}, spec: {containers: [{name: app}]}}}
`,
		"base/kustomization.yaml": "resources:\n  - deployment.yaml\n",
		"base/deployment.yaml": `apiVersion: apps/v1
kind: Deployment
metadata: {name: worker}
spec: {template: {metadata: {labels: {app: worker}}, spec: {containers: [{name: app}]}}}
`,
		"overlay/kustomization.yaml": "resources:\n  - ../base\nnamePrefix: prod-\n",
	})
	registrations := testDirRegistrations(t, testDirLab,
		testDirApp{team: "t", name: "web", path: "chart", render: "helm", namespace: "front"},
		testDirApp{team: "t", name: "jobs", path: "overlay", render: "kustomize", namespace: "back"})
	a, _ := testDirAnalysis(t, ExitOK, folder, registrations)
	want := []model.EndpointKey{"k8s:apps/Deployment/back/prod-worker", "k8s:apps/Deployment/front/web"}
	if got := testDirEndpoints(a); !slices.Equal(got, want) {
		t.Errorf("endpoints %v, want %v; problems %+v", got, want, a.Problems)
	}
}

func TestDirLeavesAWSAndClusterUnread(t *testing.T) {
	folder, _, _ := testDirTwoApps(t)
	registrations := testDirRegistrations(t,
		[]string{"{name: lab, aws: {region: eu-central-1, vpcID: vpc-0abc, clusterName: lab}, cluster: {}}"},
		testDirApp{team: "payments", name: "api", path: "api", namespace: "payments"},
		testDirApp{team: "shop", name: "front", path: "front", namespace: "shop"})
	a, r := testDirAnalysis(t, ExitOK, folder, registrations)
	const notice = "suiro: local mode does not read aws/lab, cluster/lab"
	if !slices.Contains(strings.Split(r.stderr, "\n"), notice) {
		t.Errorf("stderr %q lacks the line %q", r.stderr, notice)
	}
	if got := testDirInputs(a); !slices.Equal(got, []model.SourceID{"lab/payments/api", "lab/shop/front"}) {
		t.Errorf("inputs %v, want the git sources", got)
	}
	if a.Status != model.AnalysisDone || len(testDirEndpoints(a)) != 3 {
		t.Errorf("status %s, endpoints %v", a.Status, testDirEndpoints(a))
	}
}

func TestDirUnusableReadIsPartial(t *testing.T) {
	cases := map[string]struct {
		files  map[string]string
		reason model.ReasonCode
	}{
		"invalid YAML": {map[string]string{"bad/a.yaml": "apiVersion: v1\nkind: [unclosed\n"}, model.ReasonRenderFailed},
		"missing path": {nil, model.ReasonSourcePathMissing},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"good/a.yaml": testDirDeploymentOf("good", "ok")}
			for p, c := range tc.files {
				files[p] = c
			}
			registrations := testDirRegistrations(t, testDirLab,
				testDirApp{team: "t", name: "bad", path: "bad", namespace: "bad"},
				testDirApp{team: "t", name: "good", path: "good", namespace: "good"})
			a, _ := testDirAnalysis(t, ExitPartial, testDirFolder(t, files), registrations)
			if a.Status != model.AnalysisPartial {
				t.Errorf("status %s, want partial", a.Status)
			}
			if !slices.ContainsFunc(a.Problems, func(p model.Problem) bool {
				return p.Reason == tc.reason && p.Subject == "lab/t/bad"
			}) {
				t.Errorf("problems %+v lack %s of t/bad", a.Problems, tc.reason)
			}
			if slices.ContainsFunc(a.Problems, func(p model.Problem) bool { return p.Reason == model.ReasonSourceUnread }) {
				t.Errorf("a folder source is source-unread: %+v", a.Problems)
			}
		})
	}
}

func TestDirOverlapIsAWarning(t *testing.T) {
	folder := testDirFolder(t, map[string]string{
		"a/a.yaml": testDirDeploymentOf("same", "a"),
		"b/b.yaml": testDirDeploymentOf("same", "b"),
	})
	registrations := testDirRegistrations(t, testDirLab,
		testDirApp{team: "t", name: "a", path: "a", namespace: "same"},
		testDirApp{team: "t", name: "b", path: "b", namespace: "same"})
	a, _ := testDirAnalysis(t, ExitOK, folder, registrations)
	if a.Status != model.AnalysisDone {
		t.Errorf("status %s, want done", a.Status)
	}
	var subjects []string
	for _, p := range a.Problems {
		if p.Reason == model.ReasonRegistrationOverlap {
			subjects = append(subjects, p.Subject)
		}
	}
	if !slices.Equal(subjects, []string{"lab/t/a", "lab/t/b"}) {
		t.Errorf("registration-overlap subjects %v in %+v", subjects, a.Problems)
	}
}

func TestDirNoResult(t *testing.T) {
	folder, registrations, b := testDirTwoApps(t)
	bundle := testWriteBundle(t, b)
	absent := filepath.Join(t.TempDir(), "absent")
	api := testDirApp{team: "payments", name: "api", path: "api", namespace: "payments"}
	two := testDirRegistrations(t, []string{"{name: lab}", "{name: other}"}, api)
	invalid := testDirRegistrations(t, testDirLab, api)
	if err := os.WriteFile(filepath.Join(invalid, "environments", "lab.yaml"),
		[]byte("apiVersion: suiro/v2\nkind: Environment\nname: lab\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tooBig := testDirRegistrations(t, testDirLab, api)
	if err := os.WriteFile(filepath.Join(tooBig, "environments", "lab.yaml"),
		[]byte("apiVersion: suiro/v1\nkind: Environment\nname: lab\n"+strings.Repeat("# padding\n", 1<<17)), 0o600); err != nil {
		t.Fatal(err)
	}
	repos := testDirRegistrations(t, testDirLab, api,
		testDirApp{team: "shop", name: "front", path: "front", namespace: "shop", repo: "https://github.com/acme/other"})
	dir := func(more ...string) []string {
		return append([]string{"analyze", "--dir", folder, "--registrations", registrations}, more...)
	}
	with := func(folder, registrations string, more ...string) []string {
		return append([]string{"analyze", "--dir", folder, "--registrations", registrations}, more...)
	}
	cases := []struct {
		name string
		args []string
		// says are texts stderr must hold.
		says []string
	}{
		{"neither --bundle nor --dir", []string{"analyze", "--registrations", registrations}, nil},
		{"both --bundle and --dir", dir("--bundle", bundle), nil},
		{"--dir without --registrations", []string{"analyze", "--dir", folder}, nil},
		{"--registrations with --bundle", []string{"analyze", "--bundle", bundle, "--registrations", registrations}, nil},
		{"--environment with --bundle", []string{"analyze", "--bundle", bundle, "--environment", "lab"}, nil},
		{"undeclared --environment", dir("--environment", "nowhere"), []string{"nowhere"}},
		{"two environments and no --environment", with(folder, two), []string{
			"--environment is required: the folder declares 2 environments (", "lab", "other",
		}},
		{"missing --dir", with(absent, registrations), nil},
		{"a file as --dir", with(bundle, registrations), nil},
		{"missing registrations", with(folder, absent), nil},
		{"invalid registrations", with(folder, invalid), nil},
		{"registrations over 1 MiB", with(folder, tooBig), nil},
		{"environment without applications", with(folder, two, "--environment", "other"), []string{
			`environment "other" has no applications`,
		}},
		{"no applications at all", with(folder, testDirRegistrations(t, testDirLab)), []string{
			`environment "lab" has no applications`,
		}},
		{"two repositories", with(folder, repos), []string{
			`applications of environment "lab" are on 2 repositories; local mode reads one folder`,
		}},
	}
	// The unchanged inputs are good, so each case fails for its own change.
	if r := testDirRun(t, folder, registrations); r.code != ExitOK {
		t.Fatalf("the good run: exit %d, stderr %q", r.code, r.stderr)
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := testRunCLI(t, c.args...)
			wantNoResult(t, r)
			for _, s := range c.says {
				if !strings.Contains(r.stderr, s) {
					t.Errorf("stderr %q does not say %q", r.stderr, s)
				}
			}
		})
	}
}

func TestDirHelp(t *testing.T) {
	r := testRunCLI(t, "analyze", "-h")
	if r.code != ExitOK {
		t.Errorf("exit %d, want 0; stderr %q", r.code, r.stderr)
	}
	if got, want := strings.TrimSpace(r.stdout), strings.TrimSpace(wantDirAnalyzeHelp); got != want {
		t.Errorf("help text differs:\n%s\nwant:\n%s", got, want)
	}
	const line = "analyze   analyze a bundle file or a folder in process (local mode); see suiro analyze -h"
	if r := testRunCLI(t, "help"); r.code != ExitOK || !strings.Contains(r.stdout, line) {
		t.Errorf("exit %d, usage lacks %q: %q", r.code, line, r.stdout)
	}
}

// A directory that holds its own repository is a submodule: it is not read,
// and the run is partial.
func TestDirNestedRepositoryIsPartial(t *testing.T) {
	marks := map[string][2]string{
		"git file":      {".git", "gitdir: ../.git/modules/sub\n"},
		"git directory": {".git/HEAD", "ref: refs/heads/main\n"},
		"GIT file":      {".GIT", "gitdir: ../.git/modules/sub\n"},
		"GIT directory": {".GIT/HEAD", "ref: refs/heads/main\n"},
	}
	for name, mark := range marks {
		t.Run(name, func(t *testing.T) {
			folder := testDirFolder(t, map[string]string{
				"api/deploy.yaml":    testDirDeploymentOf("api", "main"),
				"api/sub/" + mark[0]: mark[1],
				"api/sub/svc.yaml":   testDirDeploymentOf("api", "subapp"),
			})
			registrations := testDirRegistrations(t, testDirLab,
				testDirApp{team: "t", name: "api", path: "api", namespace: "api"})
			a, _ := testDirAnalysis(t, ExitPartial, folder, registrations)
			if a.Status != model.AnalysisPartial {
				t.Errorf("status %s, want partial", a.Status)
			}
			if !slices.ContainsFunc(a.Problems, func(p model.Problem) bool {
				return p.Reason == model.ReasonSubmoduleUnread && p.Subject == "lab/t/api"
			}) {
				t.Errorf("problems %+v lack submodule-unread of t/api", a.Problems)
			}
			for _, k := range testDirEndpoints(a) {
				if strings.Contains(string(k), "subapp") {
					t.Errorf("endpoint %s comes from the nested repository", k)
				}
			}
		})
	}
}
