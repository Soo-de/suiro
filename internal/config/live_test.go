package config

import (
	"strings"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
)

func testLiveBase(extra map[string]string) map[string]string {
	m := map[string]string{
		"SUIRO_REGISTRATIONS_DIR":  "/etc/suiro/registrations",
		"SUIRO_GIT_COLLECTOR_ADDR": "git-collector:9090",
	}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func TestLoadServerLiveNoMode(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
	}{
		{"unset", nil},
		{"empty", map[string]string{"SUIRO_REGISTRATIONS_DIR": ""}},
		{"blank", map[string]string{"SUIRO_REGISTRATIONS_DIR": " \t "}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := LoadServer(envOf(c.env))
			if err != nil {
				t.Fatalf("LoadServer: %v", err)
			}
			if got.Live != nil || got.BundleDir != "" {
				t.Errorf("Live = %v, BundleDir = %q, want nil and empty", got.Live, got.BundleDir)
			}
		})
	}
}

func TestLoadServerLiveDefaults(t *testing.T) {
	got, err := LoadServer(envOf(map[string]string{
		"SUIRO_REGISTRATIONS_DIR":  "  /etc/suiro/registrations ",
		"SUIRO_GIT_COLLECTOR_ADDR": " git-collector:9090 ",
	}))
	if err != nil {
		t.Fatalf("LoadServer: %v", err)
	}
	if got.Live == nil {
		t.Fatal("Live is nil")
	}
	want := LiveMode{
		RegistrationsDir:   "/etc/suiro/registrations",
		GitCollectorAddr:   "git-collector:9090",
		ClusterProfileFile: "",
		MessageLimit:       64 << 20,
		Heartbeat:          time.Minute,
		AnalysisTimeout:    60 * time.Second,
		AnalysisLimits:     model.Limits{Endpoints: 1500, Rules: 10000, PrefixesPerEndpoint: 64, PortRangesPerPair: 64, Evaluations: 30000000},
		ParallelAnalyses:   2,
		MapRetention:       60 * 24 * time.Hour,
		EventRetention:     400 * 24 * time.Hour,
		StaleAfter:         time.Hour,
	}
	if *got.Live != want {
		t.Errorf("Live = %+v, want %+v", *got.Live, want)
	}
	if got.BundleDir != "" {
		t.Errorf("BundleDir = %q, want empty", got.BundleDir)
	}
}

func TestLoadServerLiveKeys(t *testing.T) {
	got, err := LoadServer(envOf(testLiveBase(map[string]string{
		"SUIRO_CLUSTER_PROFILE_FILE":                 "/etc/suiro/profile.yaml",
		"SUIRO_ANALYSIS_TIMEOUT":                     "45s",
		"SUIRO_COLLECTOR_HEARTBEAT":                  "5s",
		"SUIRO_MESSAGE_LIMIT_MIB":                    "8",
		"SUIRO_ANALYSIS_ENDPOINT_LIMIT":              "11",
		"SUIRO_ANALYSIS_RULE_LIMIT":                  "12",
		"SUIRO_ANALYSIS_PREFIXES_PER_ENDPOINT_LIMIT": "13",
		"SUIRO_ANALYSIS_PORT_RANGES_PER_PAIR_LIMIT":  "14",
		"SUIRO_ANALYSIS_EVALUATION_LIMIT":            "15",
		"SUIRO_PARALLEL_ANALYSES":                    "7",
		"SUIRO_MAP_RETENTION_DAYS":                   "8",
		"SUIRO_EVENT_RETENTION_DAYS":                 "9",
	})))
	if err != nil {
		t.Fatalf("LoadServer: %v", err)
	}
	want := LiveMode{
		RegistrationsDir:   "/etc/suiro/registrations",
		GitCollectorAddr:   "git-collector:9090",
		ClusterProfileFile: "/etc/suiro/profile.yaml",
		MessageLimit:       8 << 20,
		Heartbeat:          5 * time.Second,
		AnalysisTimeout:    45 * time.Second,
		AnalysisLimits:     model.Limits{Endpoints: 11, Rules: 12, PrefixesPerEndpoint: 13, PortRangesPerPair: 14, Evaluations: 15},
		ParallelAnalyses:   7,
		MapRetention:       8 * 24 * time.Hour,
		EventRetention:     9 * 24 * time.Hour,
		StaleAfter:         time.Hour,
	}
	if got.Live == nil || *got.Live != want {
		t.Errorf("Live = %+v, want %+v", got.Live, want)
	}
}

func TestLoadServerParallelAnalyses(t *testing.T) {
	const key = "SUIRO_PARALLEL_ANALYSES"
	for value, want := range map[string]int{"": 2, "  \t ": 2, "1": 1, "2": 2, "16": 16, " 5 ": 5} {
		t.Run("accepts "+value, func(t *testing.T) {
			got, err := LoadServer(envOf(testLiveBase(map[string]string{key: value})))
			if err != nil {
				t.Fatalf("LoadServer with %q: %v", value, err)
			}
			if got.Live == nil || got.Live.ParallelAnalyses != want {
				t.Errorf("Live = %+v, want ParallelAnalyses %d", got.Live, want)
			}
		})
	}
	for _, value := range []string{"0", "17", "-1", "x", "1.5", "two", "2 3", "99999999999999999999"} {
		t.Run("refuses "+value, func(t *testing.T) {
			_, err := LoadServer(envOf(testLiveBase(map[string]string{key: value})))
			if err == nil || !strings.Contains(err.Error(), key) {
				t.Errorf("LoadServer with %q = %v, want an error naming %s", value, err, key)
			}
		})
	}
}

func TestLoadServerParallelAnalysesIgnoredInBundleMode(t *testing.T) {
	for _, value := range []string{"4", "0", "x"} {
		got, err := LoadServer(envOf(map[string]string{"SUIRO_BUNDLE_DIR": "/b", "SUIRO_PARALLEL_ANALYSES": value}))
		if err != nil {
			t.Fatalf("LoadServer with %q: %v", value, err)
		}
		if got.Live != nil || got.BundleDir != "/b" {
			t.Errorf("Live = %v, BundleDir = %q, want nil and /b", got.Live, got.BundleDir)
		}
	}
}

func TestLoadServerLiveLimitsAtOne(t *testing.T) {
	got, err := LoadServer(envOf(testLiveBase(map[string]string{
		"SUIRO_ANALYSIS_ENDPOINT_LIMIT":              "1",
		"SUIRO_ANALYSIS_RULE_LIMIT":                  "1",
		"SUIRO_ANALYSIS_PREFIXES_PER_ENDPOINT_LIMIT": "1",
		"SUIRO_ANALYSIS_PORT_RANGES_PER_PAIR_LIMIT":  "1",
		"SUIRO_ANALYSIS_EVALUATION_LIMIT":            "1",
		"SUIRO_MESSAGE_LIMIT_MIB":                    "1",
		"SUIRO_COLLECTOR_HEARTBEAT":                  "1s",
	})))
	if err != nil {
		t.Fatalf("LoadServer: %v", err)
	}
	if got.Live == nil {
		t.Fatal("Live is nil")
	}
	if got.Live.AnalysisLimits != (model.Limits{Endpoints: 1, Rules: 1, PrefixesPerEndpoint: 1, PortRangesPerPair: 1, Evaluations: 1}) {
		t.Errorf("Live = %+v", got.Live)
	}
	if got.Live.MessageLimit != 1<<20 || got.Live.Heartbeat != time.Second {
		t.Errorf("MessageLimit = %d, Heartbeat = %s", got.Live.MessageLimit, got.Live.Heartbeat)
	}
}

func TestLoadServerLiveErrors(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		keys []string
	}{
		{"git addr unset", map[string]string{"SUIRO_REGISTRATIONS_DIR": "/r.yaml"}, []string{"SUIRO_GIT_COLLECTOR_ADDR"}},
		{"git addr blank", map[string]string{"SUIRO_REGISTRATIONS_DIR": "/r.yaml", "SUIRO_GIT_COLLECTOR_ADDR": "  "}, []string{"SUIRO_GIT_COLLECTOR_ADDR"}},
		{"both modes", testLiveBase(map[string]string{"SUIRO_BUNDLE_DIR": "/b"}), []string{"SUIRO_BUNDLE_DIR", "SUIRO_REGISTRATIONS_DIR"}},
	}
	for _, key := range []string{
		"SUIRO_ANALYSIS_ENDPOINT_LIMIT", "SUIRO_ANALYSIS_RULE_LIMIT",
		"SUIRO_ANALYSIS_PREFIXES_PER_ENDPOINT_LIMIT", "SUIRO_ANALYSIS_PORT_RANGES_PER_PAIR_LIMIT",
		"SUIRO_ANALYSIS_EVALUATION_LIMIT",
	} {
		for _, v := range []string{"0", "x"} {
			cases = append(cases, struct {
				name string
				env  map[string]string
				keys []string
			}{key + "=" + v, testLiveBase(map[string]string{key: v}), []string{key}})
		}
	}
	for _, v := range []string{"0s", "-1s", "abc"} {
		cases = append(cases, struct {
			name string
			env  map[string]string
			keys []string
		}{"timeout " + v, testLiveBase(map[string]string{"SUIRO_ANALYSIS_TIMEOUT": v}), []string{"SUIRO_ANALYSIS_TIMEOUT"}})
	}
	cases = append(cases, struct {
		name string
		env  map[string]string
		keys []string
	}{"heartbeat 500ms", testLiveBase(map[string]string{"SUIRO_COLLECTOR_HEARTBEAT": "500ms"}), []string{"SUIRO_COLLECTOR_HEARTBEAT"}}, struct {
		name string
		env  map[string]string
		keys []string
	}{"message limit 0", testLiveBase(map[string]string{"SUIRO_MESSAGE_LIMIT_MIB": "0"}), []string{"SUIRO_MESSAGE_LIMIT_MIB"}})

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := LoadServer(envOf(c.env))
			if err == nil {
				t.Fatal("LoadServer: want an error")
			}
			for _, k := range c.keys {
				if !strings.Contains(err.Error(), k) {
					t.Errorf("error %q does not name %s", err, k)
				}
			}
		})
	}
}

func TestLoadServerLiveKeysIgnoredInBundleMode(t *testing.T) {
	got, err := LoadServer(envOf(map[string]string{
		"SUIRO_BUNDLE_DIR":       "/b",
		"SUIRO_ANALYSIS_TIMEOUT": "abc",
	}))
	if err != nil {
		t.Fatalf("LoadServer: %v", err)
	}
	if got.Live != nil || got.BundleDir != "/b" {
		t.Errorf("Live = %v, BundleDir = %q", got.Live, got.BundleDir)
	}
}

func TestLoadServerLiveOnlyKeysValidInBundleMode(t *testing.T) {
	got, err := LoadServer(envOf(map[string]string{
		"SUIRO_BUNDLE_DIR":                           "/b",
		"SUIRO_GIT_COLLECTOR_ADDR":                   "git-collector:9090",
		"SUIRO_CLUSTER_PROFILE_FILE":                 "/etc/suiro/profile.yaml",
		"SUIRO_ANALYSIS_TIMEOUT":                     "45s",
		"SUIRO_COLLECTOR_HEARTBEAT":                  "2m",
		"SUIRO_MESSAGE_LIMIT_MIB":                    "8",
		"SUIRO_ANALYSIS_ENDPOINT_LIMIT":              "10",
		"SUIRO_ANALYSIS_RULE_LIMIT":                  "20",
		"SUIRO_ANALYSIS_PREFIXES_PER_ENDPOINT_LIMIT": "30",
		"SUIRO_ANALYSIS_PORT_RANGES_PER_PAIR_LIMIT":  "40",
		"SUIRO_ANALYSIS_EVALUATION_LIMIT":            "50",
	}))
	if err != nil {
		t.Fatalf("LoadServer: %v", err)
	}
	if got.Live != nil || got.BundleDir != "/b" {
		t.Errorf("Live = %v, BundleDir = %q, want nil and /b", got.Live, got.BundleDir)
	}
}

func TestLoadServerRetentionDays(t *testing.T) {
	const day = 24 * time.Hour
	for key, standard := range map[string]int{"SUIRO_MAP_RETENTION_DAYS": 60, "SUIRO_EVENT_RETENTION_DAYS": 400} {
		period := func(m *LiveMode) time.Duration {
			if key == "SUIRO_MAP_RETENTION_DAYS" {
				return m.MapRetention
			}
			return m.EventRetention
		}
		for value, want := range map[string]int{
			"": standard, "  \t ": standard, "0": 0, "1": 1, " 5 ": 5, "36500": 36500,
		} {
			t.Run(key+" accepts "+value, func(t *testing.T) {
				got, err := LoadServer(envOf(testLiveBase(map[string]string{key: value})))
				if err != nil {
					t.Fatalf("LoadServer with %q: %v", value, err)
				}
				if got.Live == nil || period(got.Live) != time.Duration(want)*day {
					t.Errorf("Live = %+v, want %d days", got.Live, want)
				}
			})
		}
		for _, value := range []string{"-1", "36501", "1.5", "x", "60d", "24h", "1 2", "99999999999999999999"} {
			t.Run(key+" refuses "+value, func(t *testing.T) {
				_, err := LoadServer(envOf(testLiveBase(map[string]string{key: value})))
				if err == nil || !strings.Contains(err.Error(), key) {
					t.Errorf("LoadServer with %q = %v, want an error naming %s", value, err, key)
				}
			})
		}
		// The settings are read in live mode only.
		for _, value := range []string{"5", "x"} {
			got, err := LoadServer(envOf(map[string]string{"SUIRO_BUNDLE_DIR": "/b", key: value}))
			if err != nil || got.Live != nil {
				t.Errorf("bundle mode with %s=%q: Live = %v, %v", key, value, got.Live, err)
			}
		}
	}
}
