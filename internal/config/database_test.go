package config

import (
	"slices"
	"strings"
	"testing"
)

const testDatabaseKey = "SUIRO_DATABASE_URL"

// testDatabaseValue is a connection string without a password; config does not
// parse it.
const testDatabaseValue = "postgres://db.example:5432/suiro?sslmode=disable&application_name=a%20b"

func TestDatabaseURL(t *testing.T) {
	for _, c := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"unset", nil, ""},
		{"empty", map[string]string{testDatabaseKey: ""}, ""},
		{"blank", map[string]string{testDatabaseKey: " \t\n "}, ""},
		{"set", map[string]string{testDatabaseKey: testDatabaseValue}, testDatabaseValue},
		{"spaces around", map[string]string{testDatabaseKey: "  \t" + testDatabaseValue + " \n"}, testDatabaseValue},
		// The keyword form has spaces inside, which stay.
		{"spaces inside", map[string]string{testDatabaseKey: " host=db port=5432 "}, "host=db port=5432"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := LoadServer(envOf(testLiveBase(c.env)))
			if err != nil {
				t.Fatalf("LoadServer: %v", err)
			}
			if got.Live == nil {
				t.Fatal("Live is nil")
			}
			if got.Live.DatabaseURL != c.want {
				t.Errorf("DatabaseURL = %q, want %q", got.Live.DatabaseURL, c.want)
			}
		})
	}
}

func TestDatabaseURLNotReadOutsideLiveMode(t *testing.T) {
	for _, c := range []struct {
		name string
		env  map[string]string
	}{
		{"bundle mode", map[string]string{"SUIRO_BUNDLE_DIR": "/b", testDatabaseKey: testDatabaseValue}},
		{"no mode", map[string]string{testDatabaseKey: testDatabaseValue}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var asked []string
			lookup := envOf(c.env)
			got, err := LoadServer(func(k string) (string, bool) {
				asked = append(asked, k)
				return lookup(k)
			})
			if err != nil {
				t.Fatalf("LoadServer: %v", err)
			}
			if got.Live != nil {
				t.Errorf("Live = %+v, want nil", got.Live)
			}
			if slices.Contains(asked, testDatabaseKey) {
				t.Errorf("%s was read", testDatabaseKey)
			}
		})
	}
}

// The setting does not start live mode, nor conflict with bundle mode.
func TestDatabaseURLWithBundleDirAndRegistrations(t *testing.T) {
	_, err := LoadServer(envOf(testLiveBase(map[string]string{
		"SUIRO_BUNDLE_DIR": "/b",
		testDatabaseKey:    testDatabaseValue,
	})))
	if err == nil {
		t.Fatal("LoadServer with both modes: no error")
	}
	if strings.Contains(err.Error(), testDatabaseValue) {
		t.Error("the error holds the connection string")
	}
}
