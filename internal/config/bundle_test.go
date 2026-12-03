package config

import "testing"

func TestLoadServerBundleDir(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"set", map[string]string{"SUIRO_BUNDLE_DIR": "/x"}, "/x"},
		{"unset", nil, ""},
		{"empty", map[string]string{"SUIRO_BUNDLE_DIR": ""}, ""},
		{"blank", map[string]string{"SUIRO_BUNDLE_DIR": " \t "}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := LoadServer(envOf(c.env))
			if err != nil {
				t.Fatalf("LoadServer: %v", err)
			}
			if got.BundleDir != c.want {
				t.Errorf("BundleDir = %q, want %q", got.BundleDir, c.want)
			}
		})
	}
}
