package inputs_test

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
)

// testRegDirPut writes content at the slash-separated rel in h's folder.
func testRegDirPut(t *testing.T, h *testReadsHarness, rel, content string) {
	t.Helper()
	testRegDirWrite(t, h.path, map[string]string{rel: content})
}

// testRegDirRemove removes rel from h's folder.
func testRegDirRemove(t *testing.T, h *testReadsHarness, rel string) {
	t.Helper()
	if err := os.Remove(filepath.Join(h.path, filepath.FromSlash(rel))); err != nil {
		t.Fatal(err)
	}
}

func testRegDirRead(t *testing.T, h *testReadsHarness, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(h.path, filepath.FromSlash(rel))) //nolint:gosec // a file of the test's own folder
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// testRegDirReadsFile returns the file at rel of h's last scan.
func testRegDirReadsFile(t *testing.T, h *testReadsHarness, rel string) inputs.RegistrationFile {
	t.Helper()
	return testRegDirFile(t, h.r.RegistrationFiles(), rel)
}

const testRegDirBadEnv = "apiVersion: suiro/v2\nkind: Environment\nname: \"prod\"\n"

func TestRegDirReadsStartWithInvalidFile(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	testRegDirPut(t, h, "teams/bad.yaml", testRegDirBadEnv)
	h.open(t)

	if got := h.r.Environments(); !slices.Equal(got, []string{"prod"}) {
		t.Errorf("Environments() = %q, want prod", got)
	}
	if got := testReadsViewIDs(h.view(t, "prod")); !slices.Equal(got, []model.SourceID{"prod/t/a"}) {
		t.Errorf("View sources = %q, want prod/t/a", got)
	}
	f := testRegDirReadsFile(t, h, "teams/bad.yaml")
	if f.Refused == "" || f.Kind != "" || f.Name != "" || f.InForce() {
		t.Errorf("bad file = %+v, want refused with no Kind", f)
	}
	testRegDirInForce(t, h.r.RegistrationFiles(), "environments/prod.yaml", "applications/prod/t/a.yaml")
	logs := h.logs.named("registration file refused")
	if len(logs) != 1 {
		t.Fatalf(`"registration file refused" records = %v, want one`, logs)
	}
	if rec := logs[0]; rec.level != slog.LevelError || rec.attrs["file"] != filepath.Join(h.path, "teams", "bad.yaml") || rec.attrs["err"] == "" {
		t.Errorf("record = %v, want an Error with the full path and err", rec)
	}
}

func TestRegDirReadsStartWithoutCloudCollector(t *testing.T) {
	yaml := fakeLayers(t, testRegistrations([]string{"prod", "dev"}, fakeApp("a", "prod"), fakeApp("d", "dev")), "prod", fakeAWSLayer)
	h := testReadsSetup(t, yaml)
	h.cfg.Cloud = nil
	h.open(t)

	files := h.r.RegistrationFiles()
	if f := testRegDirFile(t, files, "environments/prod.yaml"); !strings.Contains(f.Refused, "no collector reads aws/prod") {
		t.Errorf("environments/prod.yaml = %+v, want refused naming aws/prod", f)
	}
	testRegDirLeftOut(t, files, "applications/prod/t/a.yaml", `environment "prod" is not in force`)
	testRegDirInForce(t, files, "environments/dev.yaml", "applications/dev/t/d.yaml")
	if got := h.r.Environments(); !slices.Equal(got, []string{"dev"}) {
		t.Errorf("Environments() = %q, want dev", got)
	}
}

func TestRegDirReadsEditToInvalid(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	h.start(t)
	h.cloud.nextWatch(t)
	r := testReadsReload(t, h)
	h.changed.take()
	const app = "applications/prod/t/a.yaml"
	valid := testRegDirRead(t, h, app)
	refused := func(n int) {
		t.Helper()
		if got := h.logs.named("registration file refused"); len(got) != n {
			t.Fatalf(`"registration file refused" records = %v, want %d`, got, n)
		}
	}

	testRegDirPut(t, h, app, "apiVersion: suiro/v2\nkind: Application\n")
	r.tick(t)
	testReadsUnchanged(t, h)
	f := testRegDirReadsFile(t, h, app)
	if f.Refused == "" || f.Kind != model.ApplicationFileKind || f.Name != "prod/t/a" || !f.InForce() {
		t.Errorf("%s = %+v, want refused, its last valid record kept in force", app, f)
	}
	refused(1)
	r.tick(t)
	r.tick(t)
	refused(1)

	testRegDirPut(t, h, app, "apiVersion: suiro/v1\nkind: Nonsense\n")
	r.tick(t)
	refused(2)
	testReadsUnchanged(t, h)

	testRegDirPut(t, h, app, valid)
	r.tick(t)
	if f := testRegDirReadsFile(t, h, app); f.Refused != "" || !f.InForce() {
		t.Errorf("%s = %+v after the restore, want in force with no refusal", app, f)
	}
	if got := h.logs.named("registrations reloaded"); len(got) != 0 {
		t.Errorf("reload logged for the restored content: %v", got)
	}
	testReadsUnchanged(t, h)
}

func TestRegDirReadsNewInvalidFile(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	h.start(t)
	h.cloud.nextWatch(t)
	r := testReadsReload(t, h)
	h.changed.take()

	testRegDirPut(t, h, "environments/dev.yaml", "apiVersion: suiro/v2\nkind: Environment\nname: \"dev\"\n")
	testRegDirPut(t, h, "applications/prod/t/x.yaml", testRegDirApp("t", "x", "prod", "x", "x")+"unknown: 1\n")
	r.tick(t)

	testReadsUnchanged(t, h)
	for _, p := range []string{"environments/dev.yaml", "applications/prod/t/x.yaml"} {
		if f := testRegDirReadsFile(t, h, p); f.Refused == "" || f.Name != "" || f.InForce() {
			t.Errorf("%s = %+v, want refused with no record", p, f)
		}
	}
}

func TestRegDirReadsEnvironmentIncumbentStays(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	h.start(t)
	h.cloud.nextWatch(t)
	r := testReadsReload(t, h)
	h.changed.take()
	const newcomer = "teams/prod.yaml"

	// The newcomer differs, so taking over prod must change its sources.
	testRegDirPut(t, h, newcomer, testRegDirEnv("prod")+"cluster: {}\n")
	r.tick(t)
	testReadsUnchanged(t, h)
	files := h.r.RegistrationFiles()
	testRegDirInForce(t, files, "environments/prod.yaml", "applications/prod/t/a.yaml")
	testRegDirLeftOut(t, files, newcomer, `environment "prod" is already declared by environments/prod.yaml`)
	leftOut := func() {
		t.Helper()
		got := h.logs.named("registration left out")
		if len(got) != 1 {
			t.Fatalf(`"registration left out" records = %v, want one`, got)
		}
		if rec := got[0]; rec.level != slog.LevelError || !strings.Contains(rec.attrs["file"], "prod.yaml") || !strings.Contains(rec.attrs["reason"], "already declared by") {
			t.Errorf("record = %v, want an Error with file and reason", rec)
		}
	}
	leftOut()
	r.tick(t)
	leftOut()

	testRegDirRemove(t, h, "environments/prod.yaml")
	r.tick(t)
	if f := testRegDirReadsFile(t, h, newcomer); !f.InForce() {
		t.Errorf("%s = %+v, want in force once the incumbent is gone", newcomer, f)
	}
	if got := h.changed.take(); !slices.Contains(got, "prod") {
		t.Errorf("Changed(%q), want prod", got)
	}
	if got := testReadsViewIDs(h.view(t, "prod")); !slices.Equal(got, []model.SourceID{"cluster/prod", "prod/t/a"}) {
		t.Errorf("View(prod) sources = %q, want the newcomer's cluster/prod and prod/t/a", got)
	}
}

func TestRegDirReadsApplicationIncumbentStays(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	h.start(t)
	h.cloud.nextWatch(t)
	r := testReadsReload(t, h)
	h.changed.take()
	const newcomer = "elsewhere/a.yaml"

	testRegDirPut(t, h, newcomer, testRegDirApp("t", "a", "prod", "moved", "a"))
	r.tick(t)
	testReadsUnchanged(t, h)
	if got := h.source(t, "prod", "prod/t/a").Source.Git.Path; got != "a" {
		t.Errorf("prod/t/a path = %q, want the incumbent's a", got)
	}
	testRegDirLeftOut(t, h.r.RegistrationFiles(), newcomer, `source ID "prod/t/a" is already used by applications/prod/t/a.yaml`)

	testRegDirRemove(t, h, "applications/prod/t/a.yaml")
	r.tick(t)
	w := h.git.nextWatch(t)
	if len(w.sources) != 1 || w.sources[0].ID != "prod/t/a" || w.sources[0].Git.Path != "moved" {
		t.Errorf("git list = %+v, want prod/t/a at moved", w.sources)
	}
	if f := testRegDirReadsFile(t, h, newcomer); !f.InForce() {
		t.Errorf("%s = %+v, want in force", newcomer, f)
	}
	if got := h.source(t, "prod", "prod/t/a").Source.Git.Path; got != "moved" {
		t.Errorf("prod/t/a path = %q, want moved", got)
	}
}

func TestRegDirReadsEnvironmentRemovedAndRestored(t *testing.T) {
	h := testReadsSetup(t, testRegistrations([]string{"dev", "prod"}, fakeApp("a", "prod"), fakeApp("d", "dev")))
	h.start(t)
	h.cloud.nextWatch(t)
	r := testReadsReload(t, h)
	h.changed.take()
	const env = "environments/dev.yaml"
	content := testRegDirRead(t, h, env)

	testRegDirRemove(t, h, env)
	r.tick(t)
	if _, err := h.r.View("dev"); !errors.Is(err, inputs.ErrUnknownEnvironment) {
		t.Errorf("View(dev) error = %v, want ErrUnknownEnvironment", err)
	}
	if got := h.changed.take(); !slices.Contains(got, "dev") {
		t.Errorf("Changed(%q), want dev", got)
	}
	testRegDirLeftOut(t, h.r.RegistrationFiles(), "applications/dev/t/d.yaml", `environment "dev" is not in force`)

	testRegDirPut(t, h, env, content)
	r.tick(t)
	if got := h.r.Environments(); !slices.Equal(got, []string{"dev", "prod"}) {
		t.Errorf("Environments() = %q, want dev and prod", got)
	}
	if got := testReadsViewIDs(h.view(t, "dev")); !slices.Equal(got, []model.SourceID{"dev/t/d"}) {
		t.Errorf("View(dev) sources = %q, want dev/t/d", got)
	}
	testRegDirInForce(t, h.r.RegistrationFiles(), env, "applications/dev/t/d.yaml")
}

func TestRegDirReadsEnvironmentEditedToInvalid(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	h.start(t)
	h.cloud.nextWatch(t)
	r := testReadsReload(t, h)
	h.changed.take()

	testRegDirPut(t, h, "environments/prod.yaml", testRegDirBadEnv)
	r.tick(t)

	testReadsUnchanged(t, h)
	files := h.r.RegistrationFiles()
	if f := testRegDirFile(t, files, "environments/prod.yaml"); f.Refused == "" || !f.InForce() {
		t.Errorf("environments/prod.yaml = %+v, want refused and still in force", f)
	}
	testRegDirInForce(t, files, "applications/prod/t/a.yaml")
}

func TestRegDirReadsApplicationRemoved(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod"), fakeApp("b", "prod")))
	h.start(t)
	r := testReadsReload(t, h)

	testRegDirRemove(t, h, "applications/prod/t/b.yaml")
	r.tick(t)
	if got := h.git.nextWatch(t).ids(); !slices.Equal(got, []model.SourceID{"prod/t/a"}) {
		t.Errorf("git list = %q, want prod/t/a", got)
	}
	if got := testRegDirPaths(h.r.RegistrationFiles()); slices.Contains(got, "applications/prod/t/b.yaml") {
		t.Errorf("files = %q still list the removed file", got)
	}
}

func TestRegDirReadsEnvironmentCommentEdit(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	h.start(t)
	h.cloud.nextWatch(t)
	r := testReadsReload(t, h)
	h.changed.take()

	testRegDirPut(t, h, "environments/prod.yaml", "# owned by the platform team\n"+testRegDirRead(t, h, "environments/prod.yaml"))
	r.tick(t)

	testReadsUnchanged(t, h)
	h.cloud.noWatch(t)
	if got := h.logs.named("registrations reloaded"); len(got) != 0 {
		t.Errorf("reload logged for a comment edit: %v", got)
	}
}

func TestRegDirReadsFolderGoneAndBack(t *testing.T) {
	good := testReadsProd(fakeApp("a", "prod"))
	h := testReadsSetup(t, good)
	h.start(t)
	h.cloud.nextWatch(t)
	r := testReadsReload(t, h)
	h.changed.take()

	if err := os.RemoveAll(h.path); err != nil {
		t.Fatal(err)
	}
	r.tick(t)
	r.tick(t)
	if got := h.logs.named("registrations folder unreadable"); len(got) != 1 {
		t.Errorf(`"registrations folder unreadable" records = %v, want one`, got)
	}
	testReadsUnchanged(t, h)

	fakeWriteRegistrations(t, h.path, good)
	r.tick(t)
	testReadsUnchanged(t, h)
	if got := h.logs.named("registrations reloaded"); len(got) != 0 {
		t.Errorf("reload logged for the same content: %v", got)
	}
}

func TestRegDirReadsFilesSortedAndCopied(t *testing.T) {
	yaml := testRegistrations([]string{"prod", "dev"}, fakeApp("a", "prod"), fakeApp("d", "dev"))
	h := testReadsSetup(t, yaml)
	testRegDirPut(t, h, "Z/bad.yaml", testRegDirBadEnv)
	h.open(t)

	first := h.r.RegistrationFiles()
	want := []string{"Z/bad.yaml", "applications/dev/t/d.yaml", "applications/prod/t/a.yaml", "environments/dev.yaml", "environments/prod.yaml"}
	if got := testRegDirPaths(first); !slices.Equal(got, want) {
		t.Fatalf("paths = %q, want %q", got, want)
	}
	kept := slices.Clone(first)
	for i := range first {
		first[i] = inputs.RegistrationFile{Path: "scribbled", Refused: "x"}
	}
	if got := h.r.RegistrationFiles(); !reflect.DeepEqual(got, kept) {
		t.Errorf("after changing the returned slice: %+v, want %+v", got, kept)
	}

	s := testServiceSetup(t, yaml)
	testRegDirWrite(t, s.path, map[string]string{"Z/bad.yaml": testRegDirBadEnv})
	svc := s.open(t)
	if got := svc.RegistrationFiles(); !reflect.DeepEqual(got, kept) {
		t.Errorf("Service.RegistrationFiles() = %+v, want %+v", got, kept)
	}
}

// testRegDirListed returns the entry of path in RegistrationFiles and whether
// it is listed.
func testRegDirListed(h *testReadsHarness, path string) (inputs.RegistrationFile, bool) {
	for _, f := range h.r.RegistrationFiles() {
		if f.Path == path {
			return f, true
		}
	}
	return inputs.RegistrationFile{}, false
}

// testRegDirRefusedCount counts the "registration file refused" records of the
// file at full path.
func testRegDirRefusedCount(h *testReadsHarness, full string) int {
	n := 0
	for _, rec := range h.logs.named("registration file refused") {
		if rec.attrs["file"] == full {
			n++
		}
	}
	return n
}

// testRegDirLinkTo makes full a symlink to target, replacing what is there.
func testRegDirLinkTo(t *testing.T, target, full string) {
	t.Helper()
	if err := os.RemoveAll(full); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, full); err != nil {
		t.Fatal(err)
	}
}

// testRegDirStillDangling requires a.yaml to be listed refused, never valid, with
// n refusals logged and prod with prod/t/a alone still in force.
func testRegDirStillDangling(t *testing.T, h *testReadsHarness, n int) {
	t.Helper()
	full := filepath.Join(h.path, "a.yaml")
	if got := testRegDirRefusedCount(h, full); got != n {
		t.Errorf("refusals of a.yaml = %d, want %d: %v", got, n, h.logs.named("registration file refused"))
	}
	f, ok := testRegDirListed(h, "a.yaml")
	if !ok || f.Refused == "" || f.Kind != "" || f.Name != "" || f.InForce() {
		t.Errorf("a.yaml = %+v (listed %v), want listed, refused and never valid", f, ok)
	}
	testReadsUnchanged(t, h)
	if got := h.logs.named("registrations reloaded"); len(got) != 0 {
		t.Errorf("reload logged for an unreadable file: %v", got)
	}
}

func TestReadsReloadPersistentReadErrorLoggedOnce(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	h.start(t)
	r := testReadsReload(t, h)
	h.changed.take()
	full := filepath.Join(h.path, "a.yaml")

	testRegDirLinkTo(t, filepath.Join(h.path, "missing.yaml"), full)
	r.tick(t)
	r.tick(t)
	r.tick(t)
	testRegDirStillDangling(t, h, 1)

	// A symlink to itself reads another error, which is logged once more.
	testRegDirLinkTo(t, "a.yaml", full)
	r.tick(t)
	r.tick(t)
	r.tick(t)
	testRegDirStillDangling(t, h, 2)

	// Valid in between, then dangling again: the same error is new again.
	if err := os.Remove(full); err != nil {
		t.Fatal(err)
	}
	dev := "apiVersion: suiro/v1\nkind: Environment\nname: \"dev\"\n"
	if err := os.WriteFile(full, []byte(dev), 0o600); err != nil {
		t.Fatal(err)
	}
	r.tick(t)
	if f, ok := testRegDirListed(h, "a.yaml"); !ok || f.Refused != "" || !f.InForce() {
		t.Fatalf("a.yaml = %+v (listed %v), want in force", f, ok)
	}
	if got := h.r.Environments(); !slices.Equal(got, []string{"dev", "prod"}) {
		t.Fatalf("Environments() = %q, want dev and prod", got)
	}
	testRegDirLinkTo(t, filepath.Join(h.path, "missing.yaml"), full)
	r.tick(t)
	r.tick(t)
	r.tick(t)
	if got := testRegDirRefusedCount(h, full); got != 3 {
		t.Errorf("refusals of a.yaml = %d, want 3", got)
	}
	f, _ := testRegDirListed(h, "a.yaml")
	if f.Refused == "" || f.Name != "dev" || !f.InForce() {
		t.Errorf("a.yaml = %+v, want refused with dev kept in force", f)
	}
	if got := h.r.Environments(); !slices.Equal(got, []string{"dev", "prod"}) {
		t.Errorf("Environments() = %q; an unreadable file keeps its last valid version", got)
	}
}

func TestReadsReloadPersistentReadErrorAtStartLoggedOnce(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	full := filepath.Join(h.path, "a.yaml")
	testRegDirLinkTo(t, filepath.Join(h.path, "missing.yaml"), full)
	h.start(t)
	r := testReadsReload(t, h)
	h.changed.take()
	if got := testRegDirRefusedCount(h, full); got != 1 {
		t.Fatalf("refusals of a.yaml at start = %d, want 1", got)
	}

	r.tick(t)
	r.tick(t)
	r.tick(t)
	testRegDirStillDangling(t, h, 1)
	for _, rec := range h.logs.named("registration file refused") {
		if rec.level != slog.LevelError || rec.attrs["err"] == "" {
			t.Errorf("record = %v, want an Error with err", rec)
		}
	}
}

// testRegDirIdenticalTakeover puts a byte-identical copy of the incumbent file at
// newcomer, which must be left out with leftOut, then deletes the incumbent:
// on the next tick the newcomer is in force, Changed(prod) is called and the
// reload is logged.
func testRegDirIdenticalTakeover(t *testing.T, h *testReadsHarness, incumbent, newcomer, leftOut string) {
	t.Helper()
	h.start(t)
	r := testReadsReload(t, h)
	h.changed.take()
	data, err := os.ReadFile(filepath.Join(h.path, filepath.FromSlash(incumbent))) //nolint:gosec // a file of the test's own folder
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.path, filepath.FromSlash(newcomer)), data, 0o600); err != nil { //nolint:gosec // as above
		t.Fatal(err)
	}
	r.tick(t)

	if f, ok := testRegDirListed(h, incumbent); !ok || !f.InForce() {
		t.Errorf("%s = %+v (listed %v), want in force", incumbent, f, ok)
	}
	f, ok := testRegDirListed(h, newcomer)
	if !ok || f.InForce() || f.Refused != "" {
		t.Errorf("%s = %+v (listed %v), want valid and left out", newcomer, f, ok)
	}
	fakeContains(t, f.LeftOut, leftOut+" "+incumbent)
	testReadsUnchanged(t, h)
	if got := h.logs.named("registrations reloaded"); len(got) != 0 {
		t.Errorf("reload logged for a left-out newcomer: %v", got)
	}
	left := h.logs.named("registration left out")
	if len(left) != 1 || left[0].attrs["file"] != filepath.Join(h.path, filepath.FromSlash(newcomer)) {
		t.Errorf(`"registration left out" records = %v, want one for %s`, left, newcomer)
	}

	if err := os.Remove(filepath.Join(h.path, filepath.FromSlash(incumbent))); err != nil {
		t.Fatal(err)
	}
	r.tick(t)

	if _, ok := testRegDirListed(h, incumbent); ok {
		t.Errorf("%s is still listed after its deletion", incumbent)
	}
	if f, ok := testRegDirListed(h, newcomer); !ok || !f.InForce() || f.LeftOut != "" {
		t.Errorf("%s = %+v (listed %v), want in force", newcomer, f, ok)
	}
	if got := h.changed.take(); !slices.Contains(got, "prod") {
		t.Errorf("Changed(%q), want prod", got)
	}
	if got := h.logs.named("registrations reloaded"); len(got) != 1 {
		t.Errorf(`"registrations reloaded" records = %v, want one`, got)
	}
	if got := h.r.Environments(); !slices.Equal(got, []string{"prod"}) {
		t.Errorf("Environments() = %q, want prod", got)
	}
	if got := testReadsViewIDs(h.view(t, "prod")); !slices.Equal(got, []model.SourceID{"prod/t/a"}) {
		t.Errorf("View sources = %q, want prod/t/a", got)
	}
}

func TestReadsReloadIdenticalEnvironmentTakesOver(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	envs := filepath.Join(h.path, "environments")
	if err := os.Rename(filepath.Join(envs, "prod.yaml"), filepath.Join(envs, "a.yaml")); err != nil {
		t.Fatal(err)
	}
	testRegDirIdenticalTakeover(t, h, "environments/a.yaml", "environments/b.yaml", `environment "prod" is already declared by`)
}

func TestReadsReloadIdenticalApplicationTakesOver(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	testRegDirIdenticalTakeover(t, h, "applications/prod/t/a.yaml", "applications/prod/t/b.yaml", `source ID "prod/t/a" is already used by`)
}

// testRegDirGoneQuietly requires rel to be gone from RegistrationFiles after
// one tick, with prod and prod/t/a alone still in force, no Changed, no Watch and
// no "registrations reloaded".
func testRegDirGoneQuietly(t *testing.T, h *testReadsHarness, rel string) {
	t.Helper()
	if f, ok := testRegDirListed(h, rel); ok {
		t.Errorf("%s = %+v is still listed one tick after its deletion", rel, f)
	}
	testReadsUnchanged(t, h)
	testRegDirInForce(t, h.r.RegistrationFiles(), "environments/prod.yaml", "applications/prod/t/a.yaml")
	if got := h.logs.named("registrations reloaded"); len(got) != 0 {
		t.Errorf("reload logged for the deletion of %s: %v", rel, got)
	}
}

func TestReadsReloadRemovedRefusedFile(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	const bad = "teams/bad.yaml"
	testRegDirPut(t, h, bad, testRegDirBadEnv)
	h.start(t)
	r := testReadsReload(t, h)
	h.changed.take()
	r.tick(t)
	if f, ok := testRegDirListed(h, bad); !ok || f.Refused == "" || f.InForce() {
		t.Fatalf("%s = %+v (listed %v), want listed and refused", bad, f, ok)
	}

	testRegDirRemove(t, h, bad)
	r.tick(t)
	testRegDirGoneQuietly(t, h, bad)
}

func TestReadsReloadRemovedDanglingSymlink(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	testRegDirLinkTo(t, filepath.Join(h.path, "missing.yaml"), filepath.Join(h.path, "a.yaml"))
	h.start(t)
	r := testReadsReload(t, h)
	h.changed.take()
	r.tick(t)
	testRegDirStillDangling(t, h, 1)

	testRegDirRemove(t, h, "a.yaml")
	r.tick(t)
	testRegDirGoneQuietly(t, h, "a.yaml")
}

func TestReadsReloadRemovedLeftOutFile(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	h.start(t)
	h.cloud.nextWatch(t)
	r := testReadsReload(t, h)
	h.changed.take()
	const newcomer = "teams/prod.yaml"

	testRegDirPut(t, h, newcomer, testRegDirEnv("prod")+"cluster: {}\n")
	r.tick(t)
	testRegDirLeftOut(t, h.r.RegistrationFiles(), newcomer, `environment "prod" is already declared by environments/prod.yaml`)
	testReadsUnchanged(t, h)

	testRegDirRemove(t, h, newcomer)
	r.tick(t)
	testRegDirGoneQuietly(t, h, newcomer)
	h.cloud.noWatch(t)
	if got := testReadsViewIDs(h.view(t, "prod")); slices.Contains(got, "cluster/prod") {
		t.Errorf("View(prod) sources = %q hold the deleted newcomer's cluster/prod", got)
	}
}
