package inputs_test

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
)

func TestLoadRegistrationsExample(t *testing.T) {
	r := testLoad(t, testExampleRegistrations)

	if got, want := r.Environments(), []string{"prod"}; !slices.Equal(got, want) {
		t.Errorf("Environments() = %q, want %q", got, want)
	}

	got := testSources(t, r, "prod", model.ClusterProfile{})
	want := []model.Source{
		{
			ID: "aws/prod", Kind: model.SourceAWS, Environment: "prod",
			AWS: &model.AWSSource{Region: "eu-central-1", VPCID: "vpc-0abc", ClusterName: "prod"},
		},
		{
			ID: "cluster/prod", Kind: model.SourceCluster, Environment: "prod",
			Cluster: &model.ClusterSource{},
		},
		{
			ID: "payments/payments-api", Kind: model.SourceGit, Environment: "prod",
			Owner: model.Owner{Team: "payments", Application: "payments-api"},
			Git: &model.GitSource{
				RepoURL:        "https://github.com/acme/payments",
				Path:           "deploy/chart",
				TargetRevision: "main",
				Render:         model.RenderHelm,
				Helm:           &model.HelmSource{ValueFiles: []string{"values-prod.yaml"}},
				Namespace:      "payments",
			},
		},
	}
	if len(got) != len(want) {
		t.Fatalf("Sources(prod) has IDs %q, want 3 sources", testSourceIDs(got))
	}
	for i := range want {
		if len(got[i].KeptTagKeys) != 0 {
			t.Errorf("%s: KeptTagKeys = %q, want none", got[i].ID, got[i].KeptTagKeys)
		}
		got[i].KeptTagKeys = nil
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Errorf("source %d:\n got %+v (git %+v, aws %+v)\nwant %+v (git %+v, aws %+v)",
				i, got[i], got[i].Git, got[i].AWS, want[i], want[i].Git, want[i].AWS)
		}
	}
	if p := r.Problems("prod"); p != nil {
		t.Errorf("Problems(prod) = %+v, want nil", p)
	}
}

func TestLoadRegistrationsInvalid(t *testing.T) {
	const (
		head = "apiVersion: suiro/v1\nkind: Registrations\n"
		repo = "https://github.com/acme/payments"
	)
	ex := testExampleRegistrations
	plain := testRegistrations([]string{"prod"}, testApp{"payments", "api", "prod", repo, "deploy", "payments"})
	ex2 := func(old, replacement string) func(*testing.T) string {
		return func(t *testing.T) string { return testReplace(t, ex, old, replacement) }
	}
	plain2 := func(old, replacement string) func(*testing.T) string {
		return func(t *testing.T) string { return testReplace(t, plain, old, replacement) }
	}
	text := func(s string) func(*testing.T) string {
		return func(*testing.T) string { return s }
	}
	repoURL := func(u string) func(*testing.T) string { return plain2(`"`+repo+`"`, `"`+u+`"`) }
	path := func(p string) func(*testing.T) string { return plain2(`path: "deploy"`, "path: "+p) }

	tests := []struct {
		name string
		yaml func(*testing.T) string
	}{
		{"apiVersion other than suiro/v1", ex2("suiro/v1", "suiro/v2")},
		{"apiVersion missing", ex2("apiVersion: suiro/v1\n", "")},
		{"kind other than Registrations", ex2("kind: Registrations", "kind: OwnershipRules")},
		{"kind missing", ex2("kind: Registrations\n", "")},
		{"two environments with one name", text(head + "environments:\n  - name: prod\n  - name: prod\n")},
		{"two environments with cluster set", text(head + "environments:\n  - {name: a, cluster: {}}\n  - {name: b, cluster: {}}\n")},
		{"undeclared environment", ex2("environment: prod", "environment: staging")},
		{"team/name used twice", text(testRegistrations([]string{"prod"},
			testApp{"payments", "api", "prod", repo, "a", "a"},
			testApp{"payments", "api", "prod", repo, "b", "b"}))},
		{"team/name used twice in different environments", text(testRegistrations([]string{"dev", "prod"},
			testApp{"payments", "api", "dev", repo, "a", "a"},
			testApp{"payments", "api", "prod", repo, "b", "b"}))},

		{"team missing", ex2("    team: payments\n", "")},
		{"name missing", ex2("  - name: payments-api\n    team: payments\n", "  - team: payments\n")},
		{"repoURL missing", ex2("      repoURL: https://github.com/acme/payments\n", "")},
		{"targetRevision missing", ex2("      targetRevision: main\n", "")},
		{"render missing", plain2(", render: plain", "")},
		{"destination.namespace missing", ex2("{namespace: payments}", "{}")},
		{"team empty", plain2(`team: "payments"`, `team: ""`)},
		{"name empty", plain2(`- name: "api"`, `- name: ""`)},

		{"render jsonnet", plain2("render: plain", "render: jsonnet")},
		{"helm with render plain", plain2("render: plain", "render: plain, helm: {valueFiles: [v.yaml]}")},
		{"absolute path", path(`"/abs"`)},
		{"path with ..", path(`"a/../b"`)},
		{"path is ..", path(`".."`)},
		{"path with a backslash", path(`'a\b'`)},
		{"valueFiles with ..", ex2("[values-prod.yaml]", `["../v.yaml"]`)},
		{"valueFiles absolute", ex2("[values-prod.yaml]", `["/v.yaml"]`)},
		{"valueFiles with a backslash", ex2("[values-prod.yaml]", `['a\v.yaml']`)},
		{"second valueFiles entry with ..", ex2("[values-prod.yaml]", `[values-prod.yaml, "a/../v.yaml"]`)},

		{"repoURL http", repoURL("http://github.com/a/b")},
		{"repoURL without scheme", repoURL("github.com/a/b")},
		{"repoURL without name", repoURL("https://github.com/a")},

		{"team with a slash", plain2(`team: "payments"`, `team: "pay/ments"`)},
		{"name with a slash", plain2(`- name: "api"`, `- name: "a/pi"`)},
		{"empty environment name", text(head + "environments:\n  - name: \"\"\n")},
		{"environment name with a slash", text(head + "environments:\n  - name: a/b\n")},
		{"application aws/prod beside the aws source", text(testReplace(t,
			testReplace(t, ex, "team: payments\n", "team: aws\n"), "name: payments-api", "name: prod"))},
		{"application cluster/prod beside the cluster source", text(testReplace(t,
			testReplace(t, ex, "team: payments\n", "team: cluster\n"), "name: payments-api", "name: prod"))},

		{"unknown field under helm", ex2("valueFiles:", "valuesFiles:")},
		{"unknown field at the top", text(ex + "extra: true\n")},
		{"unknown field in an environment", ex2("    cluster: {}\n", "    cluster: {}\n    region: x\n")},
		{"duplicate key in one mapping", ex2("      targetRevision: main\n", "      targetRevision: main\n      targetRevision: dev\n")},
		{"duplicate top-level key", text(ex + "kind: Registrations\n")},
		{"two documents", text(ex + "---\n" + ex)},
		{"a second document of another shape", text(ex + "---\nfoo: bar\n")},
		{"empty file", text("")},
		{"only a comment", text("# nothing\n")},
		{"over 1 MiB", text(ex + "#" + strings.Repeat("x", 1<<20) + "\n")},
		{"not YAML", text("{[ not yaml\n\t:")},
		{"a scalar", text("hello\n")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := tt.yaml(t)
			r, err := inputs.LoadRegistrations([]byte(data))
			if !errors.Is(err, inputs.ErrInvalidRegistrations) {
				t.Fatalf("error = %v, want one matching ErrInvalidRegistrations", err)
			}
			if r != nil {
				t.Errorf("a rejected file still returned registrations")
			}
		})
	}
}

func TestLoadRegistrationsReportsEveryViolation(t *testing.T) {
	const repo = "https://github.com/acme/payments"
	data := testRegistrations([]string{"prod"},
		testApp{"payments", "first-offender", "prod", repo, "/abs", "a"},
		testApp{"payments", "second-offender", "prod", "http://github.com/a/b", "b", "b"},
		testApp{"payments", "third-offender", "undeclared-env", repo, "c", "c"})

	_, err := inputs.LoadRegistrations([]byte(data))
	if !errors.Is(err, inputs.ErrInvalidRegistrations) {
		t.Fatalf("error = %v, want one matching ErrInvalidRegistrations", err)
	}
	// The contract fixes no wording, so an item may be named by its
	// application name or by its index in the list.
	msg := err.Error()
	last := -1
	for _, names := range [][]string{
		{"first-offender", "applications[0]"},
		{"second-offender", "applications[1]"},
		{"third-offender", "applications[2]"},
	} {
		at := -1
		for _, n := range names {
			if i := strings.Index(msg, n); i >= 0 && (at < 0 || i < at) {
				at = i
			}
		}
		if at < 0 {
			t.Errorf("error does not name %q: %s", names[0], msg)
			continue
		}
		if at < last {
			t.Errorf("violations are not in file order: %s", msg)
		}
		last = at
	}
}

func TestLoadRegistrationsAccepted(t *testing.T) {
	const repo = "https://github.com/acme/payments"
	one := testRegistrations([]string{"prod"}, testApp{"payments", "api", "prod", repo, "deploy", "payments"})

	t.Run("environments without applications, sorted", func(t *testing.T) {
		r := testLoad(t, "apiVersion: suiro/v1\nkind: Registrations\nenvironments:\n  - name: zeta\n  - name: alpha\n  - name: mid\n")
		if got, want := r.Environments(), []string{"alpha", "mid", "zeta"}; !slices.Equal(got, want) {
			t.Errorf("Environments() = %q, want %q", got, want)
		}
		if got := testSources(t, r, "zeta", model.ClusterProfile{}); len(got) != 0 {
			t.Errorf("Sources(zeta) = %q, want none", testSourceIDs(got))
		}
		if p := r.Problems("zeta"); p != nil {
			t.Errorf("Problems(zeta) = %+v, want nil", p)
		}
	})

	paths := []struct{ name, written, want string }{
		{"omitted", "", "."},
		{"empty", `path: "", `, "."},
		{"dot", `path: ".", `, "."},
		{"dot slash and trailing slash", `path: "./deploy/", `, "deploy"},
		{"double slash", `path: "a//b", `, "a/b"},
		{"dots inside a segment name", `path: "a/..b", `, "a/..b"},
	}
	for _, tt := range paths {
		t.Run("path "+tt.name, func(t *testing.T) {
			r := testLoad(t, testReplace(t, one, `path: "deploy", `, tt.written))
			got := testSources(t, r, "prod", model.ClusterProfile{})
			if len(got) != 1 || got[0].Git == nil {
				t.Fatalf("Sources = %+v, want one git source", got)
			}
			if got[0].Git.Path != tt.want {
				t.Errorf("Path = %q, want %q", got[0].Git.Path, tt.want)
			}
		})
	}

	t.Run("repoURL kept as written", func(t *testing.T) {
		const url = "https://GitHub.com/Acme/Payments.git"
		r := testLoad(t, testReplace(t, one, repo, url))
		got := testSources(t, r, "prod", model.ClusterProfile{})
		if len(got) != 1 || got[0].Git == nil || got[0].Git.RepoURL != url {
			t.Errorf("Sources = %+v, want repoURL %q", got, url)
		}
	})

	for _, render := range []model.RenderKind{model.RenderPlain, model.RenderKustomize, model.RenderHelm} {
		t.Run("render "+string(render), func(t *testing.T) {
			r := testLoad(t, testReplace(t, one, "render: plain", "render: "+string(render)))
			got := testSources(t, r, "prod", model.ClusterProfile{})
			if len(got) != 1 || got[0].Git == nil || got[0].Git.Render != render || got[0].Git.Helm != nil {
				t.Errorf("Sources = %+v, want render %s without helm", got, render)
			}
		})
	}

	t.Run("helm release name and parameters", func(t *testing.T) {
		r := testLoad(t, testReplace(t, one, "render: plain",
			`render: helm, helm: {releaseName: rel, valueFiles: [a.yaml, env/b.yaml], parameters: [{name: z, value: "1"}, {name: a, value: "2", forceString: true}]}`))
		got := testSources(t, r, "prod", model.ClusterProfile{})
		want := &model.HelmSource{
			ReleaseName: "rel",
			ValueFiles:  []string{"a.yaml", "env/b.yaml"},
			Parameters:  []model.HelmParameter{{Name: "z", Value: "1"}, {Name: "a", Value: "2", ForceString: true}},
		}
		if len(got) != 1 || got[0].Git == nil || !reflect.DeepEqual(got[0].Git.Helm, want) {
			t.Fatalf("Sources = %+v, want helm %+v", got, want)
		}
	})

	t.Run("document markers around one document", func(t *testing.T) {
		testLoad(t, "---\n"+one+"---\n")
	})

	t.Run("exactly 1 MiB", func(t *testing.T) {
		data := one + "#" + strings.Repeat("x", 1<<20-len(one)-2) + "\n"
		if len(data) != 1<<20 {
			t.Fatalf("fixture is %d bytes", len(data))
		}
		testLoad(t, data)
	})
}

func TestSourcesByEnvironment(t *testing.T) {
	const repo = "https://github.com/acme/payments"
	data := testRegistrations([]string{"dev", "prod"},
		testApp{"web", "front", "prod", repo, "front", "front"},
		testApp{"payments", "worker", "dev", repo, "worker", "worker"},
		testApp{"payments", "api", "prod", repo, "api", "api"})
	r := testLoad(t, data)

	for env, want := range map[string][]model.SourceID{
		"prod": {"payments/api", "web/front"},
		"dev":  {"payments/worker"},
	} {
		got := testSources(t, r, env, model.ClusterProfile{})
		if ids := testSourceIDs(got); !slices.Equal(ids, want) {
			t.Errorf("Sources(%s) = %q, want %q", env, ids, want)
		}
		for _, s := range got {
			if s.Environment != env {
				t.Errorf("%s: Environment = %q, want %q", s.ID, s.Environment, env)
			}
		}
	}

	for _, env := range []string{"staging", "", "Prod"} {
		got, err := r.Sources(env, model.ClusterProfile{})
		if !errors.Is(err, inputs.ErrUnknownEnvironment) {
			t.Errorf("Sources(%q) error = %v, want one matching ErrUnknownEnvironment", env, err)
		}
		if len(got) != 0 {
			t.Errorf("Sources(%q) = %q beside the error", env, testSourceIDs(got))
		}
		if p := r.Problems(env); p != nil {
			t.Errorf("Problems(%q) = %+v, want nil", env, p)
		}
	}
}

func TestSourcesKeptTagKeys(t *testing.T) {
	r := testLoad(t, testExampleRegistrations)
	profile := model.ClusterProfile{KeptTagKeys: []string{"b", "a", "a"}}
	got := testSources(t, r, "prod", profile)

	if len(got) != 3 {
		t.Fatalf("Sources = %q, want 3", testSourceIDs(got))
	}
	for _, s := range got {
		var want []string
		if s.Kind == model.SourceAWS {
			want = []string{"a", "b"}
		}
		if !slices.Equal(s.KeptTagKeys, want) {
			t.Errorf("%s: KeptTagKeys = %q, want %q", s.ID, s.KeptTagKeys, want)
		}
	}
	if want := []string{"b", "a", "a"}; !slices.Equal(profile.KeptTagKeys, want) {
		t.Errorf("the caller's profile changed to %q", profile.KeptTagKeys)
	}
}

func TestRegistrationsAreImmutable(t *testing.T) {
	data := []byte(testExampleRegistrations)
	r, err := inputs.LoadRegistrations(data)
	if err != nil {
		t.Fatal(err)
	}
	want := testSources(t, testLoad(t, testExampleRegistrations), "prod", model.ClusterProfile{})

	clear(data)
	first := testSources(t, r, "prod", model.ClusterProfile{})
	for _, s := range first {
		if s.AWS != nil {
			s.AWS.Region = "changed"
		}
		if s.Git != nil {
			s.Git.Path = "changed"
			if s.Git.Helm != nil && len(s.Git.Helm.ValueFiles) > 0 {
				s.Git.Helm.ValueFiles[0] = "changed"
			}
		}
	}
	clear(first)
	if envs := r.Environments(); len(envs) > 0 {
		envs[0] = "changed"
	}

	if got := r.Environments(); !slices.Equal(got, []string{"prod"}) {
		t.Errorf("Environments() = %q after the caller changed a result", got)
	}
	if got := testSources(t, r, "prod", model.ClusterProfile{}); !reflect.DeepEqual(got, want) {
		t.Errorf("Sources changed after the caller changed a result:\n got %+v\nwant %+v", got, want)
	}
}

func TestRegistrationOverlap(t *testing.T) {
	const (
		repo  = "https://github.com/acme/payments"
		other = "https://github.com/acme/other"
	)
	app := func(name, url, path, namespace string) testApp {
		return testApp{"t", name, "prod", url, path, namespace}
	}
	type warning struct {
		subject, message string
	}
	tests := []struct {
		name string
		apps []testApp
		want []warning
	}{
		{"nothing shared", []testApp{app("a", repo, "a", "a"), app("b", repo, "b", "b")}, nil},
		{"same path in different repositories", []testApp{app("a", repo, "deploy", "a"), app("b", other, "deploy", "b")}, nil},
		{
			"same repository path, URLs and paths written differently",
			[]testApp{
				app("b", "https://GitHub.com/Acme/Payments.git", "./deploy/", "b"),
				app("a", repo, "deploy", "a"),
			},
			[]warning{
				{"t/a", "same repository path as t/b"},
				{"t/b", "same repository path as t/a"},
			},
		},
		{
			"shared namespace",
			[]testApp{app("b", other, "b", "shared"), app("a", repo, "a", "shared")},
			[]warning{
				{"t/a", "same namespace as t/b"},
				{"t/b", "same namespace as t/a"},
			},
		},
		{
			"path and namespace at once",
			[]testApp{app("a", repo, "deploy", "shared"), app("b", repo, "deploy", "shared")},
			[]warning{
				{"t/a", "same repository path as t/b; same namespace as t/b"},
				{"t/b", "same repository path as t/a; same namespace as t/a"},
			},
		},
		{
			"three on one namespace",
			[]testApp{app("c", repo, "c", "shared"), app("a", repo, "a", "shared"), app("b", repo, "b", "shared")},
			[]warning{
				{"t/a", "same namespace as t/b, t/c"},
				{"t/b", "same namespace as t/a, t/c"},
				{"t/c", "same namespace as t/a, t/b"},
			},
		},
		{
			"path with one, namespace with another",
			[]testApp{app("c", other, "c", "shared"), app("b", repo, "deploy", "b"), app("a", repo, "deploy", "shared")},
			[]warning{
				{"t/a", "same repository path as t/b; same namespace as t/c"},
				{"t/b", "same repository path as t/a"},
				{"t/c", "same namespace as t/a"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := testLoad(t, testRegistrations([]string{"prod"}, tt.apps...))
			got := r.Problems("prod")
			if tt.want == nil {
				if got != nil {
					t.Fatalf("Problems = %+v, want nil", got)
				}
				return
			}
			var have []warning
			for _, p := range got {
				if p.Reason != model.ReasonRegistrationOverlap {
					t.Errorf("Reason = %q, want %q", p.Reason, model.ReasonRegistrationOverlap)
				}
				have = append(have, warning{p.Subject, p.Message})
			}
			if !slices.Equal(have, tt.want) {
				t.Errorf("Problems:\n got %q\nwant %q", have, tt.want)
			}
		})
	}
}

func TestRegistrationOverlapStaysInItsEnvironment(t *testing.T) {
	const repo = "https://github.com/acme/payments"
	r := testLoad(t, testRegistrations([]string{"dev", "prod", "test"},
		testApp{"t", "dev-api", "dev", repo, "deploy", "payments"},
		testApp{"t", "prod-api", "prod", repo, "deploy", "payments"},
		testApp{"t", "test-a", "test", repo, "x", "x"},
		testApp{"t", "test-b", "test", repo, "x", "y"}))

	for _, env := range []string{"dev", "prod"} {
		if got := r.Problems(env); got != nil {
			t.Errorf("Problems(%s) = %+v, want nil", env, got)
		}
	}
	got := r.Problems("test")
	if len(got) != 2 || got[0].Subject != "t/test-a" || got[1].Subject != "t/test-b" {
		t.Errorf("Problems(test) = %+v, want one for t/test-a and one for t/test-b", got)
	}
}

func TestRegistrationsSizeBoundary(t *testing.T) {
	pad := func(n int) string {
		base := testExampleRegistrations + "#"
		return base + strings.Repeat("x", n-len(base)-1) + "\n"
	}
	if got := pad(1 << 20); len(got) != 1<<20 {
		t.Fatalf("fixture is %d bytes", len(got))
	}
	if _, err := inputs.LoadRegistrations([]byte(pad(1 << 20))); err != nil {
		t.Errorf("exactly 1 MiB: %v", err)
	}
	if _, err := inputs.LoadRegistrations([]byte(pad(1<<20 + 1))); !errors.Is(err, inputs.ErrInvalidRegistrations) {
		t.Errorf("1 MiB + 1 byte: error = %v, want ErrInvalidRegistrations", err)
	}
}

func TestRegistrationProblemsBelongToTheCaller(t *testing.T) {
	const repo = "https://github.com/acme/payments"
	r := testLoad(t, testRegistrations([]string{"prod"},
		testApp{"t", "a", "prod", repo, "deploy", "ns"},
		testApp{"t", "b", "prod", repo, "deploy", "ns"}))
	// Expected values are fixed here, not taken from Problems.
	want := []struct{ subject, message string }{
		{"t/a", "same repository path as t/b; same namespace as t/b"},
		{"t/b", "same repository path as t/a; same namespace as t/a"},
	}
	check := func(when string) {
		t.Helper()
		got := r.Problems("prod")
		if len(got) != len(want) {
			t.Fatalf("%s: Problems = %+v, want %d", when, got, len(want))
		}
		for i, w := range want {
			if got[i].Subject != w.subject || got[i].Message != w.message {
				t.Errorf("%s: Problems[%d] = %q %q, want %q %q", when, i, got[i].Subject, got[i].Message, w.subject, w.message)
			}
		}
	}
	check("before")
	first := r.Problems("prod")
	for i := range first {
		first[i].Message = "changed"
		first[i].Subject = "changed"
	}
	first = append(first[:0], model.Problem{Subject: "appended"})
	_ = first
	check("after the caller changed a result")
}
