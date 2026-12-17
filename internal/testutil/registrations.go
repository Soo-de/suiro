package testutil

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/Soo-de/suiro/internal/model"
)

// WriteRegistrations writes fixture into dir as a registrations folder: each
// environment to environments/<name>.yaml and each application to
// applications/<environment>/<team>/<name>.yaml. The fixture has the shape of a list file,
// with environments and applications lists; its apiVersion and kind are
// ignored. Each file is written through a hidden temporary file and renamed,
// so a concurrent scan never sees it half written. Afterwards every
// non-hidden regular file under dir that this call did not write is removed,
// so dir holds exactly the fixture. It fails t on a fixture that does not
// decode, on an empty or "/"-holding name, team or environment, and on two
// records with one path.
func WriteRegistrations(t testing.TB, dir, fixture string) {
	t.Helper()
	var f struct {
		APIVersion   string                  `json:"apiVersion"`
		Kind         string                  `json:"kind"`
		Environments []model.EnvironmentSpec `json:"environments"`
		Applications []model.ApplicationSpec `json:"applications"`
	}
	if err := yaml.UnmarshalStrict([]byte(fixture), &f); err != nil {
		t.Fatalf("WriteRegistrations: decode the fixture: %v", err)
	}
	written := map[string]bool{}
	write := func(rel string, v any) {
		t.Helper()
		if written[rel] {
			t.Fatalf("WriteRegistrations: two records at %s", rel)
		}
		written[rel] = true
		data, err := yaml.Marshal(v)
		if err != nil {
			t.Fatalf("WriteRegistrations: encode %s: %v", rel, err)
		}
		full := filepath.Join(dir, filepath.FromSlash(rel))
		folder := filepath.Dir(full)
		if err := os.MkdirAll(folder, 0o750); err != nil {
			t.Fatal(err)
		}
		tmp := filepath.Join(folder, "."+filepath.Base(full)+".tmp")
		if err := os.WriteFile(tmp, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, full); err != nil {
			t.Fatal(err)
		}
	}
	checkName := func(field, value string) {
		t.Helper()
		if value == "" || strings.Contains(value, "/") {
			t.Fatalf("WriteRegistrations: %s %q is empty or holds a \"/\"", field, value)
		}
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, e := range f.Environments {
		checkName("environment name", e.Name)
		write("environments/"+e.Name+".yaml", model.EnvironmentFile{
			APIVersion: model.FileAPIVersion, Kind: model.EnvironmentFileKind, EnvironmentSpec: e,
		})
	}
	for _, a := range f.Applications {
		checkName("environment", a.Environment)
		checkName("team", a.Team)
		checkName("application name", a.Name)
		write("applications/"+a.Environment+"/"+a.Team+"/"+a.Name+".yaml", model.ApplicationFile{
			APIVersion: model.FileAPIVersion, Kind: model.ApplicationFileKind, ApplicationSpec: a,
		})
	}
	var stale []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == dir {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		if !written[filepath.ToSlash(rel)] {
			stale = append(stale, p)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WriteRegistrations: clear %s: %v", dir, err)
	}
	for _, p := range stale {
		if err := os.Remove(p); err != nil {
			t.Fatalf("WriteRegistrations: clear %s: %v", dir, err)
		}
	}
}
