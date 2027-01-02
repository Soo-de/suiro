package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

const (
	wantAPIPath  = "applications/lab/payments/api.yaml"
	wantCopyPath = "z/copy.yaml"
)

// wantAppFile is a valid Application file of environment lab.
func wantAppFile(team, name, env string) string {
	return fmt.Sprintf("apiVersion: suiro/v1\nkind: Application\nname: %q\nteam: %q\nenvironment: %q\n"+
		"source: {repoURL: \"https://github.com/acme/payments\", path: a, targetRevision: main, render: plain}\n"+
		"destination: {namespace: payments}\n", name, team, env)
}

func wantNoRender(file string) string { return strings.Replace(file, ", render: plain", "", 1) }

func (r *testLiveRun) wantRegistrations(t *testing.T) api.RegistrationList {
	t.Helper()
	var l api.RegistrationList
	if err := json.Unmarshal(r.get(t, "listRegistrations", "/api/v1/registrations", http.StatusOK), &l); err != nil {
		t.Fatal(err)
	}
	return l
}

// wantReload releases the reload wait until done holds for the list.
func (r *testLiveRun) wantReload(t *testing.T, what string, done func(api.RegistrationList) bool) api.RegistrationList {
	t.Helper()
	var l api.RegistrationList
	r.clock.fireUntil(t, inputs.QuietPeriod, what, func() bool {
		l = r.wantRegistrations(t)
		return done(l)
	})
	return l
}

func wantItem(l api.RegistrationList, path string) api.Registration {
	for _, it := range l.Items {
		if it.Path == path {
			return it
		}
	}
	return api.Registration{}
}

// wantEntry checks one item; every string of reason must be in its Reason,
// and no reason argument means it must be empty.
func wantEntry(t *testing.T, l api.RegistrationList, want api.Registration, reason ...string) {
	t.Helper()
	got := wantItem(l, want.Path)
	text := got.Reason
	got.Reason = ""
	if got != want {
		t.Errorf("%s = %+v, want %+v", want.Path, got, want)
	}
	if len(reason) == 0 && text != "" || len(reason) > 0 && text == "" {
		t.Errorf("%s: reason = %q, want %q", want.Path, text, reason)
	}
	for _, part := range reason {
		if !strings.Contains(text, part) {
			t.Errorf("%s: reason %q does not contain %q", want.Path, text, part)
		}
	}
}

func wantReg(path, kind, name, team, env string, state api.RegistrationState, earlier bool) api.Registration {
	return api.Registration{
		Path: path, Kind: kind, Name: name, Team: team, Environment: env,
		State: state, EarlierInForce: earlier,
	}
}

// wantSources is the source list of lab.
func (r *testLiveRun) wantSources(t *testing.T) api.SourceList {
	t.Helper()
	var l api.SourceList
	if err := json.Unmarshal(r.get(t, "listSources", "/api/v1/environments/lab/sources", http.StatusOK), &l); err != nil {
		t.Fatal(err)
	}
	return l
}

func TestContractRegistrationsLive(t *testing.T) {
	cfg := testLiveConfig(t, testLiveRegistrations("deploy/api"))
	dir := cfg.Live.RegistrationsDir
	testRegDirPut(t, dir, "x/broken.yaml", wantNoRender(wantAppFile("shop", "front", "lab")))
	testRegDirPut(t, dir, "x/ghost.yaml", wantAppFile("shop", "ghost", "ghost"))
	testRegDirPut(t, dir, "environments/cloud.yaml",
		"apiVersion: suiro/v1\nkind: Environment\nname: cloud\naws: {region: eu-central-1, vpcID: vpc-1}\n")
	r := testLiveStart(t, cfg)

	const app, env = model.ApplicationFileKind, model.EnvironmentFileKind
	lab := wantReg("environments/lab.yaml", env, "lab", "", "lab", api.RegistrationInForce, false)
	apiOK := wantReg(wantAPIPath, app, "api", "payments", "lab", api.RegistrationInForce, false)

	l := r.wantRegistrations(t)
	paths := make([]string, 0, len(l.Items))
	for _, it := range l.Items {
		paths = append(paths, it.Path)
	}
	if want := []string{
		wantAPIPath, "environments/cloud.yaml", "environments/lab.yaml", "x/broken.yaml", "x/ghost.yaml",
	}; !slices.Equal(paths, want) {
		t.Fatalf("paths = %q, want %q", paths, want)
	}
	if l.FolderError != "" {
		t.Errorf("folderError = %q, want none", l.FolderError)
	}
	wantEntry(t, l, lab)
	wantEntry(t, l, apiOK)
	wantEntry(t, l, wantReg("x/broken.yaml", app, "front", "shop", "lab", api.RegistrationRefused, false), "render")
	wantEntry(t, l, wantReg("x/ghost.yaml", app, "ghost", "shop", "ghost", api.RegistrationLeftOut, false), "ghost")
	wantEntry(t, l, wantReg("environments/cloud.yaml", env, "cloud", "", "cloud", api.RegistrationRefused, false), "")

	sources := r.wantSources(t)
	if len(sources.Items) != 1 || sources.Items[0].Team != "payments" || sources.Items[0].Application != "api" {
		t.Errorf("sources = %+v, want the one entry of payments/api", sources.Items)
	}
	if len(sources.Collectors) != 1 || sources.Collectors[0].Name != "git-collector" {
		t.Errorf("collectors = %+v, want git-collector alone", sources.Collectors)
	}

	// The broken file is fixed.
	testRegDirPut(t, dir, "x/broken.yaml", wantAppFile("shop", "front", "lab"))
	l = r.wantReload(t, "the fixed file", func(l api.RegistrationList) bool {
		return wantItem(l, "x/broken.yaml").State == api.RegistrationInForce
	})
	wantEntry(t, l, wantReg("x/broken.yaml", app, "front", "shop", "lab", api.RegistrationInForce, false))

	// A valid file is edited into a broken one naming another application.
	testRegDirPut(t, dir, wantAPIPath, wantNoRender(wantAppFile("other", "renamed", "lab")))
	l = r.wantReload(t, "the broken edit", func(l api.RegistrationList) bool {
		return wantItem(l, wantAPIPath).State == api.RegistrationRefused
	})
	wantEntry(t, l, wantReg(wantAPIPath, app, "api", "payments", "lab", api.RegistrationRefused, true), "render")
	ids := []model.SourceID{}
	for _, s := range r.wantSources(t).Items {
		ids = append(ids, s.ID)
	}
	if want := []model.SourceID{"lab/payments/api", "lab/shop/front"}; !slices.Equal(ids, want) {
		t.Errorf("sources = %q, want %q", ids, want)
	}
	testRegDirPut(t, dir, wantAPIPath, wantAppFile("payments", "api", "lab"))
	r.wantReload(t, "the restored file", func(l api.RegistrationList) bool {
		return wantItem(l, wantAPIPath).State == api.RegistrationInForce
	})

	// A second file for the same application: left out, broken, fixed, and in
	// force once the first is gone.
	testRegDirPut(t, dir, wantCopyPath, wantAppFile("payments", "api", "lab"))
	l = r.wantReload(t, "the copy", func(l api.RegistrationList) bool { return wantItem(l, wantCopyPath).Path != "" })
	left := wantReg(wantCopyPath, app, "api", "payments", "lab", api.RegistrationLeftOut, false)
	wantEntry(t, l, apiOK)
	wantEntry(t, l, left, wantAPIPath)

	testRegDirPut(t, dir, wantCopyPath, wantNoRender(wantAppFile("payments", "api", "lab")))
	l = r.wantReload(t, "the broken copy", func(l api.RegistrationList) bool {
		return wantItem(l, wantCopyPath).State == api.RegistrationRefused
	})
	wantEntry(t, l, wantReg(wantCopyPath, app, "api", "payments", "lab", api.RegistrationRefused, false), "render")

	testRegDirPut(t, dir, wantCopyPath, wantAppFile("payments", "api", "lab"))
	l = r.wantReload(t, "the fixed copy", func(l api.RegistrationList) bool {
		return wantItem(l, wantCopyPath).State == api.RegistrationLeftOut
	})
	wantEntry(t, l, left, wantAPIPath)

	if err := os.Remove(filepath.Join(dir, filepath.FromSlash(wantAPIPath))); err != nil {
		t.Fatal(err)
	}
	l = r.wantReload(t, "the copy to take over", func(l api.RegistrationList) bool {
		return wantItem(l, wantCopyPath).State == api.RegistrationInForce
	})
	wantEntry(t, l, wantReg(wantCopyPath, app, "api", "payments", "lab", api.RegistrationInForce, false))

	// The folder cannot be read, then can again.
	before := r.wantRegistrations(t)
	if err := os.Rename(dir, dir+".away"); err != nil {
		t.Fatal(err)
	}
	l = r.wantReload(t, "folderError", func(l api.RegistrationList) bool { return l.FolderError != "" })
	if !slices.Equal(l.Items, before.Items) {
		t.Errorf("items = %+v, want those before the failure %+v", l.Items, before.Items)
	}
	if err := os.Rename(dir+".away", dir); err != nil {
		t.Fatal(err)
	}
	r.wantReload(t, "folderError to clear", func(l api.RegistrationList) bool { return l.FolderError == "" })
}

func TestContractRegistrationsBundleMode(t *testing.T) {
	b := testutil.NewBundle("lab").
		Git(testBundleSourcesRead(t, "payments/api", 0), "payments").
		Build(t)
	srv, _ := testServerStart(t, testServerFS(t, map[string]model.Bundle{"lab.json": b}))

	resp, err := srv.Client().Get(srv.URL + "/api/v1/registrations")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(body)); resp.StatusCode != http.StatusOK || got != `{"items":[]}` {
		t.Errorf("registrations = %d %s, want 200 and an empty list", resp.StatusCode, got)
	}
	var sources map[string]any
	testServerGet(t, srv, "listSources", "/api/v1/environments/lab/sources", &sources)
	if c, ok := sources["collectors"]; ok {
		t.Errorf("bundle mode has collectors %v", c)
	}
}

func TestContractRegistrationsEmptyFolder(t *testing.T) {
	cfg := testLiveConfig(t, testLiveRegistrations("deploy/api"))
	cfg.Live.RegistrationsDir = t.TempDir()
	r := testLiveStart(t, cfg)
	body := r.get(t, "listRegistrations", "/api/v1/registrations", http.StatusOK)
	if got := strings.TrimSpace(string(body)); got != `{"items":[]}` {
		t.Errorf("body = %s, want an empty list", got)
	}
}

// wantSecretCase is one registration file holding a marker, and what its
// refusal must still name.
type wantSecretCase struct {
	name, content, marker string
	// has must all be in the reason; any, when set, at least one.
	has, any []string
}

// wantSecretCases plants a marker, built at run time, in each kind of value
// that must not be repeated.
func wantSecretCases() []wantSecretCase {
	m := strings.Join([]string{"zqv", "xmk", "wjp", "fhg"}, "")
	n := strings.Join([]string{"9182", "7364", "5546"}, "")
	const repo = `"https://github.com/acme/payments"`
	const valid = "apiVersion: suiro/v1\nkind: Application\nname: sec\nteam: payments\nenvironment: lab\n" +
		"source:\n  repoURL: " + repo + "\n  path: a\n  targetRevision: main\n  render: plain\n" +
		"destination: {namespace: payments}\n"
	with := func(old, replacement string) string { return strings.Replace(valid, old, replacement, 1) }
	url := func(u string) string { return with(repo, `"`+u+`"`) }
	helm := func(lines string) string { return with("render: plain\n", "render: helm\n  helm:\n"+lines) }
	base := "https://github.com/acme/" + m
	cred := "https://bot:" + m + "@example.com/values.yaml"

	c := func(name, content string, has []string, anyOf ...string) wantSecretCase {
		return wantSecretCase{name: name, content: content, marker: m, has: has, any: anyOf}
	}
	number := c("unquoted number parameter",
		helm("    parameters:\n      - name: a.b\n        value: "+n+"\n"), []string{"value"})
	number.marker = n
	repoURL := []string{"repoURL"}
	return []wantSecretCase{
		c("repoURL leading space", url(" "+base), repoURL),
		c("repoURL trailing space", url(base+" "), repoURL),
		c("repoURL user info", url("https://bot:"+m+"@github.com/acme/x"), repoURL),
		c("repoURL bad port", url("https://github.com:"+m+"/acme/x"), repoURL),
		c("repoURL bad host", url("https://%zz"+m+"/acme/x"), repoURL),
		c("repoURL bad character", url(base+`\u0001`), repoURL),
		c("value starting with a star", with("targetRevision: main", "targetRevision: *"+m), nil,
			"anchor", "alias", "yaml", "YAML"),
		c("tag that does not fit", with("targetRevision: main", "targetRevision: !!int "+m), nil,
			"tag", "int", "yaml", "YAML"),
		c("duplicate key, secret value", with("  path: a\n", "  path: "+m+"\n  path: "+m+"x\n"), nil,
			"duplicate", "already", "twice", "more than once"),
		c("duplicate key, secret key", with("  path: a\n", "  path: a\n  "+m+"1: a\n  "+m+"1: b\n"), nil,
			"duplicate", "already", "twice", "more than once"),
		c("mapping as a key", with("  path: a\n", "  path: a\n  ? {"+m+": 1}\n  : 2\n"), nil,
			"key", "yaml", "YAML"),
		c("anchor containing itself", with("targetRevision: main", "targetRevision: &"+m+" [*"+m+"]"), nil,
			"anchor", "alias", "yaml", "YAML"),
		c("parameter trailing space",
			helm("    parameters:\n      - name: a.b\n        value: \""+m+" \"\n"), []string{"value"}),
		number,
		c("value file with credentials and a space", helm("    valueFiles: [\""+cred+" \"]\n"), []string{"valueFiles"}),
		c("value file with ..", helm("    valueFiles: [\"https://bot:"+m+"@example.com/../v.yaml\"]\n"),
			[]string{"valueFiles"}),
		c("field name holding a URL", with("  path: a\n", "  path: a\n  \"https://bot:"+m+"@example.com/x\": 1\n"),
			[]string{"source"}, "field"),
		c("field name with digits", with("  path: a\n", "  path: a\n  "+m+"42: 1\n"),
			[]string{"source"}, "field"),
	}
}

// wantClean fails t when text holds the marker, whole or cut short.
func wantClean(t *testing.T, where, text, marker string) {
	t.Helper()
	if strings.Contains(strings.ToLower(text), marker[:6]) {
		t.Errorf("%s repeats the marker: %s", where, text)
	}
}

// The API, the log and the CLI give the same reason for a refused file, and
// none of them repeats a possible secret.
func TestContractSecretsAreNotRepeated(t *testing.T) {
	cases := wantSecretCases()
	cfg := testLiveConfig(t, testLiveRegistrations("deploy/api"))
	for i, c := range cases {
		testRegDirPut(t, cfg.Live.RegistrationsDir, fmt.Sprintf("x/%02d.yaml", i), c.content)
	}
	r := testLiveStart(t, cfg)
	body := r.get(t, "listRegistrations", "/api/v1/registrations", http.StatusOK)
	l := r.wantRegistrations(t)
	r.log.mu.Lock()
	logged := r.log.buf.String()
	r.log.mu.Unlock()
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(logged), "\n") {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		records = append(records, rec)
	}

	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := fmt.Sprintf("x/%02d.yaml", i)
			got := wantItem(l, path)
			if got.State != api.RegistrationRefused || got.Reason == "" {
				t.Fatalf("%s = %+v, want refused with a reason\n%s", path, got, c.content)
			}
			for _, part := range c.has {
				if !strings.Contains(got.Reason, part) {
					t.Errorf("reason %q does not name %q", got.Reason, part)
				}
			}
			if len(c.any) > 0 && !slices.ContainsFunc(c.any, func(s string) bool { return strings.Contains(got.Reason, s) }) {
				t.Errorf("reason %q names none of %q", got.Reason, c.any)
			}
			wantClean(t, "the API reason", got.Reason, c.marker)

			inLog := false
			for _, rec := range records {
				for _, v := range rec {
					if s, ok := v.(string); ok && strings.Contains(s, got.Reason) {
						inLog = true
					}
				}
			}
			if !inLog {
				t.Errorf("no log record carries the reason %q", got.Reason)
			}

			folder, registrations, _ := testDirTwoApps(t)
			testRegDirPut(t, registrations, path, c.content)
			res := testDirRun(t, folder, registrations)
			wantNoResult(t, res)
			if !strings.Contains(res.stderr, got.Reason) {
				t.Errorf("CLI stderr %q does not give the reason %q", res.stderr, got.Reason)
			}
			wantClean(t, "the CLI error", res.stderr, c.marker)
		})
	}
	for _, c := range cases {
		wantClean(t, "the log ("+c.name+")", logged, c.marker)
		wantClean(t, "the response ("+c.name+")", string(body), c.marker)
	}
}
