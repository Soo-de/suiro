package config

import (
	"log/slog"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
)

const testMiB = 1 << 20

var testRendererVars = []string{
	"SUIRO_RENDER_TIMEOUT",
	"SUIRO_RENDER_MEMORY_MIB",
	"SUIRO_RENDER_WORKERS",
	"SUIRO_EXPECTATIONS_LIMIT",
	"SUIRO_SNAPSHOT_OBJECT_LIMIT",
	"SUIRO_MESSAGE_LIMIT_MIB",
}

type testRendererValues struct {
	timeout      time.Duration
	memory       int64
	workers      int
	expectations int
	objects      int
	message      int
}

var testRendererDefaults = testRendererValues{30 * time.Second, 512 * testMiB, 2, 200, 10000, 64 * testMiB}

func testRendererOf(r Renderer) testRendererValues {
	return testRendererValues{r.RenderTimeout, r.RenderMemory, r.RenderWorkers, r.ExpectationsLimit, r.ObjectLimit, r.MessageLimit}
}

func TestRendererSettingsDefaults(t *testing.T) {
	blank := map[string]string{}
	empty := map[string]string{}
	for _, v := range testRendererVars {
		blank[v] = " \t "
		empty[v] = ""
	}
	for name, env := range map[string]map[string]string{"unset": nil, "empty": empty, "blank": blank} {
		t.Run(name, func(t *testing.T) {
			got, err := LoadRenderer(envOf(env))
			if err != nil {
				t.Fatalf("LoadRenderer: %v", err)
			}
			if v := testRendererOf(got); v != testRendererDefaults {
				t.Errorf("settings = %+v, want %+v", v, testRendererDefaults)
			}
		})
	}
}

func TestRendererSettingsAreRead(t *testing.T) {
	got, err := LoadRenderer(envOf(map[string]string{
		"SUIRO_LOG_LEVEL":             "debug",
		"SUIRO_GRPC_ADDR":             "127.0.0.1:7000",
		"SUIRO_RENDER_TIMEOUT":        "1500ms",
		"SUIRO_RENDER_MEMORY_MIB":     "128",
		"SUIRO_RENDER_WORKERS":        "5",
		"SUIRO_EXPECTATIONS_LIMIT":    "7",
		"SUIRO_SNAPSHOT_OBJECT_LIMIT": "11",
		"SUIRO_MESSAGE_LIMIT_MIB":     "3",
	}))
	if err != nil {
		t.Fatalf("LoadRenderer: %v", err)
	}
	want := testRendererValues{1500 * time.Millisecond, 128 * testMiB, 5, 7, 11, 3 * testMiB}
	if v := testRendererOf(got); v != want {
		t.Errorf("settings = %+v, want %+v", v, want)
	}
	if got.GRPCAddr != "127.0.0.1:7000" || got.LogLevel != slog.LevelDebug {
		t.Errorf("GRPCAddr = %q, LogLevel = %v", got.GRPCAddr, got.LogLevel)
	}
}

func TestRendererSettingsSmallestValues(t *testing.T) {
	got, err := LoadRenderer(envOf(map[string]string{
		"SUIRO_RENDER_TIMEOUT":        "1ns",
		"SUIRO_RENDER_MEMORY_MIB":     "64",
		"SUIRO_RENDER_WORKERS":        "1",
		"SUIRO_EXPECTATIONS_LIMIT":    "1",
		"SUIRO_SNAPSHOT_OBJECT_LIMIT": "1",
		"SUIRO_MESSAGE_LIMIT_MIB":     "1",
	}))
	if err != nil {
		t.Fatalf("LoadRenderer: %v", err)
	}
	want := testRendererValues{time.Nanosecond, 64 * testMiB, 1, 1, 1, testMiB}
	if v := testRendererOf(got); v != want {
		t.Errorf("settings = %+v, want %+v", v, want)
	}
}

func TestRendererSettingsBadValuesNameTheVariable(t *testing.T) {
	bad := map[string][]string{
		"SUIRO_RENDER_TIMEOUT":        {"0", "0s", "-1s", "soon"},
		"SUIRO_RENDER_MEMORY_MIB":     {"0", "-1", "1", "63", "lots", "64.5"},
		"SUIRO_RENDER_WORKERS":        {"0", "-1", "two", "1.5"},
		"SUIRO_EXPECTATIONS_LIMIT":    {"0", "-1", "many", "1.5"},
		"SUIRO_SNAPSHOT_OBJECT_LIMIT": {"0", "-1", "many", "1.5"},
		"SUIRO_MESSAGE_LIMIT_MIB":     {"0", "-1", "big", "1.5"},
	}
	for _, name := range testRendererVars {
		for _, value := range bad[name] {
			t.Run(name+"="+value, func(t *testing.T) {
				_, err := LoadRenderer(envOf(map[string]string{name: value}))
				if err == nil {
					t.Fatalf("LoadRenderer accepted %s=%q", name, value)
				}
				if !strings.Contains(err.Error(), name) {
					t.Errorf("error %q does not name %s", err, name)
				}
			})
		}
	}
}

func TestRendererSettingsMiBUpperBound(t *testing.T) {
	const maxMiB = math.MaxInt >> 20
	for _, name := range []string{"SUIRO_RENDER_MEMORY_MIB", "SUIRO_MESSAGE_LIMIT_MIB"} {
		t.Run(name, func(t *testing.T) {
			got, err := LoadRenderer(envOf(map[string]string{name: strconv.Itoa(maxMiB)}))
			if err != nil {
				t.Fatalf("LoadRenderer rejected %s=%d: %v", name, maxMiB, err)
			}
			if name == "SUIRO_RENDER_MEMORY_MIB" && got.RenderMemory != int64(maxMiB)<<20 {
				t.Errorf("RenderMemory = %d, want %d", got.RenderMemory, int64(maxMiB)<<20)
			}
			if name == "SUIRO_MESSAGE_LIMIT_MIB" && got.MessageLimit != maxMiB<<20 {
				t.Errorf("MessageLimit = %d, want %d", got.MessageLimit, maxMiB<<20)
			}

			_, err = LoadRenderer(envOf(map[string]string{name: strconv.Itoa(maxMiB + 1)}))
			if err == nil {
				t.Fatalf("LoadRenderer accepted %s=%d", name, maxMiB+1)
			}
			if !strings.Contains(err.Error(), name) {
				t.Errorf("error %q does not name %s", err, name)
			}
		})
	}
	over := map[string]string{"SUIRO_MESSAGE_LIMIT_MIB": strconv.Itoa(maxMiB + 1)}
	if _, err := LoadLimits(envOf(over)); err == nil {
		t.Error("LoadLimits accepted a message limit whose byte count overflows")
	}
}

func TestLimitsDefaultsAndValues(t *testing.T) {
	defaults := Limits{ObjectLimit: 10000, MessageLimit: 64 * testMiB}
	cases := []struct {
		name string
		env  map[string]string
		want Limits
	}{
		{"unset", nil, defaults},
		{"blank", map[string]string{"SUIRO_SNAPSHOT_OBJECT_LIMIT": "  ", "SUIRO_MESSAGE_LIMIT_MIB": ""}, defaults},
		{
			"set",
			map[string]string{"SUIRO_SNAPSHOT_OBJECT_LIMIT": "25", "SUIRO_MESSAGE_LIMIT_MIB": "2"},
			Limits{ObjectLimit: 25, MessageLimit: 2 * testMiB},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := LoadLimits(envOf(c.env))
			if err != nil {
				t.Fatalf("LoadLimits: %v", err)
			}
			if got != c.want {
				t.Errorf("LoadLimits = %+v, want %+v", got, c.want)
			}
			r, err := LoadRenderer(envOf(c.env))
			if err != nil {
				t.Fatalf("LoadRenderer: %v", err)
			}
			if r.Limits != c.want {
				t.Errorf("Renderer.Limits = %+v, want %+v", r.Limits, c.want)
			}
		})
	}
}

func TestLimitsBadValuesNameTheVariable(t *testing.T) {
	for _, name := range []string{"SUIRO_SNAPSHOT_OBJECT_LIMIT", "SUIRO_MESSAGE_LIMIT_MIB"} {
		for _, value := range []string{"0", "-1", "garbage", "1.5"} {
			t.Run(name+"="+value, func(t *testing.T) {
				_, err := LoadLimits(envOf(map[string]string{name: value}))
				if err == nil {
					t.Fatalf("LoadLimits accepted %s=%q", name, value)
				}
				if !strings.Contains(err.Error(), name) {
					t.Errorf("error %q does not name %s", err, name)
				}
			})
		}
	}
}
