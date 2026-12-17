package inputs_test

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
)

// testRegDirExampleEnv and testRegDirExampleApp are the examples of
// model.EnvironmentFile and model.ApplicationFile, verbatim.
const (
	testRegDirExampleEnv = `apiVersion: suiro/v1
kind: Environment
name: prod
aws: {region: eu-central-1, vpcID: vpc-0abc, clusterName: prod}
cluster: {}
`
	testRegDirExampleApp = `apiVersion: suiro/v1
kind: Application
name: payments-api
team: payments
environment: prod
source:
  repoURL: https://github.com/acme/payments
  path: deploy/chart
  targetRevision: main
  render: helm
  helm: {valueFiles: [values-prod.yaml]}
destination: {namespace: payments}
`
)

// testRegDirWrite writes files, by slash-separated path, into dir.
func testRegDirWrite(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for p, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// testRegDirLoad writes files into a new folder and loads it, failing t on
// an error.
func testRegDirLoad(t *testing.T, files map[string]string) (*inputs.Registrations, []inputs.RegistrationFile) {
	t.Helper()
	dir := t.TempDir()
	testRegDirWrite(t, dir, files)
	r, list, err := inputs.LoadRegistrationsFolder(os.DirFS(dir))
	if err != nil {
		t.Fatalf("LoadRegistrationsFolder: %v", err)
	}
	if r == nil {
		t.Fatal("LoadRegistrationsFolder returned nil Registrations and no error")
	}
	return r, list
}

// testRegDirFile returns the listed file at path, failing t when it is not
// listed.
func testRegDirFile(t *testing.T, files []inputs.RegistrationFile, path string) inputs.RegistrationFile {
	t.Helper()
	for _, f := range files {
		if f.Path == path {
			return f
		}
	}
	t.Fatalf("%s is not listed in %+v", path, files)
	return inputs.RegistrationFile{}
}

func testRegDirPaths(files []inputs.RegistrationFile) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.Path
	}
	return out
}

// testRegDirEnv is an Environment file with no layers.
func testRegDirEnv(name string) string {
	return "apiVersion: suiro/v1\nkind: Environment\nname: \"" + name + "\"\n"
}

// testRegDirApp is a valid plain-render Application file.
func testRegDirApp(team, name, env, path, namespace string) string {
	return `apiVersion: suiro/v1
kind: Application
name: "` + name + `"
team: "` + team + `"
environment: "` + env + `"
source: {repoURL: "https://github.com/acme/payments", path: "` + path + `", targetRevision: main, render: plain}
destination: {namespace: "` + namespace + `"}
`
}

// testRegDirRefused loads the folder of files and requires path to be
// refused with a reason holding every part, contributing no record.
func testRegDirRefused(t *testing.T, files map[string]string, path string, parts ...string) inputs.RegistrationFile {
	t.Helper()
	_, list := testRegDirLoad(t, files)
	f := testRegDirFile(t, list, path)
	if f.Refused == "" {
		t.Fatalf("%s = %+v, want it refused", path, f)
	}
	for _, p := range parts {
		if !strings.Contains(f.Refused, p) {
			t.Errorf("Refused %q does not contain %q", f.Refused, p)
		}
	}
	if f.Kind != "" || f.Name != "" || f.InForce() {
		t.Errorf("%s = %+v, want no Kind, no Name and not in force", path, f)
	}
	return f
}

func TestRegDirExamples(t *testing.T) {
	r, files := testRegDirLoad(t, map[string]string{
		"environments/prod.yaml":                       testRegDirExampleEnv,
		"applications/prod/payments/payments-api.yaml": testRegDirExampleApp,
	})
	if got := r.Environments(); !slices.Equal(got, []string{"prod"}) {
		t.Errorf("Environments() = %q, want prod", got)
	}
	got := testSources(t, r, "prod", model.ClusterProfile{})
	if ids := testSourceIDs(got); !slices.Equal(ids, []model.SourceID{"aws/prod", "cluster/prod", "prod/payments/payments-api"}) {
		t.Fatalf("Sources(prod) IDs = %q", ids)
	}
	// The same sources as the example of the old single file.
	want := testSources(t, testLoad(t, testExampleRegistrations), "prod", model.ClusterProfile{})
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Sources(prod) = %+v, want %+v", got, want)
	}
	wantFiles := []inputs.RegistrationFile{
		{Path: "applications/prod/payments/payments-api.yaml", Kind: model.ApplicationFileKind, Name: "prod/payments/payments-api"},
		{Path: "environments/prod.yaml", Kind: model.EnvironmentFileKind, Name: "prod"},
	}
	if !reflect.DeepEqual(files, wantFiles) {
		t.Errorf("files = %+v, want %+v", files, wantFiles)
	}
	for _, f := range files {
		if !f.InForce() {
			t.Errorf("%s is not in force", f.Path)
		}
	}
}

func TestRegDirOldFormatRefused(t *testing.T) {
	old := "apiVersion: suiro/v1\nkind: Registrations\nenvironments:\n  - name: \"old\"\napplications: []\n"
	files := map[string]string{
		"registrations.yaml":         old,
		"environments/prod.yaml":     testRegDirEnv("prod"),
		"applications/prod/t/a.yaml": testRegDirApp("t", "a", "prod", "a", "a"),
		"environments/staging.yml":   testRegDirEnv("staging"),
	}
	testRegDirRefused(t, files, "registrations.yaml", `kind "Registrations"`)
	r, list := testRegDirLoad(t, files)
	if got := r.Environments(); !slices.Equal(got, []string{"prod", "staging"}) {
		t.Errorf("Environments() = %q, want prod and staging", got)
	}
	for _, f := range list {
		if f.Path != "registrations.yaml" && !f.InForce() {
			t.Errorf("%s = %+v, want in force", f.Path, f)
		}
	}
}

func TestRegDirFileRefused(t *testing.T) {
	cases := []struct {
		name    string
		content string
		parts   []string
	}{
		{"apiVersion suiro/v2", "apiVersion: suiro/v2\nkind: Environment\nname: x\n", []string{`apiVersion "suiro/v2"`}},
		{"environment with team", "apiVersion: suiro/v1\nkind: Environment\nname: x\nteam: t\n", []string{"team"}},
		{"application with aws", strings.Replace(testRegDirApp("t", "a", "prod", "a", "a"), "destination:", "aws: {region: eu-central-1, vpcID: vpc-1}\ndestination:", 1), []string{"aws"}},
		{"two documents", testRegDirEnv("x") + "---\n" + testRegDirEnv("y"), []string{"more than one document"}},
		{"empty file", "", []string{"no document"}},
		{"duplicate key", "apiVersion: suiro/v1\nkind: Environment\nname: x\nname: y\n", nil},
		{"environment named aws", testRegDirEnv("aws"), []string{`name "aws" is reserved`}},
		{"environment named cluster", testRegDirEnv("cluster"), []string{`name "cluster" is reserved`}},
		{"environment missing", strings.Replace(testRegDirApp("t", "a", "prod", "a", "a"), "environment: \"prod\"\n", "", 1), []string{"environment is missing"}},
		{"team with slash", testRegDirApp("x/y", "a", "prod", "a", "a"), []string{`team "x/y" holds a "/"`}},
		{"application name with slash", testRegDirApp("t", "a/b", "prod", "a", "a"), []string{`"/"`}},
		{"environment name with slash", testRegDirEnv("a/b"), []string{`"/"`}},
		{"environment name missing", "apiVersion: suiro/v1\nkind: Environment\n", []string{"name is missing"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			testRegDirRefused(t, map[string]string{
				"environments/prod.yaml": testRegDirEnv("prod"),
				"x.yaml":                 c.content,
			}, "x.yaml", c.parts...)
		})
	}
}

func TestRegDirFileReportsEveryBrokenField(t *testing.T) {
	broken := `apiVersion: suiro/v1
kind: Application
name: a
environment: prod
source: {repoURL: "https://github.com/acme/payments", path: "../x", targetRevision: main, render: jsonnet}
destination: {}
`
	f := testRegDirRefused(t, map[string]string{"environments/prod.yaml": testRegDirEnv("prod"), "a.yaml": broken}, "a.yaml")
	parts := strings.Split(f.Refused, "; ")
	// The contract names no text for a missing team; "team" is all it pins.
	want := []string{"team", `path "../x"`, `render "jsonnet"`, "destination.namespace is missing"}
	if len(parts) != len(want) {
		t.Fatalf("Refused %q has %d parts, want %d: %q", f.Refused, len(parts), len(want), want)
	}
	for i, w := range want {
		if !strings.Contains(parts[i], w) {
			t.Errorf("part %d %q does not contain %q", i, parts[i], w)
		}
	}
}

func TestRegDirFileSizeBoundary(t *testing.T) {
	head := testRegDirEnv("big")
	pad := func(n int) string {
		// A comment line fills the file up to exactly n bytes.
		return head + "#" + strings.Repeat("x", n-len(head)-2) + "\n"
	}
	exact := pad(1 << 20)
	if len(exact) != 1<<20 {
		t.Fatalf("fixture is %d bytes", len(exact))
	}
	r, list := testRegDirLoad(t, map[string]string{"big.yaml": exact})
	if f := testRegDirFile(t, list, "big.yaml"); !f.InForce() || f.Refused != "" {
		t.Errorf("a file of exactly 1 MiB = %+v, want in force", f)
	}
	if got := r.Environments(); !slices.Equal(got, []string{"big"}) {
		t.Errorf("Environments() = %q", got)
	}
	testRegDirRefused(t, map[string]string{"big.yaml": pad(1<<20 + 1)}, "big.yaml", "over 1048576 bytes")
}
