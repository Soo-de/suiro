package inputs_test

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
)

// wantBrokenApp is testRegDirApp without its render line: readable YAML that
// breaks a rule.
func wantBrokenApp(team, name, env string) string {
	return strings.Replace(testRegDirApp(team, name, env, name, name), ", render: plain", "", 1)
}

func wantIdentity(kind, name, team, env string) inputs.FileIdentity {
	return inputs.FileIdentity{Kind: kind, Name: name, Team: team, Environment: env}
}

// A never-valid file reports what it says itself, and only what it says as
// text.
func TestContractIdentityOfNeverValidFile(t *testing.T) {
	const head = "apiVersion: suiro/v1\nkind: Application\n"
	const tail = "source: {repoURL: \"https://github.com/acme/payments\", path: a, targetRevision: main}\n" +
		"destination: {namespace: a}\n"
	app := model.ApplicationFileKind
	env := model.EnvironmentFileKind
	tests := []struct {
		name, content string
		want          inputs.FileIdentity
	}{
		{"render missing", wantBrokenApp("t", "a", "lab"), wantIdentity(app, "a", "t", "lab")},
		{
			"spaces around team and name",
			testRegDirApp(" t ", " a ", "lab", "a", "a"),
			wantIdentity(app, "a", "t", "lab"),
		},
		{"no team", head + "name: a\nenvironment: lab\n" + tail, wantIdentity(app, "a", "", "lab")},
		{"name is a number", head + "name: 12\nteam: t\nenvironment: lab\n" + tail, wantIdentity(app, "", "t", "lab")},
		{"team is a list", head + "name: a\nteam: [t]\nenvironment: lab\n" + tail, wantIdentity(app, "a", "", "lab")},
		{"environment is a number", head + "name: a\nteam: t\nenvironment: 5\n" + tail, wantIdentity(app, "a", "t", "")},
		{"not YAML", head + "name: [a\n", inputs.FileIdentity{}},
		{
			"environment with an unknown field",
			testRegDirEnv("stage") + "colour: blue\n",
			wantIdentity(env, "stage", "", "stage"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, files := testRegDirLoad(t, map[string]string{
				"environments/lab.yaml": testRegDirEnv("lab"),
				"x.yaml":                tt.content,
			})
			f := testRegDirFile(t, files, "x.yaml")
			if f.Refused == "" || f.InForce() {
				t.Fatalf("file = %+v, want it refused and not in force", f)
			}
			if f.Identity != tt.want {
				t.Errorf("Identity = %+v, want %+v", f.Identity, tt.want)
			}
		})
	}
}

func TestContractIdentityOfValidFiles(t *testing.T) {
	_, files := testRegDirLoad(t, map[string]string{
		"environments/lab.yaml": testRegDirEnv("lab"),
		"a.yaml":                testRegDirApp("t", "a", "lab", "a", "a"),
		"b.yaml":                testRegDirApp("t", "b", "ghost", "b", "b"),
	})
	for path, want := range map[string]inputs.FileIdentity{
		"environments/lab.yaml": wantIdentity(model.EnvironmentFileKind, "lab", "", "lab"),
		"a.yaml":                wantIdentity(model.ApplicationFileKind, "a", "t", "lab"),
		"b.yaml":                wantIdentity(model.ApplicationFileKind, "b", "t", "ghost"),
	} {
		if got := testRegDirFile(t, files, path).Identity; got != want {
			t.Errorf("%s: Identity = %+v, want %+v", path, got, want)
		}
	}
	// Its environment is not in force.
	testRegDirLeftOut(t, files, "b.yaml", "ghost")
}

func TestContractBrokenBesideValidThenFixed(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	testRegDirPut(t, h, "x.yaml", wantBrokenApp("t", "b", "prod"))
	h.start(t)
	r := testReadsReload(t, h)
	files := h.r.RegistrationFiles()
	if got := testRegDirPaths(files); !slices.IsSorted(got) || len(got) != 3 {
		t.Errorf("paths = %q, want three, sorted", got)
	}
	testRegDirInForce(t, files, "environments/prod.yaml", "applications/prod/t/a.yaml")
	if f := testRegDirFile(t, files, "x.yaml"); f.Refused == "" || f.InForce() {
		t.Errorf("x.yaml = %+v, want refused", f)
	}

	testRegDirPut(t, h, "x.yaml", testRegDirApp("t", "b", "prod", "b", "b"))
	r.tick(t)
	f := testRegDirReadsFile(t, h, "x.yaml")
	if f.Refused != "" || f.LeftOut != "" || !f.InForce() {
		t.Errorf("fixed x.yaml = %+v, want in force with no reason", f)
	}
}

// A valid file edited into a broken one keeps what the earlier version said
// and stays analysed; a restarted server knows only the broken content.
func TestContractEditedIntoBrokenThenRestart(t *testing.T) {
	const path = "applications/prod/t/a.yaml"
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	h.start(t)
	r := testReadsReload(t, h)

	testRegDirPut(t, h, path, wantBrokenApp("u", "other", "prod"))
	r.tick(t)
	f := testRegDirReadsFile(t, h, path)
	if f.Refused == "" || !f.InForce() {
		t.Fatalf("file = %+v, want refused with the earlier version in force", f)
	}
	if want := wantIdentity(model.ApplicationFileKind, "a", "t", "prod"); f.Identity != want {
		t.Errorf("Identity = %+v, want the earlier version's %+v", f.Identity, want)
	}
	if got := testReadsViewIDs(h.view(t, "prod")); !slices.Equal(got, []model.SourceID{"prod/t/a"}) {
		t.Errorf("sources = %q, want prod/t/a still", got)
	}
	h.stop(t)

	again, err := inputs.NewReads(t.Context(), h.cfg)
	if err != nil {
		t.Fatalf("NewReads: %v", err)
	}
	f = testRegDirFile(t, again.RegistrationFiles(), path)
	if f.Refused == "" || f.InForce() {
		t.Errorf("after restart %+v, want refused and nothing in force", f)
	}
	if want := wantIdentity(model.ApplicationFileKind, "other", "u", "prod"); f.Identity != want {
		t.Errorf("after restart Identity = %+v, want the file's own %+v", f.Identity, want)
	}
}

// A second file for an application already in force; then the left-out one is broken and fixed;
// then the first is deleted.
func TestContractConflictBreakFixDelete(t *testing.T) {
	const first, second = "applications/prod/t/a.yaml", "z/copy.yaml"
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	copyFile := testRegDirApp("t", "a", "prod", "elsewhere", "a")
	h.start(t)
	r := testReadsReload(t, h)
	testRegDirPut(t, h, second, copyFile)
	r.tick(t)
	want := wantIdentity(model.ApplicationFileKind, "a", "t", "prod")

	wantLeftOut := func(when string) {
		t.Helper()
		files := h.r.RegistrationFiles()
		testRegDirInForce(t, files, first)
		testRegDirLeftOut(t, files, second, first)
		for _, p := range []string{first, second} {
			if got := testRegDirFile(t, files, p).Identity; got != want {
				t.Errorf("%s: %s Identity = %+v, want %+v", when, p, got, want)
			}
		}
	}
	wantLeftOut("once added")

	testRegDirPut(t, h, second, wantBrokenApp("t", "a", "prod"))
	r.tick(t)
	f := testRegDirReadsFile(t, h, second)
	if f.Refused == "" || f.InForce() {
		t.Errorf("broken left-out file = %+v, want refused with nothing in force", f)
	}

	testRegDirPut(t, h, second, copyFile)
	r.tick(t)
	wantLeftOut("after the fix")

	testRegDirRemove(t, h, first)
	r.tick(t)
	f = testRegDirReadsFile(t, h, second)
	if f.Refused != "" || f.LeftOut != "" || !f.InForce() {
		t.Errorf("after the first is deleted: %+v, want in force", f)
	}
}

func TestContractKindNoCollectorReads(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	testRegDirPut(t, h, "environments/dev.yaml",
		"apiVersion: suiro/v1\nkind: Environment\nname: \"dev\"\n"+fakeAWSLayerFlat)
	h.cfg.Cloud = nil
	h.start(t)
	f := testRegDirReadsFile(t, h, "environments/dev.yaml")
	if f.Refused == "" || f.InForce() {
		t.Errorf("file = %+v, want refused", f)
	}
	if want := wantIdentity(model.EnvironmentFileKind, "dev", "", "dev"); f.Identity != want {
		t.Errorf("Identity = %+v, want %+v", f.Identity, want)
	}
}

const fakeAWSLayerFlat = "aws: {region: \"eu-central-1\", vpcID: \"vpc-1\"}\n"

func TestContractFolderError(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	testRegDirPut(t, h, "x.yaml", wantBrokenApp("t", "b", "prod"))
	h.start(t)
	r := testReadsReload(t, h)
	if got := h.r.FolderError(); got != "" {
		t.Errorf("FolderError = %q, want none", got)
	}
	before := h.r.RegistrationFiles()

	away := h.path + ".away"
	if err := os.Rename(h.path, away); err != nil {
		t.Fatal(err)
	}
	// Twice: the failure stays reported for as long as it lasts.
	for range 2 {
		r.tick(t)
		if h.r.FolderError() == "" {
			t.Error("FolderError is empty while the folder is gone")
		}
		if got := h.r.RegistrationFiles(); !slices.Equal(got, before) {
			t.Errorf("files = %+v, want those before the failure %+v", got, before)
		}
		if got := testReadsViewIDs(h.view(t, "prod")); !slices.Equal(got, []model.SourceID{"prod/t/a"}) {
			t.Errorf("sources = %q, want prod/t/a still", got)
		}
	}

	if err := os.Rename(away, h.path); err != nil {
		t.Fatal(err)
	}
	r.tick(t)
	if got := h.r.FolderError(); got != "" {
		t.Errorf("FolderError = %q once the folder is readable, want none", got)
	}
}
