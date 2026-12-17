package app

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
)

// testRegDirApplication is the Application file of payments/api at path api.
func testRegDirApplication(team string) string {
	return `apiVersion: suiro/v1
kind: Application
name: "api"
team: "` + team + `"
environment: "lab"
source: {repoURL: "` + testDirRepo + `", path: "api", targetRevision: main, render: plain}
destination: {namespace: "payments"}
`
}

func TestRegDirCLIRefusedFile(t *testing.T) {
	folder, registrations, _ := testDirTwoApps(t)
	testRegDirPut(t, registrations, "teams/bad.yaml", "apiVersion: suiro/v2\nkind: Environment\nname: \"x\"\n")
	r := testDirRun(t, folder, registrations)
	wantNoResult(t, r)
	for _, s := range []string{"teams/bad.yaml", `refused: apiVersion "suiro/v2"`} {
		if !strings.Contains(r.stderr, s) {
			t.Errorf("stderr %q does not say %q", r.stderr, s)
		}
	}
	if full := filepath.Join(registrations, "teams"); strings.Contains(r.stderr, full) {
		t.Errorf("stderr %q names the full path, want the path in the folder", r.stderr)
	}
}

func TestRegDirCLIDuplicateApplication(t *testing.T) {
	folder, registrations, _ := testDirTwoApps(t)
	testRegDirPut(t, registrations, "elsewhere/api.yaml", testRegDirApplication("payments"))
	r := testDirRun(t, folder, registrations)
	wantNoResult(t, r)
	for _, s := range []string{"applications/lab/payments/api.yaml", "elsewhere/api.yaml", "left out"} {
		if !strings.Contains(r.stderr, s) {
			t.Errorf("stderr %q does not say %q", r.stderr, s)
		}
	}
}

func TestRegDirCLIApplicationInYMLFile(t *testing.T) {
	folder := testDirFolder(t, map[string]string{"api/api.yaml": testAPIManifests})
	registrations := t.TempDir()
	testRegDirPut(t, registrations, "environments/lab.yml", "apiVersion: suiro/v1\nkind: Environment\nname: \"lab\"\n")
	testRegDirPut(t, registrations, "applications/payments/api.yml", testRegDirApplication("payments"))
	a, _ := testDirAnalysis(t, ExitOK, folder, registrations)
	if got := testDirInputs(a); !slices.Equal(got, []model.SourceID{"lab/payments/api"}) {
		t.Errorf("inputs %v, want lab/payments/api", got)
	}
}

func TestRegDirCLIRegistrationsIsAFile(t *testing.T) {
	folder, registrations, _ := testDirTwoApps(t)
	wantNoResult(t, testDirRun(t, folder, filepath.Join(registrations, "environments", "lab.yaml")))
}

func TestRegDirCLIEnvironmentRequired(t *testing.T) {
	folder := testDirFolder(t, map[string]string{"api/api.yaml": testAPIManifests})
	registrations := testDirRegistrations(t, []string{"{name: other}", "{name: lab}"},
		testDirApp{team: "payments", name: "api", path: "api", namespace: "payments"})
	r := testDirRun(t, folder, registrations)
	wantNoResult(t, r)
	const want = "--environment is required: the folder declares 2 environments (lab, other)"
	if !strings.Contains(r.stderr, want) {
		t.Errorf("stderr %q does not say %q", r.stderr, want)
	}
}

func TestRegDirCLIHelpNamesTheFolder(t *testing.T) {
	r := testRunCLI(t, "analyze", "-h")
	if r.code != ExitOK || !strings.Contains(r.stdout, "--registrations <folder>") {
		t.Errorf("exit %d, help lacks --registrations <folder>: %q", r.code, r.stdout)
	}
}
