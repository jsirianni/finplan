package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"finplan/internal/finance"
	"finplan/internal/pgtest"
	"finplan/internal/storage"
	"finplan/internal/testutil"
)

// Use a real binary and the public API. TestMain removes inherited Finplan
// configuration, and only pgtest.URL may supply a PostgreSQL connection.
func buildFinplan(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "finplan.exe")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, ".") // #nosec G204 -- Build this package into the test directory.
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	return binary
}

func TestMigrationLifecycle(t *testing.T) {
	binary := buildFinplan(t)
	for _, driver := range []string{"sqlite", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			t.Setenv("FINPLAN_DATABASE_DRIVER", driver)
			t.Run("conflict", func(t *testing.T) {
				db := lifecycleDatabase(t, driver)
				if _, err := db.ExecContext(t.Context(), "CREATE TABLE assets (conflict INTEGER)"); err != nil {
					t.Fatal(err)
				}
				expectStartupFailure(t, binary)
				if _, err := db.ExecContext(t.Context(), "DROP TABLE assets"); err != nil {
					t.Fatal(err)
				}
				_, stop := startBinary(t, binary)
				stop()
			})
			testLifecycle(t, binary, lifecycleDatabase(t, driver))
		})
	}
}

func lifecycleDatabase(t *testing.T, driver string) *sql.DB {
	t.Helper()
	var db *sql.DB
	var err error
	if driver == "postgres" {
		raw := pgtest.URL(t)
		t.Setenv("FINPLAN_DATABASE_URL", raw)
		db, err = sql.Open("pgx", raw)
	} else {
		path := filepath.Join(t.TempDir(), "private.db")
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("FINPLAN_DATABASE_PATH", path)
		db, err = sql.Open("sqlite", path)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testutil.Close(t, db) })
	return db
}

func expectStartupFailure(t *testing.T, binary string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, binary, "--server-port=0").CombinedOutput()
	var exit *exec.ExitError
	if ctx.Err() != nil || !errors.As(err, &exit) || exit.ExitCode() != 1 || !bytes.Contains(out, []byte("startup failed")) {
		t.Fatal("expected a startup failure before serving")
	}
	for _, forbidden := range []string{"listening", "postgres://", "postgresql://", "private.db", "CREATE TABLE", "SQLSTATE"} {
		if bytes.Contains(out, []byte(forbidden)) {
			t.Fatal("unexpected startup output or leaked database details")
		}
	}
}

func testLifecycle(t *testing.T, binary string, db *sql.DB) {
	t.Helper()
	execSQL := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	url, stop := startBinary(t, binary)
	var plans []storage.Summary
	request := func(method, path string, body, result any) {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(t.Context(), method, url+"api/v1/"+path, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", strings.TrimSuffix(url, "/"))
		req.Header.Set("Content-Type", "application/json")
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := resp.Body.Close(); err != nil {
				t.Error(err)
			}
		}()
		if resp.StatusCode != http.StatusOK {
			t.Fatal(method, path, resp.Status)
		}
		if result != nil {
			if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
				t.Fatal(err)
			}
		}
	}
	request("GET", "plans", nil, &plans)
	if len(plans) != 1 || plans[0].Name != "Baseline" {
		t.Fatal(plans)
	}
	baseline := plans[0]
	var plan, saved finance.Plan
	request("POST", "plans", map[string]string{"Name": "Persist"}, &plan)
	plan.Spending = 5_000_000
	plan.People[0].Income = 10_000_000
	plan.LifeAge = 35
	request("PUT", "plans/"+plan.ID, plan, &saved)
	prefs := storage.Preferences{Selected: saved.ID, Theme: "dark", Real: true}
	request("PUT", "preferences", prefs, nil)
	stop()

	execSQL("INSERT INTO goose_db_version (version_id,is_applied) VALUES (99999,TRUE)")
	expectStartupFailure(t, binary)
	execSQL("DELETE FROM goose_db_version WHERE version_id=99999")
	for range 2 {
		url, stop = startBinary(t, binary)
		request("GET", "plans", nil, &plans)
		if len(plans) != 2 || plans[0] != baseline || plans[1].ID != saved.ID {
			t.Fatal("plan list changed on restart", plans)
		}
		var got finance.Plan
		request("GET", "plans/"+plan.ID, nil, &got)
		var settings storage.Preferences
		request("GET", "preferences", nil, &settings)
		if !reflect.DeepEqual(got, saved) || prefs != settings {
			t.Fatal("plan, revision or preferences changed on restart")
		}
		var projection finance.Projection
		request("POST", "project", got, &projection)
		if len(projection.Rows) != 4 || projection.Rows[1].Assets != 5_000_000 {
			t.Fatal("unexpected projection after restart")
		}
		stop()
		var duplicates int
		if err := db.QueryRowContext(t.Context(), "SELECT count(*)-count(DISTINCT version_id) FROM goose_db_version").Scan(&duplicates); err != nil || duplicates != 0 {
			t.Fatal("unexpected migration history", err)
		}
	}
}

func startBinary(t *testing.T, binary string) (string, func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, binary, "--server-port=0")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := sync.OnceFunc(func() {
		cancel()
		_ = cmd.Wait()
	})
	t.Cleanup(stop)
	decoder := json.NewDecoder(stdout)
	for {
		var record struct{ Msg, URL string }
		if err := decoder.Decode(&record); err != nil {
			t.Fatal("server failed before readiness", err)
		}
		if record.Msg == "listening" && strings.HasPrefix(record.URL, "http://127.0.0.1:") {
			return record.URL, stop
		}
	}
}
