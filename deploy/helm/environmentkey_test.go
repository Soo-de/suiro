package helm

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/Soo-de/suiro/internal/model"
)

var testEnvKeyEnvs = []model.EnvironmentSpec{{Name: "demo"}, {Name: "prod"}}

// Criterion 7: one team and name in two environments render to two files, each
// with its own record.
func TestEnvironmentKeyTwoEnvironments(t *testing.T) {
	demo, prod := testChartApp("shop", "web", "demo"), testChartApp("shop", "web", "prod")
	demo.Source.Path, prod.Source.Path = "deploy/demo", "deploy/prod"
	o := testChartMust(t, testChartRegValues(t, testEnvKeyEnvs, []model.ApplicationSpec{demo, prod}))
	cm := o.configMaps["suiro-registrations"]
	if cm == nil {
		t.Fatal("no ConfigMap suiro-registrations")
	}
	want := []string{
		"application.demo.shop.web.yaml", "application.prod.shop.web.yaml",
		"environment.demo.yaml", "environment.prod.yaml",
	}
	if got := slices.Sorted(maps.Keys(cm.Data)); !slices.Equal(got, want) {
		t.Fatalf("keys %v, want %v", got, want)
	}
	for _, app := range []model.ApplicationSpec{demo, prod} {
		key := "application." + app.Environment + ".shop.web.yaml"
		var f model.ApplicationFile
		if err := yaml.UnmarshalStrict([]byte(cm.Data[key]), &f); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		if f.Environment != app.Environment || f.Source.Path != app.Source.Path {
			t.Errorf("%s = %+v, want environment %s path %s", key, f, app.Environment, app.Source.Path)
		}
	}
}

// Criterion 7: the same three twice fails the render, among records of other
// environments too.
func TestEnvironmentKeyDuplicate(t *testing.T) {
	first := testChartApp("shop", "web", "prod")
	second := first
	second.Source.Path = "elsewhere"
	apps := []model.ApplicationSpec{first, testChartApp("shop", "web", "demo"), second}
	_, err := testChartRender(t, slices.Concat(testChartBase, []string{testChartRegValues(t, testEnvKeyEnvs, apps)})...)
	if err == nil {
		t.Fatal("render succeeded, want a failure for two applications prod/shop/web")
	}
	if !strings.Contains(err.Error(), "shop") || !strings.Contains(err.Error(), "web") {
		t.Errorf("error %q does not name shop and web", err)
	}
}

// Two different registrations whose dotted names join to one file name must not
// silently lose one: the render fails or writes both.
func TestEnvironmentKeyDottedNamesLoseNothing(t *testing.T) {
	apps := []model.ApplicationSpec{testChartApp("b.c", "web", "a"), testChartApp("c", "web", "a.b")}
	envs := []model.EnvironmentSpec{{Name: "a"}, {Name: "a.b"}}
	o, err := testChartRender(t, slices.Concat(testChartBase, []string{testChartRegValues(t, envs, apps)})...)
	if err != nil {
		return
	}
	data := o.configMaps["suiro-registrations"].Data
	if n := len(data) - len(envs); n != len(apps) {
		t.Errorf("%d application files for %d registrations: %v", n, len(apps), slices.Sorted(maps.Keys(data)))
	}
}
