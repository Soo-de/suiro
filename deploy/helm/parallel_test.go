package helm

import (
	"slices"
	"strings"
	"testing"
)

const testChartParallelEnv = "SUIRO_PARALLEL_ANALYSES"

// wantChartParallel requires the variable on the server's main container, with
// value want, and on no other container.
func wantChartParallel(t *testing.T, o *testChartObjs, want string) {
	t.Helper()
	server := o.pod(t, "suiro-server")
	if got := testChartEnvValue(t, server.main(t), testChartParallelEnv); got != want {
		t.Errorf("%s = %q, want %q", testChartParallelEnv, got, want)
	}
	n := 0
	for _, p := range o.pods() {
		for _, c := range p.containers() {
			for _, e := range c.Env {
				if e.Name == testChartParallelEnv {
					n++
				}
			}
		}
	}
	if n != 1 {
		t.Errorf("%s is set %d times over all containers, want once, on the server", testChartParallelEnv, n)
	}
}

func TestChartParallelAnalyses(t *testing.T) {
	for _, tt := range []struct{ name, doc, want string }{
		{"default", "", "2"},
		{"number", "server: {parallelAnalyses: 4}", "4"},
		{"string", `server: {parallelAnalyses: "4"}`, "4"},
		{"one", "server: {parallelAnalyses: 1}", "1"},
		// The chart checks no range; the server refuses these at start.
		{"zero", "server: {parallelAnalyses: 0}", "0"},
		{"over the server's limit", "server: {parallelAnalyses: 17}", "17"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var args []string
			if tt.doc != "" {
				args = append(args, "yaml:"+tt.doc)
			}
			wantChartParallel(t, testChartMust(t, args...), tt.want)
		})
	}
}

func TestChartParallelAnalysesRejected(t *testing.T) {
	for name, value := range map[string]string{"a fraction": "1.5", "a word": "two"} {
		t.Run(name, func(t *testing.T) {
			doc := "yaml:server: {parallelAnalyses: " + value + "}"
			_, err := testChartRender(t, slices.Concat(testChartBase, []string{doc})...)
			if err == nil {
				t.Fatalf("render with %s succeeded, want an error", value)
			}
			for _, want := range []string{"server.parallelAnalyses", value} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err, want)
				}
			}
		})
	}
}
