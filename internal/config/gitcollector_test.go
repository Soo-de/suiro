package config

import (
	"strings"
	"testing"
	"time"
)

var testGitRequired = map[string]string{
	"SUIRO_RENDERER_ADDR":       "renderer:9090",
	"SUIRO_GITHUB_APP_ID":       "12345",
	"SUIRO_GITHUB_APP_KEY_FILE": "/mnt/app/key-file",
}

// testGitEnv returns the required keys plus extra, extra winning.
func testGitEnv(extra map[string]string) map[string]string {
	m := map[string]string{}
	for k, v := range testGitRequired {
		m[k] = v
	}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

var testGitOptional = []string{
	"SUIRO_GRPC_ADDR", "SUIRO_GITHUB_API_URL", "SUIRO_GITHUB_HOST",
	"SUIRO_SNAPSHOT_OBJECT_LIMIT", "SUIRO_MESSAGE_LIMIT_MIB",
	"SUIRO_GIT_FILE_LIMIT_MIB", "SUIRO_GIT_ARCHIVE_LIMIT_MIB", "SUIRO_GIT_READ_TIMEOUT",
	"SUIRO_GIT_POLL_INTERVAL", "SUIRO_COLLECTOR_HEARTBEAT", "SUIRO_GIT_READ_WORKERS",
}

func TestGitCollectorDefaults(t *testing.T) {
	blank, empty := testGitEnv(nil), testGitEnv(nil)
	for _, k := range testGitOptional {
		blank[k] = " \t "
		empty[k] = ""
	}
	for name, env := range map[string]map[string]string{"unset": testGitEnv(nil), "empty": empty, "blank": blank} {
		t.Run(name, func(t *testing.T) {
			got, err := LoadGitCollector(envOf(env))
			if err != nil {
				t.Fatalf("LoadGitCollector: %v", err)
			}
			if got.GRPCAddr != ":9090" || got.ObjectLimit != 10000 || got.MessageLimit != 64*testMiB {
				t.Errorf("GRPCAddr %q ObjectLimit %d MessageLimit %d", got.GRPCAddr, got.ObjectLimit, got.MessageLimit)
			}
			if got.FileLimit != 5*testMiB || got.ArchiveLimit != 512*testMiB {
				t.Errorf("FileLimit %d ArchiveLimit %d", got.FileLimit, got.ArchiveLimit)
			}
			if got.ReadTimeout != 2*time.Minute || got.PollInterval != 3*time.Minute || got.Heartbeat != time.Minute || got.ReadWorkers != 2 {
				t.Errorf("timeout %v poll %v heartbeat %v workers %d", got.ReadTimeout, got.PollInterval, got.Heartbeat, got.ReadWorkers)
			}
			if got.GitHubAPIURL != "" || got.GitHubHost != "" {
				t.Errorf("GitHubAPIURL %q GitHubHost %q, want empty", got.GitHubAPIURL, got.GitHubHost)
			}
			if got.RendererAddr != "renderer:9090" || got.GitHubAppID != "12345" || got.GitHubAppKeyFile != "/mnt/app/key-file" {
				t.Errorf("required fields: %q %q %q", got.RendererAddr, got.GitHubAppID, got.GitHubAppKeyFile)
			}
		})
	}
}

func TestGitCollectorEveryKeyIsRead(t *testing.T) {
	got, err := LoadGitCollector(envOf(map[string]string{
		"SUIRO_GRPC_ADDR":             " 127.0.0.1:7000 ",
		"SUIRO_RENDERER_ADDR":         " r:1 ",
		"SUIRO_GITHUB_APP_ID":         " Iv1abc ",
		"SUIRO_GITHUB_APP_KEY_FILE":   " /k/key-file ",
		"SUIRO_GITHUB_API_URL":        " https://ghe.example/api/v3 ",
		"SUIRO_GITHUB_HOST":           " ghe.example ",
		"SUIRO_SNAPSHOT_OBJECT_LIMIT": "11",
		"SUIRO_MESSAGE_LIMIT_MIB":     "3",
		"SUIRO_GIT_FILE_LIMIT_MIB":    " 7 ",
		"SUIRO_GIT_ARCHIVE_LIMIT_MIB": "9",
		"SUIRO_GIT_READ_TIMEOUT":      " 90s ",
		"SUIRO_GIT_POLL_INTERVAL":     "45s",
		"SUIRO_COLLECTOR_HEARTBEAT":   "2s",
		"SUIRO_GIT_READ_WORKERS":      "6",
		"SUIRO_LOG_LEVEL":             "debug",
	}))
	if err != nil {
		t.Fatalf("LoadGitCollector: %v", err)
	}
	if got.GRPCAddr != "127.0.0.1:7000" || got.RendererAddr != "r:1" || got.GitHubAppID != "Iv1abc" ||
		got.GitHubAppKeyFile != "/k/key-file" || got.GitHubAPIURL != "https://ghe.example/api/v3" || got.GitHubHost != "ghe.example" {
		t.Errorf("strings: %+v", got)
	}
	if got.ObjectLimit != 11 || got.MessageLimit != 3*testMiB || got.FileLimit != 7*testMiB || got.ArchiveLimit != 9*testMiB {
		t.Errorf("limits: %+v", got)
	}
	if got.ReadTimeout != 90*time.Second || got.PollInterval != 45*time.Second || got.Heartbeat != 2*time.Second || got.ReadWorkers != 6 {
		t.Errorf("durations/workers: %+v", got)
	}
}

func TestGitCollectorRequiredKeys(t *testing.T) {
	for key := range testGitRequired {
		for name, value := range map[string]*string{"unset": nil, "empty": testPtr(""), "blank": testPtr("  ")} {
			t.Run(key+"/"+name, func(t *testing.T) {
				env := testGitEnv(nil)
				delete(env, key)
				if value != nil {
					env[key] = *value
				}
				_, err := LoadGitCollector(envOf(env))
				if err == nil || err.Error() != key+": not set" {
					t.Errorf("error = %v, want %q", err, key+": not set")
				}
			})
		}
	}
}

func testPtr(s string) *string { return &s }

func TestGitCollectorBounds(t *testing.T) {
	cases := []struct {
		key, value string
		want       string // "" = accepted, else the error prefix
	}{
		{"SUIRO_GIT_READ_TIMEOUT", "4m59s", ""},
		{"SUIRO_GIT_READ_TIMEOUT", "5m", "SUIRO_GIT_READ_TIMEOUT: 5m0s is not under 5m0s"},
		{"SUIRO_GIT_READ_TIMEOUT", "6m", "SUIRO_GIT_READ_TIMEOUT: 6m0s is not under 5m0s"},
		{"SUIRO_GIT_READ_TIMEOUT", "0s", "SUIRO_GIT_READ_TIMEOUT: "},
		{"SUIRO_GIT_READ_TIMEOUT", "-1m", "SUIRO_GIT_READ_TIMEOUT: "},
		{"SUIRO_GIT_POLL_INTERVAL", "30s", ""},
		{"SUIRO_GIT_POLL_INTERVAL", "29s", "SUIRO_GIT_POLL_INTERVAL: 29s is under the minimum 30s"},
		{"SUIRO_COLLECTOR_HEARTBEAT", "1s", ""},
		{"SUIRO_COLLECTOR_HEARTBEAT", "999ms", "SUIRO_COLLECTOR_HEARTBEAT: 999ms is under the minimum 1s"},
		{"SUIRO_GIT_FILE_LIMIT_MIB", "0", "SUIRO_GIT_FILE_LIMIT_MIB: 0 is not between 1 and "},
		{"SUIRO_GIT_ARCHIVE_LIMIT_MIB", "0", "SUIRO_GIT_ARCHIVE_LIMIT_MIB: 0 is not between 1 and "},
		{"SUIRO_GIT_READ_WORKERS", "0", "SUIRO_GIT_READ_WORKERS: 0 is not between 1 and "},
		{"SUIRO_GIT_FILE_LIMIT_MIB", "x", "SUIRO_GIT_FILE_LIMIT_MIB: "},
		{"SUIRO_GIT_ARCHIVE_LIMIT_MIB", "1.5", "SUIRO_GIT_ARCHIVE_LIMIT_MIB: "},
		{"SUIRO_GIT_READ_WORKERS", "two", "SUIRO_GIT_READ_WORKERS: "},
		{"SUIRO_GIT_READ_TIMEOUT", "60", "SUIRO_GIT_READ_TIMEOUT: "},
		{"SUIRO_GIT_POLL_INTERVAL", "60", "SUIRO_GIT_POLL_INTERVAL: "},
		{"SUIRO_COLLECTOR_HEARTBEAT", "60", "SUIRO_COLLECTOR_HEARTBEAT: "},
		{"SUIRO_MESSAGE_LIMIT_MIB", "0", "SUIRO_MESSAGE_LIMIT_MIB: "},
		{"SUIRO_SNAPSHOT_OBJECT_LIMIT", "0", "SUIRO_SNAPSHOT_OBJECT_LIMIT: "},
	}
	for _, c := range cases {
		t.Run(c.key+"="+c.value, func(t *testing.T) {
			_, err := LoadGitCollector(envOf(testGitEnv(map[string]string{c.key: c.value})))
			switch {
			case c.want == "" && err != nil:
				t.Errorf("rejected: %v", err)
			case c.want != "" && err == nil:
				t.Errorf("accepted %s=%q", c.key, c.value)
			case c.want != "" && !strings.HasPrefix(err.Error(), c.want):
				t.Errorf("error = %q, want prefix %q", err, c.want)
			}
		})
	}
	for _, v := range []string{"0s", "-1m"} {
		_, err := LoadGitCollector(envOf(testGitEnv(map[string]string{"SUIRO_GIT_READ_TIMEOUT": v})))
		if err == nil || !strings.HasSuffix(err.Error(), "is not above zero") {
			t.Errorf("READ_TIMEOUT=%s error = %v, want ...is not above zero", v, err)
		}
	}
}
