package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"finplan/internal/pgtest"
	"finplan/internal/storage"
)

func clearDatabaseEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{"FINPLAN_DB_DRIVER", "FINPLAN_DB_URL", "FINPLAN_DB_PATH"} {
		t.Setenv(name, "")
	}
}

func TestDatabaseConfiguration(t *testing.T) {
	open := func(flag string) (*storage.Store, string, error) {
		c, err := parseConfig([]string{"--db", flag}, io.Discard, os.Getenv, func() (string, error) {
			t.Fatal("unexpected SQLite fallback")
			return "", nil
		})
		if err != nil {
			return nil, "", err
		}
		return openDatabase(c.db)
	}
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
			store, label, err := open(tc.flag)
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
		store, label, err := open(flag)
		if err != nil {
			t.Fatal(err)
		}
		store.Close()
		want := path
		if flag != "" {
			want = flag
		}
		if _, err := os.Stat(want); err != nil || label != "SQLite" {
			t.Fatal(label, err)
		}
	}
}

func TestRejectParentTraversalBeforeMkdir(t *testing.T) {
	clearDatabaseEnv(t)
	root := t.TempDir()
	_, _, err := openDatabase(root + "/current/../unintended/plans.db")
	if err == nil || !strings.Contains(err.Error(), "..") {
		t.Fatal("expected SQLite path guidance", err)
	}
	if _, err := os.Stat(filepath.Join(root, "unintended")); !os.IsNotExist(err) {
		t.Fatal("created a directory before validating the path", err)
	}
}

func TestPostgresStartup(t *testing.T) {
	clearDatabaseEnv(t)
	// The release image supplies a SQLite path even without a mounted volume.
	t.Setenv("FINPLAN_DB_PATH", "/data/finplan.db")
	t.Setenv("FINPLAN_DB_DRIVER", "postgres")
	t.Setenv("FINPLAN_DB_URL", pgtest.URL(t))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var output, diagnostics bytes.Buffer
	if err := run(ctx, []string{"--port=0"}, &output, &diagnostics, nil); err == nil || !strings.Contains(err.Error(), "FINPLAN_DB_PATH") {
		t.Fatalf("expected the inherited SQLite path to conflict, got %v", err)
	}
	// Equivalent to passing -e FINPLAN_DB_PATH= in the documented Docker command.
	t.Setenv("FINPLAN_DB_PATH", "")
	if err := run(ctx, []string{"--port=0"}, &output, &diagnostics, nil); err != nil {
		t.Fatal(err)
	}
	for _, buf := range []*bytes.Buffer{&output, &diagnostics} {
		if strings.Contains(buf.String(), "postgres://") || strings.Contains(buf.String(), "postgresql://") {
			t.Fatal("logged PostgreSQL connection details")
		}
	}
	var listening bool
	for output.Len() > 0 {
		line, err := output.ReadBytes('\n')
		var record struct{ Msg, Database string }
		if err != nil || json.Unmarshal(line, &record) != nil {
			t.Fatal("expected JSON startup records")
		}
		if record.Msg == "listening" && record.Database == "PostgreSQL" {
			listening = true
		}
	}
	if !listening {
		t.Fatal("expected listening log to identify PostgreSQL")
	}
}

func TestOwnerCommand(t *testing.T) {
	clearDatabaseEnv(t)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "hosted.db")
	t.Setenv("FINPLAN_DB_PATH", path)
	t.Setenv("FINPLAN_AUTH_MODE", "invalid")
	command := func(args ...string) error {
		return run(ctx, append([]string{"owner"}, args...), io.Discard, io.Discard, nil)
	}
	if command("suspend", "subject") == nil {
		t.Fatal("missing database")
	}
	db, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	owner, err := db.ForIdentity(ctx, "google", "https://accounts.google.com", "subject")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(path)
	t.Setenv("FINPLAN_DB_PATH", dir+"/../"+filepath.Base(dir)+"/hosted.db")
	if command("suspend", "subject") == nil || owner.CheckAccess(ctx) != nil {
		t.Fatal("accepted parent traversal in owner database path")
	}
	t.Setenv("FINPLAN_DB_PATH", path)
	if command("suspend", "unknown") == nil || command("remove", "subject") == nil {
		t.Fatal("invalid operation")
	}
	if command("suspend", "subject") != nil || owner.CheckAccess(ctx) != storage.ErrAccessRevoked {
		t.Fatal("suspension failed")
	}
	if command("enable", "subject") != nil || owner.CheckAccess(ctx) != storage.ErrAccessRevoked {
		t.Fatal("old session restored")
	}
	if _, err = db.ForIdentity(ctx, "google", "https://accounts.google.com", "subject"); err != nil {
		t.Fatal(err)
	}
}
