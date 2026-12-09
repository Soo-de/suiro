package inputs_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/inputs"
)

func TestRegDirNestedFolderRead(t *testing.T) {
	r, files := testRegDirLoad(t, map[string]string{
		"applications/a/b/c.yaml": testRegDirEnv("deep"),
	})
	if got := r.Environments(); !slices.Equal(got, []string{"deep"}) {
		t.Errorf("Environments() = %q, want deep", got)
	}
	if got := testRegDirPaths(files); !slices.Equal(got, []string{"applications/a/b/c.yaml"}) {
		t.Errorf("paths = %q", got)
	}
}

func TestRegDirOnlyYAMLRead(t *testing.T) {
	invalid := "apiVersion: suiro/v1\nkind: Registrations\n"
	r, files := testRegDirLoad(t, map[string]string{
		"x.yml":      testRegDirEnv("yml"),
		"README.md":  invalid,
		"CODEOWNERS": invalid,
		"x.json":     invalid,
		"x.yaml.bak": invalid,
		"X.YAML":     invalid,
	})
	if got := testRegDirPaths(files); !slices.Equal(got, []string{"x.yml"}) {
		t.Errorf("paths = %q, want x.yml alone", got)
	}
	if got := r.Environments(); !slices.Equal(got, []string{"yml"}) {
		t.Errorf("Environments() = %q, want yml", got)
	}
}

func TestRegDirHiddenSkippedAndSymlinkFollowed(t *testing.T) {
	dir := t.TempDir()
	testRegDirWrite(t, dir, map[string]string{
		".x.yaml":       testRegDirEnv("hidden"),
		".git/a.yaml":   testRegDirEnv("git"),
		"..data/a.yaml": testRegDirEnv("data"),
	})
	// The ConfigMap layout: a visible key is a symlink into the hidden folder.
	if err := os.Symlink(filepath.Join("..data", "a.yaml"), filepath.Join(dir, "a.yaml")); err != nil {
		t.Fatal(err)
	}
	r, files, err := inputs.LoadRegistrationsFolder(os.DirFS(dir))
	if err != nil {
		t.Fatalf("LoadRegistrationsFolder: %v", err)
	}
	if got := testRegDirPaths(files); !slices.Equal(got, []string{"a.yaml"}) {
		t.Errorf("paths = %q, want a.yaml alone", got)
	}
	if f := testRegDirFile(t, files, "a.yaml"); !f.InForce() || f.Name != "data" {
		t.Errorf("a.yaml = %+v, want environment data in force", f)
	}
	if got := r.Environments(); !slices.Equal(got, []string{"data"}) {
		t.Errorf("Environments() = %q, want data", got)
	}
}

func TestRegDirSymlinkedFolderNotDescended(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	testRegDirWrite(t, outside, map[string]string{"env.yaml": testRegDirEnv("outside")})
	testRegDirWrite(t, dir, map[string]string{"environments/prod.yaml": testRegDirEnv("prod")})
	if err := os.Symlink(outside, filepath.Join(dir, "linked")); err != nil {
		t.Fatal(err)
	}
	// A folder link named like a YAML file is not read either.
	if err := os.Symlink(outside, filepath.Join(dir, "linked.yaml")); err != nil {
		t.Fatal(err)
	}
	r, files, err := inputs.LoadRegistrationsFolder(os.DirFS(dir))
	if err != nil {
		t.Fatalf("LoadRegistrationsFolder: %v", err)
	}
	if got := testRegDirPaths(files); !slices.Equal(got, []string{"environments/prod.yaml"}) {
		t.Errorf("paths = %q", got)
	}
	if got := r.Environments(); !slices.Equal(got, []string{"prod"}) {
		t.Errorf("Environments() = %q, want prod", got)
	}
}

func TestRegDirDanglingSymlinkRefused(t *testing.T) {
	dir := t.TempDir()
	testRegDirWrite(t, dir, map[string]string{"environments/prod.yaml": testRegDirEnv("prod")})
	if err := os.Symlink(filepath.Join(dir, "absent.yaml"), filepath.Join(dir, "a.yaml")); err != nil {
		t.Fatal(err)
	}
	r, files, err := inputs.LoadRegistrationsFolder(os.DirFS(dir))
	if err != nil {
		t.Fatalf("LoadRegistrationsFolder: %v", err)
	}
	f := testRegDirFile(t, files, "a.yaml")
	if f.Refused == "" || f.Kind != "" || f.Name != "" || f.InForce() {
		t.Errorf("a.yaml = %+v, want refused with no record", f)
	}
	if got := r.Environments(); !slices.Equal(got, []string{"prod"}) {
		t.Errorf("Environments() = %q, want prod", got)
	}
}

func TestRegDirFolderErrors(t *testing.T) {
	t.Run("missing folder", func(t *testing.T) {
		_, _, err := inputs.LoadRegistrationsFolder(os.DirFS(filepath.Join(t.TempDir(), "absent")))
		if !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("error = %v, want it to wrap os.ErrNotExist", err)
		}
	})
	t.Run("regular file", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "file.yaml")
		if err := os.WriteFile(file, []byte(testRegDirEnv("x")), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := inputs.LoadRegistrationsFolder(os.DirFS(file)); err == nil {
			t.Error("error = nil, want one for a regular file")
		}
	})
	t.Run("empty folder", func(t *testing.T) {
		r, files, err := inputs.LoadRegistrationsFolder(os.DirFS(t.TempDir()))
		if err != nil {
			t.Fatalf("error = %v, want none", err)
		}
		if r == nil || len(r.Environments()) != 0 || len(files) != 0 {
			t.Errorf("Registrations %v, files %+v, want no environments and no files", r, files)
		}
	})
}

// testRegDirEntries makes a folder of n entries besides the root: one
// environment file and n-1 ignored files.
func testRegDirEntries(t *testing.T, n int) string {
	t.Helper()
	dir := t.TempDir()
	testRegDirWrite(t, dir, map[string]string{"env.yaml": testRegDirEnv("lab")})
	for i := 1; i < n; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%05d.txt", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestRegDirEntryLimit(t *testing.T) {
	if _, _, err := inputs.LoadRegistrationsFolder(os.DirFS(testRegDirEntries(t, 10001))); err == nil || !strings.Contains(err.Error(), "10000") {
		t.Errorf("10,001 entries: error = %v, want one naming 10000", err)
	}
	r, _, err := inputs.LoadRegistrationsFolder(os.DirFS(testRegDirEntries(t, 10000)))
	if err != nil {
		t.Fatalf("10,000 entries: %v", err)
	}
	if got := r.Environments(); !slices.Equal(got, []string{"lab"}) {
		t.Errorf("Environments() = %q, want lab", got)
	}
}

func TestRegDirListSorted(t *testing.T) {
	_, files := testRegDirLoad(t, map[string]string{
		"b.yaml":     testRegDirEnv("b"),
		"a-b/x.yaml": testRegDirEnv("ab"),
		"a/z.yaml":   testRegDirEnv("az"),
		"C.yaml":     testRegDirEnv("cap"),
		"a.yaml":     testRegDirEnv("a"),
	})
	// Byte order: "-" (0x2d) < "." (0x2e) < "/" (0x2f) < "C" < "a" < "b".
	want := []string{"C.yaml", "a-b/x.yaml", "a.yaml", "a/z.yaml", "b.yaml"}
	if got := testRegDirPaths(files); !slices.Equal(got, want) {
		t.Errorf("paths = %q, want %q", got, want)
	}
}
