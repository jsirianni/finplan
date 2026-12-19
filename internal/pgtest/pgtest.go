// Package pgtest provides isolated, disposable PostgreSQL schemas for integration tests.
package pgtest

import (
	"context"
	"crypto/rand"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// URL returns a connection URL scoped to a new schema, removed at cleanup.
// No runtime Finplan settings are used, even when tests run in a developer shell.
func URL(t *testing.T) string {
	t.Helper()
	raw := os.Getenv("FINPLAN_TEST_POSTGRES_URL")
	if raw == "" {
		t.Skip("set FINPLAN_TEST_POSTGRES_URL to run PostgreSQL integration tests")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.Path == "" || u.User.Username() == "" ||
		(u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("invalid FINPLAN_TEST_POSTGRES_URL")
	}
	q := u.Query()
	if !q.Has("sslmode") {
		q.Set("sslmode", "verify-full")
	}
	u.RawQuery = q.Encode()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatal("cannot connect to FINPLAN_TEST_POSTGRES_URL")
	}
	schema := "finplan_test_" + strings.ToLower(rand.Text())
	name := pgx.Identifier{schema}.Sanitize()
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+name); err != nil {
		_ = conn.Close(ctx)
		t.Fatal("cannot create test schema", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		defer func() {
			if err := conn.Close(ctx); err != nil {
				t.Error("cannot close test connection")
			}
		}()
		if _, err := conn.Exec(ctx, "DROP SCHEMA "+name+" CASCADE"); err != nil {
			t.Error("cannot remove test schema", err)
		}
	})
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}
