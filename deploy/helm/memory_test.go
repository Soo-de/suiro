package helm

import (
	"os"
	"path/filepath"
	"testing"
)

// A values file holds numbers as floating point, so a large whole number must
// not reach a container as 6e+07.
func TestChartWholeNumbersInEnvStayDigits(t *testing.T) {
	const env = `{TEST_WHOLE: 60000000, TEST_STRING: "6e+07", TEST_BOOL: true, TEST_SMALL: 5}`
	values := filepath.Join(t.TempDir(), "values.yaml")
	doc := "server: {env: " + env + "}\n" +
		"gitCollector: {env: " + env + "}\n" +
		"renderer: {env: " + env + "}\n"
	if err := os.WriteFile(values, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	o := testChartMust(t, "file:"+values)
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
