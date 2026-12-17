package inputs_test

import (
	"errors"
	"reflect"
	"slices"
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
			ID: "prod/payments/payments-api", Kind: model.SourceGit, Environment: "prod",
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
}

func TestSourcesByEnvironment(t *testing.T) {
	const repo = "https://github.com/acme/payments"
	data := testRegistrations([]string{"dev", "prod"},
		testApp{"web", "front", "prod", repo, "front", "front"},
		testApp{"payments", "worker", "dev", repo, "worker", "worker"},
		testApp{"payments", "api", "prod", repo, "api", "api"})
	r := testLoad(t, data)

	for env, want := range map[string][]model.SourceID{
		"prod": {"prod/payments/api", "prod/web/front"},
		"dev":  {"dev/payments/worker"},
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
	r := testLoad(t, testExampleRegistrations)
	want := testSources(t, testLoad(t, testExampleRegistrations), "prod", model.ClusterProfile{})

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
				{"prod/t/a", "same repository path as prod/t/b"},
				{"prod/t/b", "same repository path as prod/t/a"},
			},
		},
		{
			"shared namespace",
			[]testApp{app("b", other, "b", "shared"), app("a", repo, "a", "shared")},
			[]warning{
				{"prod/t/a", "same namespace as prod/t/b"},
				{"prod/t/b", "same namespace as prod/t/a"},
			},
		},
		{
			"path and namespace at once",
			[]testApp{app("a", repo, "deploy", "shared"), app("b", repo, "deploy", "shared")},
			[]warning{
				{"prod/t/a", "same repository path as prod/t/b; same namespace as prod/t/b"},
				{"prod/t/b", "same repository path as prod/t/a; same namespace as prod/t/a"},
			},
		},
		{
			"three on one namespace",
			[]testApp{app("c", repo, "c", "shared"), app("a", repo, "a", "shared"), app("b", repo, "b", "shared")},
			[]warning{
				{"prod/t/a", "same namespace as prod/t/b, prod/t/c"},
				{"prod/t/b", "same namespace as prod/t/a, prod/t/c"},
				{"prod/t/c", "same namespace as prod/t/a, prod/t/b"},
			},
		},
		{
			"path with one, namespace with another",
			[]testApp{app("c", other, "c", "shared"), app("b", repo, "deploy", "b"), app("a", repo, "deploy", "shared")},
			[]warning{
				{"prod/t/a", "same repository path as prod/t/b; same namespace as prod/t/c"},
				{"prod/t/b", "same repository path as prod/t/a"},
				{"prod/t/c", "same namespace as prod/t/a"},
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
	if len(got) != 2 || got[0].Subject != "test/t/test-a" || got[1].Subject != "test/t/test-b" {
		t.Errorf("Problems(test) = %+v, want one for test/t/test-a and one for test/t/test-b", got)
	}
}

func TestRegistrationProblemsBelongToTheCaller(t *testing.T) {
	const repo = "https://github.com/acme/payments"
	r := testLoad(t, testRegistrations([]string{"prod"},
		testApp{"t", "a", "prod", repo, "deploy", "ns"},
		testApp{"t", "b", "prod", repo, "deploy", "ns"}))
	// Expected values are fixed here, not taken from Problems.
	want := []struct{ subject, message string }{
		{"prod/t/a", "same repository path as prod/t/b; same namespace as prod/t/b"},
		{"prod/t/b", "same repository path as prod/t/a; same namespace as prod/t/a"},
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
