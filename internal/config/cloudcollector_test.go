package config

import (
	"log/slog"
	"strings"
	"testing"
	"time"
)

var testCloudKeys = []string{
	"SUIRO_GRPC_ADDR", "SUIRO_AWS_ROLES_FILE", "SUIRO_CLOUD_READ_TIMEOUT", "SUIRO_CLOUD_POLL_INTERVAL",
	"SUIRO_CLOUD_READ_WORKERS", "SUIRO_COLLECTOR_HEARTBEAT", "SUIRO_SNAPSHOT_OBJECT_LIMIT", "SUIRO_MESSAGE_LIMIT_MIB",
}

// Criterion 40: nothing is required, and blank counts as unset.
func TestCloudCollectorDefaults(t *testing.T) {
	blank, empty := map[string]string{}, map[string]string{}
	for _, k := range testCloudKeys {
		blank[k] = " \t "
		empty[k] = ""
	}
	for name, env := range map[string]map[string]string{"unset": nil, "empty": empty, "blank": blank} {
		t.Run(name, func(t *testing.T) {
			got, err := LoadCloudCollector(envOf(env))
			if err != nil {
				t.Fatalf("LoadCloudCollector: %v", err)
			}
			if got.GRPCAddr != ":9090" || got.AWSRolesFile != "" {
				t.Errorf("GRPCAddr %q AWSRolesFile %q", got.GRPCAddr, got.AWSRolesFile)
			}
			if got.ReadTimeout != 2*time.Minute || got.PollInterval != 5*time.Minute || got.ReadWorkers != 2 {
				t.Errorf("ReadTimeout %v PollInterval %v ReadWorkers %d", got.ReadTimeout, got.PollInterval, got.ReadWorkers)
			}
			if got.Heartbeat != time.Minute || got.ObjectLimit != 10000 || got.MessageLimit != 64<<20 {
				t.Errorf("Heartbeat %v ObjectLimit %d MessageLimit %d", got.Heartbeat, got.ObjectLimit, got.MessageLimit)
			}
		})
	}
}

// Criterion 40.
func TestCloudCollectorEveryKeyIsRead(t *testing.T) {
	got, err := LoadCloudCollector(envOf(map[string]string{
		"SUIRO_GRPC_ADDR":             " 127.0.0.1:7000 ",
		"SUIRO_AWS_ROLES_FILE":        " /etc/suiro/aws/roles.yaml ",
		"SUIRO_CLOUD_READ_TIMEOUT":    " 90s ",
		"SUIRO_CLOUD_POLL_INTERVAL":   "45s",
		"SUIRO_CLOUD_READ_WORKERS":    " 6 ",
		"SUIRO_COLLECTOR_HEARTBEAT":   "2s",
		"SUIRO_SNAPSHOT_OBJECT_LIMIT": "11",
		"SUIRO_MESSAGE_LIMIT_MIB":     "3",
		"SUIRO_LOG_LEVEL":             "debug",
	}))
	if err != nil {
		t.Fatalf("LoadCloudCollector: %v", err)
	}
	if got.GRPCAddr != "127.0.0.1:7000" || got.AWSRolesFile != "/etc/suiro/aws/roles.yaml" {
		t.Errorf("strings: %+v", got)
	}
	if got.ReadTimeout != 90*time.Second || got.PollInterval != 45*time.Second || got.ReadWorkers != 6 {
		t.Errorf("durations/workers: %+v", got)
	}
	if got.Heartbeat != 2*time.Second || got.ObjectLimit != 11 || got.MessageLimit != 3<<20 || got.LogLevel != slog.LevelDebug {
		t.Errorf("shared keys: %+v", got)
	}
}

// Criterion 40.
func TestCloudCollectorBounds(t *testing.T) {
	cases := []struct {
		key, value string
		ok         bool
	}{
		{"SUIRO_CLOUD_READ_TIMEOUT", "1ns", true},
		{"SUIRO_CLOUD_READ_TIMEOUT", "0s", false},
		{"SUIRO_CLOUD_READ_TIMEOUT", "-1s", false},
		{"SUIRO_CLOUD_READ_TIMEOUT", "60", false},
		{"SUIRO_CLOUD_POLL_INTERVAL", "30s", true},
		{"SUIRO_CLOUD_POLL_INTERVAL", "29s", false},
		{"SUIRO_CLOUD_POLL_INTERVAL", "60", false},
		{"SUIRO_CLOUD_READ_WORKERS", "1", true},
		{"SUIRO_CLOUD_READ_WORKERS", "0", false},
		{"SUIRO_CLOUD_READ_WORKERS", "-1", false},
		{"SUIRO_CLOUD_READ_WORKERS", "two", false},
		{"SUIRO_COLLECTOR_HEARTBEAT", "999ms", false},
		{"SUIRO_SNAPSHOT_OBJECT_LIMIT", "0", false},
		{"SUIRO_MESSAGE_LIMIT_MIB", "0", false},
	}
	for _, c := range cases {
		t.Run(c.key+"="+c.value, func(t *testing.T) {
			_, err := LoadCloudCollector(envOf(map[string]string{c.key: c.value}))
			switch {
			case c.ok && err != nil:
				t.Errorf("rejected: %v", err)
			case !c.ok && err == nil:
				t.Errorf("accepted %s=%q", c.key, c.value)
			case !c.ok && !strings.HasPrefix(err.Error(), c.key+": "):
				t.Errorf("error = %q, want it to start with the key", err)
			}
		})
	}
}

// Criterion 40: the server's two new settings.
func TestLoadServerCloudSettings(t *testing.T) {
	cases := []struct {
		name  string
		extra map[string]string
		addr  string
		stale time.Duration
		bad   string // the key an error must start with
	}{
		{name: "unset", addr: "", stale: time.Hour},
		{name: "blank", extra: map[string]string{"SUIRO_CLOUD_COLLECTOR_ADDR": " \t ", "SUIRO_READ_STALE_AFTER": "  "}, stale: time.Hour},
		{
			name:  "set",
			extra: map[string]string{"SUIRO_CLOUD_COLLECTOR_ADDR": " cloud-collector:9090 ", "SUIRO_READ_STALE_AFTER": " 2h "},
			addr:  "cloud-collector:9090", stale: 2 * time.Hour,
		},
		{name: "the minimum", extra: map[string]string{"SUIRO_READ_STALE_AFTER": "10m"}, stale: 10 * time.Minute},
		{name: "under the minimum", extra: map[string]string{"SUIRO_READ_STALE_AFTER": "9m59s"}, bad: "SUIRO_READ_STALE_AFTER"},
		{name: "zero", extra: map[string]string{"SUIRO_READ_STALE_AFTER": "0s"}, bad: "SUIRO_READ_STALE_AFTER"},
		{name: "no unit", extra: map[string]string{"SUIRO_READ_STALE_AFTER": "3600"}, bad: "SUIRO_READ_STALE_AFTER"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := LoadServer(envOf(testLiveBase(c.extra)))
			if c.bad != "" {
				if err == nil || !strings.HasPrefix(err.Error(), c.bad+": ") {
					t.Errorf("error = %v, want one starting with %s", err, c.bad)
				}
				return
			}
			if err != nil {
				t.Fatalf("LoadServer: %v", err)
			}
			if got.Live == nil || got.Live.CloudCollectorAddr != c.addr || got.Live.StaleAfter != c.stale {
				t.Errorf("Live = %+v, want address %q and stale limit %v", got.Live, c.addr, c.stale)
			}
		})
	}
}
