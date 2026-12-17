//go:build postgres_tls

package main

import (
	"bytes"
	"context"
	"database/sql"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"finplan/internal/storage"
)

// scripts/postgres-tls-smoke.sh provisions the two schemas and the CA pair.
// Only this disposable role reaches Finplan, never the bootstrap connection.
func TestPostgresVerifiedTLS(t *testing.T) {
	raw := os.Getenv("FINPLAN_TEST_POSTGRES_URL")
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() != "127.0.0.1" || u.Path != "/tls_test" || u.User.Username() != "planner" ||
		u.Query().Get("sslmode") != "verify-full" || u.Query().Get("search_path") != "plans" {
		t.Fatal("run scripts/postgres-tls-smoke.sh to provision the dedicated fixture")
	}
	password, ok := u.User.Password()
	ca := u.Query().Get("sslrootcert")
	if !ok || password == "" || ca == "" {
		t.Fatal("missing fixture password or CA")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	open := func() *storage.Store {
		t.Helper()
		db, err := storage.OpenPostgres(raw)
		if err != nil {
			t.Fatal("could not open the verified application connection")
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	db := open()
	initial, err := db.Preferences(ctx)
	if err != nil || initial.Selected == "" {
		t.Fatal("missing initial selection")
	}
	plan, err := db.Get(ctx, initial.Selected)
	if err != nil || plan.Name != "Baseline" || plan.Revision != 1 {
		t.Fatal("missing initial plan")
	}
	plan.Name = "Verified TLS"
	plan.Spending = 1234567
	saved, err := db.Save(ctx, plan)
	if err != nil || saved.Revision != 2 || db.Close() != nil {
		t.Fatal("failed to save or close")
	}
	got, err := open().Get(ctx, saved.ID)
	if err != nil || !reflect.DeepEqual(got, saved) {
		t.Fatal("saved plan changed after reopening")
	}

	conn, err := sql.Open("pgx", raw)
	if err != nil {
		t.Fatal("cannot inspect disposable schema")
	}
	defer conn.Close()
	var verified bool
	err = conn.QueryRowContext(ctx, `SELECT current_schema() = 'plans'
		AND current_user = 'planner'
		AND NOT rolsuper AND NOT rolcreatedb AND NOT rolcreaterole
		AND (SELECT ssl FROM pg_stat_ssl WHERE pid = pg_backend_pid())
		AND EXISTS (SELECT 1 FROM plans.goose_db_version WHERE version_id > 0 AND is_applied)
		AND EXISTS (SELECT 1 FROM plans.plans WHERE id = $1 AND revision = 2)
		AND NOT has_schema_privilege('restricted', 'CREATE')
		FROM pg_roles WHERE rolname = current_user`, saved.ID).Scan(&verified)
	if err != nil || !verified {
		t.Fatal("expected TLS, restricted role, migration history and saved data in plans")
	}

	unrelated := filepath.Join(filepath.Dir(ca), "unrelated.pem")
	if _, err := os.Stat(unrelated); err != nil {
		t.Fatal("missing alternate trust root")
	}
	for _, tc := range []struct{ param, value, stage string }{
		{"sslrootcert", unrelated, "cannot connect to PostgreSQL"},
		{"search_path", "restricted", "PostgreSQL migration failed"},
	} {
		t.Run(tc.param, func(t *testing.T) {
			bad := *u
			query := u.Query()
			query.Set(tc.param, tc.value)
			bad.RawQuery = query.Encode()
			t.Setenv("FINPLAN_DATABASE_DRIVER", "postgres")
			t.Setenv("FINPLAN_DATABASE_URL", bad.String())
			var logs bytes.Buffer
			err := start(t.Context(), nil, &logs, &logs, func() (string, error) {
				t.Fatal("unexpected SQLite fallback")
				return "", nil
			}, func(string, string) (net.Listener, error) {
				t.Fatal("attempted to serve after database failure")
				return nil, nil
			})
			if err == nil || !strings.Contains(err.Error(), tc.stage) || !strings.Contains(logs.String(), "startup failed") {
				t.Fatal("expected a startup failure at the specified stage")
			}
			for _, private := range []string{password, "postgres://", "SQLSTATE", "planner@"} {
				if strings.Contains(logs.String()+err.Error(), private) {
					t.Fatal("startup leaked connection details")
				}
			}
		})
	}
}
