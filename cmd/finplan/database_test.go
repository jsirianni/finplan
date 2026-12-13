package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"finplan/internal/pgtest"
)

func clearDatabaseEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{"FINPLAN_DB_DRIVER", "FINPLAN_DB_URL", "FINPLAN_DB_PATH"} {
		t.Setenv(name, "")
	}
}

func TestDatabaseConfiguration(t *testing.T) {
	const secret = "postgres://user:secret@127.0.0.1/example"
	for _, tc := range []struct {
		name, driver, path, raw, flag string
	}{
		{"unknown", "mysql", "", "", ""},
		{"absent URL", "postgres", "", "", ""},
		{"missing driver", "", "", secret, ""},
		{"URL on SQLite", "sqlite", "", secret, ""},
		{"path on PostgreSQL", "postgres", "app.db", secret, ""},
		{"flag on PostgreSQL", "postgres", "", secret, "app.db"},
		{"URL as file", "sqlite", secret, "", ""},
		{"malformed URL", "postgres", "", "postgres://user:secret@%xx/", ""},
		{"empty path", "sqlite", "  ", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FINPLAN_DB_DRIVER", tc.driver)
			t.Setenv("FINPLAN_DB_PATH", tc.path)
			t.Setenv("FINPLAN_DB_URL", tc.raw)
			store, label, err := openDatabase(tc.flag, func() (string, error) {
				t.Fatal("unexpected SQLite fallback")
				return "", nil
			})
			if err == nil || store != nil || strings.Contains(label, "secret") || strings.Contains(err.Error(), "secret") {
				t.Fatal("expected sanitized configuration failure")
			}
		})
	}

	clearDatabaseEnv(t)
	path := filepath.Join(t.TempDir(), "new", "plans.db")
	t.Setenv("FINPLAN_DB_PATH", path)
	t.Setenv("FINPLAN_DB_DRIVER", "sqlite")
	for _, flag := range []string{"", path + ".override"} {
		store, label, err := openDatabase(flag, nil)
		if err != nil {
			t.Fatal(err)
		}
		store.Close()
		if _, err := os.Stat(label); err != nil || (flag != "" && label != flag) || (flag == "" && label != path) {
			t.Fatal(label, err)
		}
	}
}

func TestPostgresStartup(t *testing.T) {
	clearDatabaseEnv(t)
	t.Setenv("FINPLAN_DB_DRIVER", "postgres")
	t.Setenv("FINPLAN_DB_URL", pgtest.URL(t))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var output bytes.Buffer
	if err := run(ctx, []string{"--port=0"}, &output, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "Database: PostgreSQL\n") || strings.Contains(output.String(), "postgres://") {
		t.Fatal("expected a PostgreSQL banner without connection details")
	}
}
