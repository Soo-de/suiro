package config

import (
	"strings"
	"testing"
)

func TestRegDirKeyTrimmed(t *testing.T) {
	got, err := LoadServer(envOf(map[string]string{
		"SUIRO_REGISTRATIONS_DIR":  " /x ",
		"SUIRO_GIT_COLLECTOR_ADDR": "git-collector:9090",
	}))
	if err != nil {
		t.Fatalf("LoadServer: %v", err)
	}
	if got.Live == nil || got.Live.RegistrationsDir != "/x" {
		t.Errorf("Live = %+v, want RegistrationsDir /x", got.Live)
	}
}

func TestRegDirKeyWithBundleDir(t *testing.T) {
	_, err := LoadServer(envOf(map[string]string{
		"SUIRO_REGISTRATIONS_DIR":  "/x",
		"SUIRO_GIT_COLLECTOR_ADDR": "git-collector:9090",
		"SUIRO_BUNDLE_DIR":         "/b",
	}))
	if err == nil {
		t.Fatal("LoadServer: want an error")
	}
	for _, k := range []string{"SUIRO_REGISTRATIONS_DIR", "SUIRO_BUNDLE_DIR"} {
		if !strings.Contains(err.Error(), k) {
			t.Errorf("error %q does not name %s", err, k)
		}
	}
}

func TestRegDirOldKeyNotRead(t *testing.T) {
	got, err := LoadServer(envOf(map[string]string{"SUIRO_REGISTRATIONS_FILE": "/etc/suiro/registrations.yaml"}))
	if err != nil {
		t.Fatalf("LoadServer: %v", err)
	}
	if got.Live != nil {
		t.Errorf("Live = %+v, want nil", got.Live)
	}
}
