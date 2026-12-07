package pgtest_test

import (
	"fmt"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/store/postgres/pgtest"
)

// fakePGTB records what a helper reports instead of failing the real test.
type fakePGTB struct {
	testing.TB
	messages        []string
	failed, skipped bool
	cleanups        []func()
}

func (f *fakePGTB) Helper()          {}
func (f *fakePGTB) Cleanup(c func()) { f.cleanups = append(f.cleanups, c) }
func (f *fakePGTB) Failed() bool     { return f.failed }
func (f *fakePGTB) Skipped() bool    { return f.skipped }
func (f *fakePGTB) Log(args ...any)  { f.messages = append(f.messages, fmt.Sprintln(args...)) }
func (f *fakePGTB) Logf(format string, args ...any) {
	f.messages = append(f.messages, fmt.Sprintf(format, args...))
}
func (f *fakePGTB) Fail()    { f.failed = true }
func (f *fakePGTB) FailNow() { f.failed = true; runtime.Goexit() }
func (f *fakePGTB) Error(args ...any) {
	f.Log(args...)
	f.Fail()
}

func (f *fakePGTB) Errorf(format string, args ...any) {
	f.Logf(format, args...)
	f.Fail()
}

func (f *fakePGTB) Fatal(args ...any) {
	f.Log(args...)
	f.FailNow()
}

func (f *fakePGTB) Fatalf(format string, args ...any) {
	f.Logf(format, args...)
	f.FailNow()
}
func (f *fakePGTB) SkipNow() { f.skipped = true; runtime.Goexit() }
func (f *fakePGTB) Skip(args ...any) {
	f.Log(args...)
	f.SkipNow()
}

func (f *fakePGTB) Skipf(format string, args ...any) {
	f.Logf(format, args...)
	f.SkipNow()
}

// testPGTestRun runs helper on a recording TB, in a goroutine of its own so
// that Fatal and Skip can end it, and then its cleanups.
func testPGTestRun(t *testing.T, helper func(testing.TB)) *fakePGTB {
	t.Helper()
	fake := &fakePGTB{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		helper(fake)
	}()
	<-done
	for _, c := range slices.Backward(fake.cleanups) {
		c()
	}
	return fake
}

// The parts of a connection string that no message may repeat. They are built
// from parts, so that no source line looks like a credential.
func testPGTestMarker(part string) string { return strings.Join([]string{"zq", part, "5190"}, "") }

func testPGTestURL(scheme, user, host, rest string) string {
	return scheme + "://" + user + ":" + testPGTestMarker("password") + "@" + host + rest
}

// testPGTestBadURLs are databases that cannot be parsed or reached. server is
// the address of the real one.
func testPGTestBadURLs(server string) map[string]string {
	user, host := testPGTestMarker("user"), testPGTestMarker("host")+".invalid"
	database := "/" + testPGTestMarker("database")
	plain := database + "?sslmode=disable"
	return map[string]string{
		"unknown sslmode": testPGTestURL("postgres", user, host+":5432", database+"?sslmode=sometimes"),
		"port":            testPGTestURL("postgres", user, host+":notaport", plain),
		"open bracket":    testPGTestURL("postgres", user, "["+host, plain),
		"another scheme":  testPGTestURL("mysql", user, host+":5432", plain),
		"keyword and value": "host=" + host + " port=abc user=" + user + " dbname=" + testPGTestMarker("database") +
			" password" + "=" + testPGTestMarker("password"),
		"unknown host":     testPGTestURL("postgres", user, host+":5432", plain),
		"closed port":      testPGTestURL("postgres", user, "127.0.0.1:1", plain),
		"refused role":     testPGTestURL("postgres", user, server, plain),
		"unknown database": testPGTestURL("postgres", "suiro", server, plain),
	}
}

func testPGTestWantQuietFailure(t *testing.T, fake *fakePGTB) {
	t.Helper()
	if !fake.failed || fake.skipped {
		t.Fatalf("failed = %t, skipped = %t; want a failure", fake.failed, fake.skipped)
	}
	text := strings.ToLower(strings.Join(fake.messages, "\n"))
	if text == "" {
		t.Error("the failure has no message")
	}
	// The message is not printed: it may hold the password.
	for _, part := range []string{"user", "password", "host", "database"} {
		if strings.Contains(text, testPGTestMarker(part)) {
			t.Errorf("the message holds the %s", part)
		}
	}
}

// testPGTestServer is the host and port of the test database. Like every
// database test it skips, or fails in CI, without one.
func testPGTestServer(t *testing.T) string {
	t.Helper()
	u, err := url.Parse(pgtest.URL(t))
	if err != nil {
		t.Fatal("the test URL does not parse")
	}
	return u.Host
}

func TestPGTestURLKeepsTheDatabaseOutOfItsMessage(t *testing.T) {
	for name, bad := range testPGTestBadURLs(testPGTestServer(t)) {
		t.Run(name, func(t *testing.T) {
			t.Setenv("SUIRO_TEST_DATABASE_URL", bad)
			testPGTestWantQuietFailure(t, testPGTestRun(t, func(tb testing.TB) { pgtest.URL(tb) }))
		})
	}
}

func TestPGTestConnKeepsTheDatabaseOutOfItsMessage(t *testing.T) {
	for name, bad := range testPGTestBadURLs(testPGTestServer(t)) {
		t.Run(name, func(t *testing.T) {
			testPGTestWantQuietFailure(t, testPGTestRun(t, func(tb testing.TB) { pgtest.Conn(tb, bad) }))
		})
	}
}
