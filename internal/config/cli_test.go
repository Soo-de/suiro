package config

import "testing"

func TestCLIServerURL(t *testing.T) {
	const fallback = "http://localhost:8080"
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"unset", nil, fallback},
		{"empty", map[string]string{"SUIRO_SERVER_URL": ""}, fallback},
		{"only spaces", map[string]string{"SUIRO_SERVER_URL": "   "}, fallback},
		{"set", map[string]string{"SUIRO_SERVER_URL": "https://suiro.example:8443"}, "https://suiro.example:8443"},
		{"surrounding spaces", map[string]string{"SUIRO_SERVER_URL": " http://suiro:8080 "}, "http://suiro:8080"},
		{"malformed is kept", map[string]string{"SUIRO_SERVER_URL": "nonsense"}, "nonsense"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := LoadCLI(envOf(c.env)).ServerURL; got != c.want {
				t.Errorf("ServerURL = %q, want %q", got, c.want)
			}
		})
	}
}
