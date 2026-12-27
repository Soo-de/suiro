package helm

import (
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

const (
	testChartMapDays   = "SUIRO_MAP_RETENTION_DAYS"
	testChartEventDays = "SUIRO_EVENT_RETENTION_DAYS"
)

func TestChartRetentionDays(t *testing.T) {
	for name, c := range map[string]struct {
		args         []string
		maps, events string
	}{
		"defaults": {nil, "60", "400"},
		"zero": {[]string{"set:server.mapRetentionDays=0", "set:server.eventRetentionDays=0"},
			"0", "0"},
		"set":     {[]string{"set:server.mapRetentionDays=7", "set:server.eventRetentionDays=36500"}, "7", "36500"},
		"in yaml": {[]string{"yaml:server: {mapRetentionDays: 14, eventRetentionDays: 30}"}, "14", "30"},
	} {
		t.Run(name, func(t *testing.T) {
			server := testChartMust(t, c.args...).pod(t, "suiro-server").main(t)
			if got := testChartEnvValue(t, server, testChartMapDays); got != c.maps {
				t.Errorf("%s = %q, want %q", testChartMapDays, got, c.maps)
			}
			if got := testChartEnvValue(t, server, testChartEventDays); got != c.events {
				t.Errorf("%s = %q, want %q", testChartEventDays, got, c.events)
			}
		})
	}
}

// Extra environment variables come after, so that they win.
func TestChartRetentionBeforeExtraEnv(t *testing.T) {
	server := testChartMust(t, "set:server.env.ZZ_EXTRA=1").pod(t, "suiro-server").main(t)
	index := func(name string) int {
		i := slices.IndexFunc(server.Env, func(e corev1.EnvVar) bool { return e.Name == name })
		if i < 0 {
			t.Fatalf("no env %s", name)
		}
		return i
	}
	extra := index("ZZ_EXTRA")
	for _, name := range []string{testChartMapDays, testChartEventDays} {
		if index(name) > extra {
			t.Errorf("%s comes after the extra variables", name)
		}
	}
}

func TestChartRetentionNotANumber(t *testing.T) {
	for _, value := range []string{"server.mapRetentionDays=soon", "server.eventRetentionDays=soon"} {
		args := append(slices.Clone(testChartBase), "set:"+value)
		if _, err := testChartRender(t, args...); err == nil {
			t.Errorf("render with %s: no error", value)
		}
	}
}

func TestChartDatabaseSize(t *testing.T) {
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"default": {nil, "20Gi"},
		"set":     {[]string{"set:database.bundled.size=1Gi"}, "1Gi"},
		"the lab": {[]string{"file:../lab/values.yaml"}, "1Gi"},
	} {
		t.Run(name, func(t *testing.T) {
			sts := testChartMust(t, c.args...).statefulSets["suiro-postgresql"]
			if sts == nil || len(sts.Spec.VolumeClaimTemplates) != 1 {
				t.Fatalf("StatefulSet = %+v, want one claim template", sts)
			}
			got := sts.Spec.VolumeClaimTemplates[0].Spec.Resources.Requests[corev1.ResourceStorage]
			if got.Cmp(testChartQty(t, c.want)) != 0 {
				t.Errorf("storage %s, want %s", got.String(), c.want)
			}
		})
	}
}
