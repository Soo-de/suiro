// Package pgtest gives tests a PostgreSQL schema of their own in the database
// SUIRO_TEST_DATABASE_URL names. Import it from tests only.
package pgtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	urlKey = "SUIRO_TEST_DATABASE_URL"
	// timeout bounds what the helper does on the database itself.
	timeout = 30 * time.Second
)

// URL returns SUIRO_TEST_DATABASE_URL with a fresh schema of its own as
// search_path; the schema is dropped in a cleanup. Unset, it skips t, or fails
// it when CI is set. It never prints the URL.
func URL(t testing.TB) string {
	t.Helper()
	base := os.Getenv(urlKey)
	if base == "" {
		if os.Getenv("CI") != "" {
			t.Fatal(urlKey + " is not set, and CI must run the PostgreSQL tests")
		}
		t.Skip(urlKey + " is not set; skipping the PostgreSQL tests (a postgres:// URL of a database the tests may create schemas in)")
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal(urlKey + " is not a postgres:// URL")
	}

	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		t.Fatal(err)
	}
	schema := "suiro_test_" + hex.EncodeToString(random)
	name := pgx.Identifier{schema}.Sanitize()
	if err := exec(base, "CREATE SCHEMA "+name); err != nil {
		t.Fatal(failure("create the test schema", err))
	}
	t.Cleanup(func() {
		if err := exec(base, "DROP SCHEMA "+name+" CASCADE"); err != nil {
			t.Error(failure("drop the test schema", err))
		}
	})

	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}

// failure says what failed, with the SQLSTATE if the server gave one. It leaves
// out err's text, which can quote the URL.
func failure(what string, err error) string {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return what + " failed (SQLSTATE " + pg.Code + ")"
	}
	return what + " failed"
}

// exec runs one statement on a connection of its own. It does not use the
// test's context, which is already cancelled in a cleanup.
func exec(url, sql string) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()
	_, err = conn.Exec(ctx, sql)
	return err
}

// Conn opens a connection to url, closed in a cleanup, for tests that inspect
// tables.
func Conn(t testing.TB, url string) *pgx.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(failure("connect to the test database", err))
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		if err := conn.Close(ctx); err != nil {
			t.Error(failure("close the test connection", err))
		}
	})
	return conn
}
