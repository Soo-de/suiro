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
		{
			Path: "applications/prod/payments/payments-api.yaml", Kind: model.ApplicationFileKind, Name: "prod/payments/payments-api",
			Identity: inputs.FileIdentity{Kind: model.ApplicationFileKind, Name: "payments-api", Team: "payments", Environment: "prod"},
		},
		{
			Path: "environments/prod.yaml", Kind: model.EnvironmentFileKind, Name: "prod",
			Identity: inputs.FileIdentity{Kind: model.EnvironmentFileKind, Name: "prod", Environment: "prod"},
		},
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

// testEnvProfileLoad loads prod with lines after its Environment file and
// returns its own profile, failing t when the file is refused.
func testEnvProfileLoad(t *testing.T, lines string) model.ClusterProfile {
	t.Helper()
	r, list := testRegDirLoad(t, map[string]string{"environments/prod.yaml": testRegDirEnv("prod") + lines})
	if f := testRegDirFile(t, list, "environments/prod.yaml"); f.Refused != "" || !f.InForce() {
		t.Fatalf("file = %+v, want in force\n%s", f, lines)
	}
	p, own := r.Profile("prod", model.ClusterProfile{CNI: "global"})
	if !own {
		t.Fatalf("Profile(prod) = %+v, false, want its own\n%s", p, lines)
	}
	return p
}

func TestEnvProfileRegistrationsProfile(t *testing.T) {
	global := model.ClusterProfile{CNI: "global", KeptTagKeys: []string{"g"}}
	r, _ := testRegDirLoad(t, map[string]string{
		"environments/own.yaml":   testRegDirEnv("own") + "profile: {podSecurityGroups: on}\n",
		"environments/empty.yaml": testRegDirEnv("empty") + "profile: {}\n",
		"environments/none.yaml":  testRegDirEnv("none"),
	})
	tests := []struct {
		env  string
		want model.ClusterProfile
		own  bool
	}{
		{"own", model.ClusterProfile{PodSecurityGroups: model.ToggleOn}, true},
		{"empty", model.ClusterProfile{}, true},
		{"none", global, false},
		{"undeclared", global, false},
	}
	for _, tt := range tests {
		got, own := r.Profile(tt.env, global)
		if own != tt.own || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("Profile(%q) = %#v, %t, want %#v, %t", tt.env, got, own, tt.want, tt.own)
		}
	}
	if got, own := r.Profile("none", model.ClusterProfile{}); own || !reflect.DeepEqual(got, model.ClusterProfile{}) {
		t.Errorf("Profile(none, zero) = %#v, %t", got, own)
	}
}

func TestEnvProfileRegistrationReadsAsTheProfileFile(t *testing.T) {
	const fields = `cni: vpc-cni
networkPolicyEnforcement: "on"
networkPolicyMode: strict
podSecurityGroups: "off"
externalSNAT: false
excludeSNATCIDRs: [10.50.0.0/16]
customNetworking: true
ephemeralPorts: {protocol: tcp, from: 1024, to: 65535}
nodeGroups:
  - name: general
    subnets: [subnet-a]
    securityGroups: [sg-a]
    labels: {pool: general}
    taints: [{key: k, value: v, effect: NoSchedule}]
podCIDRs: [10.244.0.0/16]
ipBlockAppliesToPods: ""
notInternet: [203.0.114.0/24]
privateNetworks: [{name: office, prefixes: [10.1.0.0/16]}]
linkLocalNetworks: [{name: imds, prefixes: [169.254.169.254/32]}]
namespaceLabels: {payments: {tier: backend}}
keptTagKeys: [b, a, a]
`
	got := testEnvProfileLoad(t, "profile:\n  "+strings.ReplaceAll(strings.TrimSuffix(fields, "\n"), "\n", "\n  ")+"\n")
	if want := testProfile(t, fields); !reflect.DeepEqual(got, want) {
		t.Errorf("profile:\n got %+v\nwant %+v", got, want)
	}
	// Surrounding white space is refused outside profile only.
	got = testEnvProfileLoad(t, "profile: {cni: \" calico \"}\n")
	if want := testProfile(t, "cni: \" calico \"\n"); !reflect.DeepEqual(got, want) {
		t.Errorf("padded text: %+v, want %+v", got, want)
	}
}

func TestEnvProfileRegistrationToggles(t *testing.T) {
	fields := map[string]func(model.ClusterProfile) model.Toggle{
		"networkPolicyEnforcement": func(p model.ClusterProfile) model.Toggle { return p.NetworkPolicyEnforcement },
		"podSecurityGroups":        func(p model.ClusterProfile) model.Toggle { return p.PodSecurityGroups },
		"externalSNAT":             func(p model.ClusterProfile) model.Toggle { return p.ExternalSNAT },
		"customNetworking":         func(p model.ClusterProfile) model.Toggle { return p.CustomNetworking },
		"ipBlockAppliesToPods":     func(p model.ClusterProfile) model.Toggle { return p.IPBlockAppliesToPods },
	}
	spellings := map[string]model.Toggle{
		"on": model.ToggleOn, "off": model.ToggleOff, "true": model.ToggleOn, "false": model.ToggleOff,
		"yes": model.ToggleOn, "no": model.ToggleOff, `"on"`: model.ToggleOn, `"off"`: model.ToggleOff,
		`""`: model.ToggleUnknown,
	}
	for field, get := range fields {
		t.Run(field, func(t *testing.T) {
			for written, want := range spellings {
				list := ""
				if field == "externalSNAT" && want == model.ToggleOff {
					list = ", excludeSNATCIDRs: []"
				}
				if got := get(testEnvProfileLoad(t, "profile: {"+field+": "+written+list+"}\n")); got != want {
					t.Errorf("%s gives %q, want %q", written, got, want)
				}
			}
		})
	}
}

func TestEnvProfileRegistrationExclusionList(t *testing.T) {
	for _, accepted := range []string{
		"{externalSNAT: off, excludeSNATCIDRs: []}", "{externalSNAT: off, excludeSNATCIDRs: [10.50.0.0/16]}",
		"{externalSNAT: on}", `{externalSNAT: ""}`, "{excludeSNATCIDRs: [10.50.0.0/16]}",
	} {
		testEnvProfileLoad(t, "profile: "+accepted+"\n")
	}
	for _, refused := range []string{"{externalSNAT: off}", "{externalSNAT: false, excludeSNATCIDRs: null}"} {
		testRegDirRefused(t, map[string]string{"x.yaml": testRegDirEnv("x") + "profile: " + refused + "\n"}, "x.yaml",
			"profile: "+testExclusionMessage)
	}
}

func TestEnvProfileRegistrationRefused(t *testing.T) {
	cases := map[string]string{
		"unknown field":             "{podCidr: [10.0.0.0/8]}",
		"unknown nested field":      "{ephemeralPorts: {protocol: tcp, from: 1, to: 2, extra: 3}}",
		"sources":                   "{sources: {cni: admin}}",
		"Sources":                   "{Sources: {cni: admin}}",
		"SOURCES":                   "{SOURCES: {}}",
		"CIDR /33":                  "{podCIDRs: [10.0.0.0/33]}",
		"empty CIDR":                `{notInternet: [""]}`,
		"bad mode":                  "{networkPolicyMode: loose}",
		"bad toggle":                "{networkPolicyEnforcement: maybe}",
		"quoted true":               `{customNetworking: "true"}`,
		"null toggle":               "{externalSNAT: null}",
		"duplicate network name":    "{privateNetworks: [{name: a, prefixes: [10.1.0.0/16]}, {name: a, prefixes: [10.2.0.0/16]}]}",
		"bad network name":          "{privateNetworks: [{name: Office VPN, prefixes: [10.1.0.0/16]}]}",
		"link-local prefix outside": "{linkLocalNetworks: [{name: imds, prefixes: [10.0.0.0/8]}]}",
		"ephemeral from above to":   "{ephemeralPorts: {protocol: tcp, from: 2, to: 1}}",
		"not a mapping":             "[cni]",
		"a text":                    "calico",
	}
	for name, written := range cases {
		t.Run(name, func(t *testing.T) {
			testRegDirRefused(t, map[string]string{"x.yaml": testRegDirEnv("x") + "profile: " + written + "\n"},
				"x.yaml", "profile: ")
		})
	}
	t.Run("duplicate key", func(t *testing.T) {
		testRegDirRefused(t, map[string]string{"x.yaml": testRegDirEnv("x") + "profile: {cni: a, cni: b}\n"}, "x.yaml")
	})
	for _, written := range []string{"", " null", " ~"} {
		t.Run("empty"+written, func(t *testing.T) {
			testRegDirRefused(t, map[string]string{"x.yaml": testRegDirEnv("x") + "profile:" + written + "\n"}, "x.yaml",
				"profile: the profile is empty; write {} for all unknown, or leave it out")
		})
	}
}

func TestEnvProfileRegistrationFieldNamesAreExact(t *testing.T) {
	for name, c := range testEnvProfileMisspeltCases() {
		t.Run(name, func(t *testing.T) {
			testRegDirRefused(t, map[string]string{"x.yaml": testRegDirEnv("x") + "profile: " + c.profile + "\n"},
				"x.yaml", "profile: ", c.name)
		})
	}
}

// testEnvProfileRefusedOutside requires content to be refused naming name, a
// field outside profile.
func testEnvProfileRefusedOutside(t *testing.T, content, name string) {
	t.Helper()
	f := testRegDirRefused(t, map[string]string{
		"environments/prod.yaml": testRegDirEnv("prod"),
		"x.yaml":                 content,
	}, "x.yaml", name)
	if strings.Contains(f.Refused, "profile: ") {
		t.Errorf("Refused %q blames the inside of profile", f.Refused)
	}
}

func TestEnvProfileEnvironmentFileFieldNamesAreExact(t *testing.T) {
	const aws = "aws: {region: eu-central-1, vpcID: vpc-1}\n"
	env := testRegDirEnv("x")
	cases := map[string]struct{ content, name string }{
		"Profile":                  {env + "Profile: {cni: calico}\n", "Profile"},
		"PROFILE":                  {env + "PROFILE: {}\n", "PROFILE"},
		"Profile empty":            {env + "Profile:\n", "Profile"},
		"Profile invalid":          {env + "Profile: {networkPolicyMode: loose}\n", "Profile"},
		"Profile beside":           {env + "profile: {}\nProfile: {cni: calico}\n", "Profile"},
		"Name":                     {strings.Replace(env, "name:", "Name:", 1), "Name"},
		"Name beside":              {env + "Name: y\n", "Name"},
		"Kind beside":              {env + "Kind: Environment\n", "Kind"},
		"APIVersion beside":        {env + "APIVersion: suiro/v1\n", "APIVersion"},
		"AWS":                      {env + strings.Replace(aws, "aws:", "AWS:", 1), "AWS"},
		"nested vpcId":             {env + strings.Replace(aws, "vpcID", "vpcId", 1), "vpcId"},
		"nested Region beside":     {env + strings.Replace(aws, "vpcID", "Region: eu-west-1, vpcID", 1), "Region"},
		"Cluster":                  {env + "Cluster: {}\n", "Cluster"},
		"Profile beside a profile": {env + "profile: {cni: a}\nProfile: {cni: a}\n", "Profile"},
		"Kind only":                {strings.Replace(env, "kind:", "Kind:", 1), "Kind"},
		"APIVersion only":          {strings.Replace(env, "apiVersion:", "APIVersion:", 1), "APIVersion"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			testEnvProfileRefusedOutside(t, c.content, c.name)
		})
	}
}

func TestEnvProfileApplicationFileFieldNamesAreExact(t *testing.T) {
	app := testRegDirApp("t", "a", "prod", "a", "a")
	helm := strings.Replace(app, "render: plain", "render: helm, helm: {valueFiles: [v.yaml]}", 1)
	cases := map[string]struct{ base, old, new, name string }{
		"Profile":            {app, "kind:", "Profile: {}\nkind:", "Profile"},
		"Name":               {app, "name:", "Name:", "Name"},
		"Name beside":        {app, "team:", "Name: b\nteam:", "Name"},
		"Team":               {app, "team:", "Team:", "Team"},
		"Source":             {app, "source:", "Source:", "Source"},
		"nested RepoURL":     {app, "repoURL:", "RepoURL:", "RepoURL"},
		"nested path beside": {app, "path:", `Path: "b", path:`, "Path"},
		"nested render":      {app, "render:", "Render:", "Render"},
		"helm valuefiles":    {helm, "valueFiles", "valuefiles", "valuefiles"},
		"destination":        {app, "namespace:", "Namespace:", "Namespace"},
	}
	// The unchanged files load, so each refusal is the spelling's.
	for _, base := range []string{app, helm} {
		_, list := testRegDirLoad(t, map[string]string{"environments/prod.yaml": testRegDirEnv("prod"), "x.yaml": base})
		if f := testRegDirFile(t, list, "x.yaml"); !f.InForce() {
			t.Fatalf("base file = %+v, want in force", f)
		}
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			content := strings.Replace(c.base, c.old, c.new, 1)
			if content == c.base {
				t.Fatalf("%q is not in the base file", c.old)
			}
			testEnvProfileRefusedOutside(t, content, c.name)
		})
	}
}

func TestEnvProfileRefusalIsJoinedWithOtherRules(t *testing.T) {
	testRegDirRefused(t, map[string]string{"x.yaml": testRegDirEnv("aws") + "profile: {networkPolicyMode: loose}\n"},
		"x.yaml", `name "aws" is reserved`, "profile: ", "; ")
}

func TestEnvProfileApplicationFileHasNone(t *testing.T) {
	testRegDirRefused(t, map[string]string{
		"environments/prod.yaml": testRegDirEnv("prod"),
		"x.yaml":                 testRegDirApp("t", "a", "prod", "a", "a") + "profile: {}\n",
	}, "x.yaml", "profile")
}
