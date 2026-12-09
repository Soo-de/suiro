package app

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// testRegDirPut writes content at the slash-separated rel under dir.
func testRegDirPut(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func testRegDirNames(t *testing.T, r *testLiveRun) []string {
	t.Helper()
	var names []string
	for _, e := range r.environments(t) {
		names = append(names, e.Name)
	}
	return names
}

func TestRegDirLiveStartsWithAnInvalidFile(t *testing.T) {
	cfg := testLiveConfig(t, testLiveRegistrations("deploy"))
	testRegDirPut(t, cfg.Live.RegistrationsDir, "teams/broken.yaml", "apiVersion: suiro/v2\nkind: Environment\nname: \"other\"\n")
	r := testLiveStart(t, cfg)
	if got := testRegDirNames(t, r); !slices.Equal(got, []string{"lab"}) {
		t.Errorf("environments %q, want lab", got)
	}
	if err := r.stop(t); err != nil {
		t.Errorf("serveLive returned %v, want nil", err)
	}
}

func TestRegDirLiveFolderMissingNamesIt(t *testing.T) {
	cfg := testLiveConfig(t, testLiveRegistrations("deploy"))
	cfg.Live.RegistrationsDir = filepath.Join(t.TempDir(), "absent")
	err := testLiveNeverBinds(t, cfg)
	if want := fmt.Sprintf("registrations folder %q", cfg.Live.RegistrationsDir); !strings.Contains(err.Error(), want) {
		t.Errorf("error %q does not contain %s", err, want)
	}
}

func TestRegDirLiveAWSEnvironmentLeftOut(t *testing.T) {
	cfg := testLiveConfig(t, testLiveRegistrations("deploy"))
	testRegDirPut(t, cfg.Live.RegistrationsDir, "environments/prod.yaml",
		"apiVersion: suiro/v1\nkind: Environment\nname: \"prod\"\naws: {region: \"eu-central-1\", vpcID: \"vpc-1\"}\n")
	r := testLiveStart(t, cfg)
	if got := testRegDirNames(t, r); !slices.Equal(got, []string{"lab"}) {
		t.Errorf("environments %q, want lab alone", got)
	}
}
