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

// testRegDirLeftOut requires path to hold a valid record that is left out
// with a reason holding every part.
func testRegDirLeftOut(t *testing.T, files []inputs.RegistrationFile, path string, parts ...string) {
	t.Helper()
	f := testRegDirFile(t, files, path)
	if f.InForce() || f.LeftOut == "" || f.Name == "" || f.Refused != "" {
		t.Errorf("%s = %+v, want a valid record left out", path, f)
		return
	}
	for _, p := range parts {
		if !strings.Contains(f.LeftOut, p) {
			t.Errorf("%s: LeftOut %q does not contain %q", path, f.LeftOut, p)
		}
	}
}

func testRegDirInForce(t *testing.T, files []inputs.RegistrationFile, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if f := testRegDirFile(t, files, p); !f.InForce() || f.Refused != "" {
			t.Errorf("%s = %+v, want in force", p, f)
		}
	}
}

func testRegDirSourceIDs(t *testing.T, r *inputs.Registrations, env string) []model.SourceID {
	t.Helper()
	return testSourceIDs(testSources(t, r, env, model.ClusterProfile{}))
}

func TestRegDirDuplicateEnvironment(t *testing.T) {
	r, files := testRegDirLoad(t, map[string]string{
		"environments/prod.yaml":     testRegDirEnv("prod"),
		"environments/prod2.yaml":    testRegDirEnv("prod"),
		"environments/dev.yaml":      testRegDirEnv("dev"),
		"applications/prod/t/a.yaml": testRegDirApp("t", "a", "prod", "a", "a"),
		"applications/dev/t/d.yaml":  testRegDirApp("t", "d", "dev", "d", "d"),
	})
	testRegDirLeftOut(t, files, "environments/prod.yaml", `environment "prod"`, "environments/prod2.yaml")
	testRegDirLeftOut(t, files, "environments/prod2.yaml", `environment "prod"`, "environments/prod.yaml")
	testRegDirLeftOut(t, files, "applications/prod/t/a.yaml", `environment "prod" is not in force`)
	testRegDirInForce(t, files, "environments/dev.yaml", "applications/dev/t/d.yaml")
	if got := r.Environments(); !slices.Equal(got, []string{"dev"}) {
		t.Errorf("Environments() = %q, want dev", got)
	}
	if _, err := r.Sources("prod", model.ClusterProfile{}); !errors.Is(err, inputs.ErrUnknownEnvironment) {
		t.Errorf("Sources(prod) error = %v, want ErrUnknownEnvironment", err)
	}
	if got := testRegDirSourceIDs(t, r, "dev"); !slices.Equal(got, []model.SourceID{"dev/t/d"}) {
		t.Errorf("Sources(dev) = %q", got)
	}
}

func TestRegDirDuplicateApplication(t *testing.T) {
	r, files := testRegDirLoad(t, map[string]string{
		"environments/prod.yaml":     testRegDirEnv("prod"),
		"applications/payments.yaml": testRegDirApp("payments", "api", "prod", "a", "a"),
		"applications/other.yaml":    testRegDirApp("payments", "api", "prod", "b", "b"),
		"applications/prod/t/c.yaml": testRegDirApp("t", "c", "prod", "c", "c"),
	})
	testRegDirLeftOut(t, files, "applications/payments.yaml", `source ID "prod/payments/api" is also used by applications/other.yaml`)
	testRegDirLeftOut(t, files, "applications/other.yaml", `source ID "prod/payments/api" is also used by applications/payments.yaml`)
	testRegDirInForce(t, files, "environments/prod.yaml", "applications/prod/t/c.yaml")
	if got := testRegDirSourceIDs(t, r, "prod"); !slices.Equal(got, []model.SourceID{"prod/t/c"}) {
		t.Errorf("Sources(prod) = %q, want prod/t/c alone", got)
	}
}

func TestRegDirApplicationWithoutEnvironment(t *testing.T) {
	r, files := testRegDirLoad(t, map[string]string{
		"environments/prod.yaml":     testRegDirEnv("prod"),
		"applications/prod/t/a.yaml": testRegDirApp("t", "a", "nowhere", "a", "a"),
	})
	testRegDirLeftOut(t, files, "applications/prod/t/a.yaml", `environment "nowhere" is not in force`)
	if got := r.Environments(); !slices.Equal(got, []string{"prod"}) {
		t.Errorf("Environments() = %q", got)
	}
	if got := testRegDirSourceIDs(t, r, "prod"); len(got) != 0 {
		t.Errorf("Sources(prod) = %q, want none", got)
	}
}

func TestRegDirTwoClusters(t *testing.T) {
	cluster := func(name string) string { return testRegDirEnv(name) + "cluster: {}\n" }
	r, files := testRegDirLoad(t, map[string]string{
		"environments/one.yaml":      cluster("one"),
		"environments/two.yaml":      cluster("two"),
		"environments/dev.yaml":      testRegDirEnv("dev"),
		"applications/prod/t/a.yaml": testRegDirApp("t", "a", "one", "a", "a"),
		"applications/prod/t/b.yaml": testRegDirApp("t", "b", "two", "b", "b"),
	})
	testRegDirLeftOut(t, files, "environments/one.yaml", "cluster is also set by environments/two.yaml")
	testRegDirLeftOut(t, files, "environments/two.yaml", "cluster is also set by environments/one.yaml")
	testRegDirLeftOut(t, files, "applications/prod/t/a.yaml", `environment "one" is not in force`)
	testRegDirLeftOut(t, files, "applications/prod/t/b.yaml", `environment "two" is not in force`)
	if got := r.Environments(); !slices.Equal(got, []string{"dev"}) {
		t.Errorf("Environments() = %q, want dev", got)
	}
}

func TestRegDirOverlapAcrossFiles(t *testing.T) {
	cases := map[string][2]string{
		"same repository path": {
			testRegDirApp("t", "a", "prod", "deploy", "a"),
			testRegDirApp("t", "b", "prod", "deploy", "b"),
		},
		"same namespace": {
			testRegDirApp("t", "a", "prod", "a", "shared"),
			testRegDirApp("t", "b", "prod", "b", "shared"),
		},
	}
	for name, apps := range cases {
		t.Run(name, func(t *testing.T) {
			r, files := testRegDirLoad(t, map[string]string{
				"environments/prod.yaml":     testRegDirEnv("prod"),
				"applications/prod/t/a.yaml": apps[0],
				"applications/prod/t/b.yaml": apps[1],
			})
			testRegDirInForce(t, files, "applications/prod/t/a.yaml", "applications/prod/t/b.yaml")
			var subjects []string
			for _, p := range r.Problems("prod") {
				if p.Reason == model.ReasonRegistrationOverlap {
					subjects = append(subjects, p.Subject)
				}
			}
			if !slices.Equal(subjects, []string{"prod/t/a", "prod/t/b"}) {
				t.Errorf("overlap subjects = %q, want prod/t/a and prod/t/b", subjects)
			}
		})
	}
}

func TestRegDirLeftOutRaisesNoOverlap(t *testing.T) {
	// prod/t/a and its duplicate are both out; prod/t/c shares their namespace.
	r, files := testRegDirLoad(t, map[string]string{
		"environments/prod.yaml": testRegDirEnv("prod"),
		"a1.yaml":                testRegDirApp("t", "a", "prod", "a", "shared"),
		"a2.yaml":                testRegDirApp("t", "a", "prod", "a2", "shared"),
		"c.yaml":                 testRegDirApp("t", "c", "prod", "c", "shared"),
	})
	testRegDirLeftOut(t, files, "a1.yaml", "also used by a2.yaml")
	for _, p := range r.Problems("prod") {
		if p.Reason == model.ReasonRegistrationOverlap {
			t.Errorf("overlap %+v raised by a left-out application", p)
		}
	}
}

func TestRegDirSameContentsOtherNames(t *testing.T) {
	contents := []string{
		testRegDirEnv("prod") + "cluster: {}\n",
		testRegDirEnv("dev"),
		testRegDirApp("t", "a", "prod", "deploy", "shared"),
		testRegDirApp("t", "b", "prod", "deploy", "shared"),
		testRegDirApp("u", "d", "dev", "d", "d"),
	}
	layouts := [][]string{
		{"environments/prod.yaml", "environments/dev.yaml", "applications/prod/t/a.yaml", "applications/prod/t/b.yaml", "applications/u/d.yaml"},
		{"z.yml", "y.yaml", "deep/x/1.yaml", "0.yaml", "m/n.yml"},
	}
	type view struct {
		envs     []string
		sources  map[string][]model.Source
		problems map[string][]model.Problem
	}
	var views []view
	for _, names := range layouts {
		files := map[string]string{}
		for i, n := range names {
			files[n] = contents[i]
		}
		r, list := testRegDirLoad(t, files)
		testRegDirInForce(t, list, names...)
		v := view{envs: r.Environments(), sources: map[string][]model.Source{}, problems: map[string][]model.Problem{}}
		for _, env := range v.envs {
			v.sources[env] = testSources(t, r, env, model.ClusterProfile{})
			v.problems[env] = r.Problems(env)
		}
		views = append(views, v)
	}
	if !reflect.DeepEqual(views[0], views[1]) {
		t.Errorf("registrations differ by file name:\n%+v\n%+v", views[0], views[1])
	}
}
