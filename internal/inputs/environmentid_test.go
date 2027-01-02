package inputs_test

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
)

// testEnvIDApp is an Application file of team and name in env that reads path.
func testEnvIDApp(env, team, name, path string) string {
	return testRegDirApp(team, name, env, path, name)
}

// Criterion 1: one team and name in two environments are both in force.
func TestEnvIDSameApplicationInTwoEnvironments(t *testing.T) {
	r, files := testRegDirLoad(t, map[string]string{
		"environments/demo.yaml":          testRegDirEnv("demo"),
		"environments/prod.yaml":          testRegDirEnv("prod"),
		"applications/demo/shop/web.yaml": testEnvIDApp("demo", "shop", "web", "deploy/demo"),
		"applications/prod/shop/web.yaml": testEnvIDApp("prod", "shop", "web", "deploy/prod"),
	})
	testRegDirInForce(t, files, "applications/demo/shop/web.yaml", "applications/prod/shop/web.yaml")
	for _, env := range []string{"demo", "prod"} {
		id := model.SourceID(env + "/shop/web")
		if f := testRegDirFile(t, files, "applications/"+env+"/shop/web.yaml"); f.Name != string(id) {
			t.Errorf("file name = %q, want %q", f.Name, id)
		}
		got := testSources(t, r, env, model.ClusterProfile{})
		if len(got) != 1 {
			t.Fatalf("Sources(%s) = %q, want %q alone", env, testSourceIDs(got), id)
		}
		s := got[0]
		if s.ID != id || s.Environment != env || s.Owner != (model.Owner{Team: "shop", Application: "web"}) {
			t.Errorf("Sources(%s) = %+v, want %s owned by shop/web", env, s, id)
		}
		if s.Git == nil || s.Git.Path != "deploy/"+env {
			t.Errorf("Sources(%s) git = %+v, want path deploy/%s", env, s.Git, env)
		}
		if p := r.Problems(env); len(p) != 0 {
			t.Errorf("Problems(%s) = %+v, want none", env, p)
		}
	}
}

// Criterion 2: the same pair twice in one environment conflicts, and the one in
// another environment stays.
func TestEnvIDConflictIsPerEnvironment(t *testing.T) {
	r, files := testRegDirLoad(t, map[string]string{
		"environments/demo.yaml": testRegDirEnv("demo"),
		"environments/prod.yaml": testRegDirEnv("prod"),
		"one.yaml":               testEnvIDApp("demo", "shop", "web", "one"),
		"two.yaml":               testEnvIDApp("demo", "shop", "web", "two"),
		"three.yaml":             testEnvIDApp("prod", "shop", "web", "three"),
	})
	testRegDirLeftOut(t, files, "one.yaml", `source ID "demo/shop/web" is also used by two.yaml`)
	testRegDirLeftOut(t, files, "two.yaml", `source ID "demo/shop/web" is also used by one.yaml`)
	testRegDirInForce(t, files, "three.yaml")
	if got := testRegDirSourceIDs(t, r, "demo"); len(got) != 0 {
		t.Errorf("Sources(demo) = %q, want none", got)
	}
	if got := testRegDirSourceIDs(t, r, "prod"); !slices.Equal(got, []model.SourceID{"prod/shop/web"}) {
		t.Errorf("Sources(prod) = %q, want prod/shop/web", got)
	}
}

// Criterion 3: aws and cluster are ordinary team names.
func TestEnvIDReservedNamesAsTeams(t *testing.T) {
	r, files := testRegDirLoad(t, map[string]string{
		"environments/prod.yaml": testRegDirEnv("prod") +
			"aws: {region: \"eu-central-1\", vpcID: \"vpc-1\"}\ncluster: {}\n",
		"a.yaml": testEnvIDApp("prod", "aws", "prod", "a"),
		"c.yaml": testEnvIDApp("prod", "cluster", "prod", "c"),
	})
	testRegDirInForce(t, files, "environments/prod.yaml", "a.yaml", "c.yaml")
	got := testRegDirSourceIDs(t, r, "prod")
	slices.Sort(got)
	want := []model.SourceID{"aws/prod", "cluster/prod", "prod/aws/prod", "prod/cluster/prod"}
	if !slices.Equal(got, want) {
		t.Errorf("Sources(prod) = %q, want %q", got, want)
	}
}

// Criterion 3: neither is an environment name.
func TestEnvIDReservedEnvironmentNames(t *testing.T) {
	for _, name := range []string{"aws", "cluster"} {
		t.Run(name, func(t *testing.T) {
			testRegDirRefused(t, map[string]string{"x.yaml": testRegDirEnv(name)}, "x.yaml",
				`name "`+name+`" is reserved`)
		})
	}
}

// testEnvIDValues are the text values of one helm Application file and of one
// Environment file, keyed by the field that holds them.
func testEnvIDValues() map[string]string {
	return map[string]string{
		"name": "web", "team": "shop", "environment": "prod",
		"repoURL": "https://github.com/acme/web", "path": "deploy/chart", "targetRevision": "main",
		"render": "helm", "releaseName": "rel", "valueFiles": "values.yaml",
		"parameterName": "image.tag", "parameterValue": "v1", "namespace": "shop",
		"envName": "prod", "region": "eu-central-1", "vpcID": "vpc-1", "clusterName": "eks",
		"apiVersion": "suiro/v1", "kind": "Application",
		"envAPIVersion": "suiro/v1", "envKind": "Environment",
	}
}

// testEnvIDFiles writes v into an Environment and an Application file. Go's
// quoting of spaces, tabs and newlines is also YAML's.
func testEnvIDFiles(v map[string]string) map[string]string {
	q := func(k string) string { return strconv.Quote(v[k]) }
	return map[string]string{
		"env.yaml": "apiVersion: " + q("envAPIVersion") + "\nkind: " + q("envKind") + "\nname: " + q("envName") + "\n" +
			"aws: {region: " + q("region") + ", vpcID: " + q("vpcID") + ", clusterName: " + q("clusterName") + "}\n",
		"app.yaml": "apiVersion: " + q("apiVersion") + "\nkind: " + q("kind") + "\n" +
			"name: " + q("name") + "\nteam: " + q("team") + "\nenvironment: " + q("environment") + "\n" +
			"source:\n  repoURL: " + q("repoURL") + "\n  path: " + q("path") + "\n" +
			"  targetRevision: " + q("targetRevision") + "\n  render: " + q("render") + "\n" +
			"  helm:\n    releaseName: " + q("releaseName") + "\n    valueFiles: [" + q("valueFiles") + "]\n" +
			"    parameters: [{name: " + q("parameterName") + ", value: " + q("parameterValue") + "}]\n" +
			"destination: {namespace: " + q("namespace") + "}\n",
	}
}

// testEnvIDLoad loads the two files holding v.
func testEnvIDLoad(t *testing.T, v map[string]string) (*inputs.Registrations, []inputs.RegistrationFile) {
	t.Helper()
	return testRegDirLoad(t, testEnvIDFiles(v))
}

// Criterion 6: a leading or trailing space, tab or newline is refused in every
// text field, naming the field and the value.
func TestEnvIDSurroundingSpaceRefused(t *testing.T) {
	// The unaltered files are valid, so a refusal below is the space's doing.
	_, files := testEnvIDLoad(t, testEnvIDValues())
	testRegDirInForce(t, files, "env.yaml", "app.yaml")

	named := map[string]string{ // key of testEnvIDValues: field the message names
		"name": "name", "team": "team", "environment": "environment", "repoURL": "repoURL",
		"path": "path", "targetRevision": "targetRevision", "render": "render",
		"releaseName": "releaseName", "valueFiles": "valueFiles", "parameterName": "name",
		"parameterValue": "value", "namespace": "namespace", "envName": "name",
		"region": "region", "vpcID": "vpcID", "clusterName": "clusterName",
		"apiVersion": "apiVersion", "kind": "kind",
		"envAPIVersion": "apiVersion", "envKind": "kind",
	}
	affix := map[string][2]string{
		"leading space": {" ", ""}, "trailing space": {"", " "}, "leading tab": {"\t", ""},
		"trailing tab": {"", "\t"}, "leading newline": {"\n", ""}, "trailing newline": {"", "\n"},
	}
	for key, field := range named {
		file := "app.yaml"
		if slices.Contains([]string{"envName", "region", "vpcID", "clusterName", "envAPIVersion", "envKind"}, key) {
			file = "env.yaml"
		}
		for what, a := range affix {
			t.Run(key+"/"+what, func(t *testing.T) {
				v := testEnvIDValues()
				v[key] = a[0] + v[key] + a[1]
				_, files := testEnvIDLoad(t, v)
				f := testRegDirFile(t, files, file)
				if f.Refused == "" || f.InForce() {
					t.Fatalf("%s = %+v, want %q refused", file, f, v[key])
				}
				want := strconv.Quote(v[key]) + " starts or ends with a space"
				// These values may be a secret by mistake, so their
				// refusal names the field alone.
				hidden := map[string]string{
					"repoURL": "repoURL", "valueFiles": "helm.valueFiles[0]",
					"parameterValue": "helm.parameters[0].value",
				}
				if name, ok := hidden[key]; ok {
					field, want = name, " starts or ends with a space"
					if value := testEnvIDValues()[key]; strings.Contains(f.Refused, value) {
						t.Errorf("Refused %q repeats the value of %s", f.Refused, name)
					}
				}
				for _, part := range strings.Split(f.Refused, "; ") {
					if before, _, ok := strings.Cut(part, want); ok && strings.Contains(before, field) {
						return
					}
				}
				t.Errorf("Refused %q, want a part %q after the field %q", f.Refused, want, field)
			})
		}
	}
}

// The refusal is logged too, so neither may repeat a parameter value.
func TestEnvIDRefusedParameterValueIsNotLogged(t *testing.T) {
	const marker = "marker-4f9c1a"
	v := testEnvIDValues()
	v["parameterValue"] = marker + " "
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	testRegDirPut(t, h, "teams/app.yaml", testEnvIDFiles(v)["app.yaml"])
	h.open(t)

	f := testRegDirReadsFile(t, h, "teams/app.yaml")
	if want := "helm.parameters[0].value starts or ends with a space"; !strings.Contains(f.Refused, want) {
		t.Errorf("Refused %q, want %q", f.Refused, want)
	}
	if len(h.logs.named("registration file refused")) != 1 {
		t.Fatalf("setup: records = %v, want one refusal", fakeAllRecords(h.logs))
	}
	for _, r := range fakeAllRecords(h.logs) {
		if strings.Contains(r.String(), marker) {
			t.Errorf("logged the parameter value: %v", r)
		}
	}
	if strings.Contains(f.Refused, marker) {
		t.Errorf("Refused %q repeats the parameter value", f.Refused)
	}
}

// Criterion 6: a value of white space alone starts with one.
func TestEnvIDBlankValueRefused(t *testing.T) {
	v := testEnvIDValues()
	v["path"] = "  "
	_, files := testEnvIDLoad(t, v)
	if f := testRegDirFile(t, files, "app.yaml"); !strings.Contains(f.Refused, `"  " starts or ends with a space`) {
		t.Errorf("app.yaml = %+v, want the blank path refused", f)
	}
}

// Criterion 6: an inner space is judged as before, and nothing is trimmed.
func TestEnvIDInnerSpaceKept(t *testing.T) {
	v := testEnvIDValues()
	v["team"], v["name"] = "on line", "web shop"
	v["path"], v["valueFiles"], v["parameterValue"] = "my deploy/chart", "my values.yaml", "a b"
	r, files := testEnvIDLoad(t, v)
	testRegDirInForce(t, files, "env.yaml", "app.yaml")
	for _, s := range testSources(t, r, "prod", model.ClusterProfile{}) {
		if s.Kind != model.SourceGit {
			continue
		}
		if s.ID != "prod/on line/web shop" || s.Git.Path != "my deploy/chart" ||
			s.Git.Helm == nil || !slices.Equal(s.Git.Helm.ValueFiles, []string{"my values.yaml"}) ||
			len(s.Git.Helm.Parameters) != 1 || s.Git.Helm.Parameters[0].Value != "a b" {
			t.Errorf("source = %+v, git %+v, want the values as written", s, s.Git)
		}
		return
	}
	t.Error("Sources(prod) holds no git source")
}
