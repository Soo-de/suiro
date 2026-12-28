package helm

import (
	"os"
	"path/filepath"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

const testKeptMemoryEnv = "GOMEMLIMIT"

// wantKeptMemoryLimit requires GOMEMLIMIT on the server container with value
// want, or nowhere when want is empty, and on no other container.
func wantKeptMemoryLimit(t *testing.T, o *testChartObjs, want string) {
	t.Helper()
	server := o.pod(t, "suiro-server")
	n := 0
	for _, p := range o.pods() {
		for _, c := range p.containers() {
			for _, e := range c.Env {
				if e.Name == testKeptMemoryEnv {
					n++
				}
			}
		}
	}
	if want == "" {
		if n != 0 {
			t.Errorf("%s is set %d times, want left out", testKeptMemoryEnv, n)
		}
		return
	}
	if got := testChartEnvValue(t, server.main(t), testKeptMemoryEnv); got != want {
		t.Errorf("%s = %q, want %q", testKeptMemoryEnv, got, want)
	}
	if n != 1 {
		t.Errorf("%s is set %d times over all containers, want once, on the server", testKeptMemoryEnv, n)
	}
}

func TestChartGoMemoryLimit(t *testing.T) {
	for name, tt := range map[string]struct {
		args []string
		want string
	}{
		"default":            {nil, "900MiB"},
		"set":                {[]string{"set:server.goMemoryLimit=3600MiB"}, "3600MiB"},
		"empty":              {[]string{`yaml:server: {goMemoryLimit: ""}`}, ""},
		"the lab":            {[]string{"file:../lab/values.yaml"}, "340MiB"},
		"empty over the lab": {[]string{"file:../lab/values.yaml", `yaml:server: {goMemoryLimit: ""}`}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			wantKeptMemoryLimit(t, testChartMust(t, tt.args...), tt.want)
		})
	}
}

func TestChartServerMemory(t *testing.T) {
	server := testChartMust(t).pod(t, "suiro-server").main(t)
	for what, c := range map[string]struct {
		list corev1.ResourceList
		want string
	}{
		"request": {server.Resources.Requests, "256Mi"},
		"limit":   {server.Resources.Limits, "1Gi"},
	} {
		got := c.list[corev1.ResourceMemory]
		if got.Cmp(testChartQty(t, c.want)) != 0 {
			t.Errorf("memory %s = %s, want %s", what, got.String(), c.want)
		}
	}
}

// A values file holds numbers as floating point, so a large whole number must
// not reach a container as 6e+07.
func TestChartWholeNumbersInEnvStayDigits(t *testing.T) {
	const env = `{TEST_WHOLE: 60000000, TEST_STRING: "6e+07", TEST_BOOL: true, TEST_SMALL: 5}`
	values := filepath.Join(t.TempDir(), "values.yaml")
	doc := "server: {goMemoryLimit: 943718400, env: " + env + "}\n" +
		"gitCollector: {env: " + env + "}\n" +
		"renderer: {env: " + env + "}\n"
	if err := os.WriteFile(values, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	o := testChartMust(t, "file:"+values)
	wantKeptMemoryLimit(t, o, "943718400")
	for _, component := range testChartComponents() {
		t.Run(component, func(t *testing.T) {
			c := o.pod(t, component).main(t)
			for name, want := range map[string]string{
				"TEST_WHOLE":  "60000000",
				"TEST_STRING": "6e+07",
				"TEST_BOOL":   "true",
				"TEST_SMALL":  "5",
			} {
				if got := testChartEnvValue(t, c, name); got != want {
					t.Errorf("%s = %q, want %q", name, got, want)
				}
			}
		})
	}
}
