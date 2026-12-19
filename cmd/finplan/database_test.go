package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"finplan/internal/pgtest"
	"finplan/internal/storage"
	"finplan/internal/testutil"
)

func clearDatabaseEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{"FINPLAN_DATABASE_DRIVER", "FINPLAN_DATABASE_URL", "FINPLAN_DATABASE_PATH"} {
		t.Setenv(name, "")
	}
}

func TestDatabaseConfiguration(t *testing.T) {
	open := func(flag string) (*storage.Store, string, error) {
		var args []string
		if flag != "" {
			args = []string{"--database-path", flag}
		}
		c, err := testConfig(t, args, func() (string, error) {
			t.Fatal("unexpected SQLite fallback")
			return "", nil
		})
		if err != nil {
			return nil, "", err
		}
		return openDatabase(c.Database)
	}
	const secret = "postgres://user:secret@127.0.0.1/example" // #nosec G101 -- Fake credentials exercise redaction.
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
			t.Setenv("FINPLAN_DATABASE_DRIVER", tc.driver)
			t.Setenv("FINPLAN_DATABASE_PATH", tc.path)
			t.Setenv("FINPLAN_DATABASE_URL", tc.raw)
			store, label, err := open(tc.flag)
			if err == nil || store != nil || strings.Contains(label, "secret") || strings.Contains(err.Error(), "secret") {
				t.Fatal("expected sanitized configuration failure")
			}
		})
	}

	clearDatabaseEnv(t)
	path := filepath.Join(t.TempDir(), "new", "plans.db")
	t.Setenv("FINPLAN_DATABASE_PATH", path)
	t.Setenv("FINPLAN_DATABASE_DRIVER", "sqlite")
	for _, flag := range []string{"", path + ".override"} {
		store, label, err := open(flag)
		if err != nil {
			t.Fatal(err)
		}
		testutil.Close(t, store)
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
	_, err := testConfig(t, []string{"--database-path", root + "/current/../unintended/plans.db"}, nil)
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
	t.Setenv("FINPLAN_DATABASE_PATH", "/data/finplan.db")
	t.Setenv("FINPLAN_DATABASE_DRIVER", "postgres")
	t.Setenv("FINPLAN_DATABASE_URL", pgtest.URL(t))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var output, diagnostics bytes.Buffer
	if err := run(ctx, []string{"--server-port=0"}, &output, &diagnostics, nil); err == nil || !strings.Contains(err.Error(), "FINPLAN_DATABASE_PATH") {
		t.Fatalf("expected the inherited SQLite path to conflict, got %v", err)
	}
	// Equivalent to passing -e FINPLAN_DATABASE_PATH= in the documented Docker command.
	t.Setenv("FINPLAN_DATABASE_PATH", "")
	if err := run(ctx, []string{"--server-port=0"}, &output, &diagnostics, nil); err != nil {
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
	t.Setenv("FINPLAN_DATABASE_PATH", path)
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
	defer testutil.Close(t, db)
	owner, err := db.ForIdentity(ctx, "google", "https://accounts.google.com", "subject")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(path)
	t.Setenv("FINPLAN_DATABASE_PATH", dir+"/../"+filepath.Base(dir)+"/hosted.db")
	if command("suspend", "subject") == nil || owner.CheckAccess(ctx) != nil {
		t.Fatal("accepted parent traversal in owner database path")
	}
	t.Setenv("FINPLAN_DATABASE_PATH", path)
	if command("suspend", "unknown") == nil || command("remove", "subject") == nil {
		t.Fatal("invalid operation")
	}
	if command("suspend", "subject") != nil || !errors.Is(owner.CheckAccess(ctx), storage.ErrAccessRevoked) {
		t.Fatal("suspension failed")
	}
	if command("enable", "subject") != nil || !errors.Is(owner.CheckAccess(ctx), storage.ErrAccessRevoked) {
		t.Fatal("old session restored")
	}
	if _, err = db.ForIdentity(ctx, "google", "https://accounts.google.com", "subject"); err != nil {
		t.Fatal(err)
	}
}

func TestOwnerSourcesAndFailures(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "owner.db")
	store, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, store)
	owner, err := store.ForIdentity(t.Context(), "google", "https://accounts.google.com", "subject")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "owner.yaml")
	if err := os.WriteFile(file, []byte("server: {port: invalid}\ndatabase: {path: '"+path+"'}"), 0600); err != nil {
		t.Fatal(err)
	}
	command := func(ctx context.Context, args ...string) error {
		return run(ctx, args, io.Discard, io.Discard, nil)
	}
	if err := command(t.Context(), "--config", file, "owner", "suspend", "subject"); err != nil || !errors.Is(owner.CheckAccess(t.Context()), storage.ErrAccessRevoked) {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"owner", "enable", " "}, {"owner", "enable", "subject"}, {"owner", "enable", "subject", "--database-path", "missing.db"},
		{"owner", "suspend", "subject", "--database-path", filepath.Join(dir, "missing", "db")},
		{"owner", "enable", "subject", "--database-driver=postgres", "--database-url=invalid"},
		{"owner", "suspend"}, {"owner", "enable", "subject", "--config", "missing.yaml"},
	} {
		if command(t.Context(), args...) == nil {
			t.Error(args)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := command(ctx, "owner", "enable", "subject", "--database-path", path); err == nil || !strings.Contains(err.Error(), "cannot update owner") {
		t.Fatal(err)
	}
}

func TestInvalidSQLiteFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "corrupt.db")
	if err := os.WriteFile(path, []byte(strings.Repeat("SECRET", 100)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := openSQLite(path); err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatal(err)
	}
}

func TestSQLiteOpenErrorRedaction(t *testing.T) {
	err := fmt.Errorf("private/database.db: %w", storage.ErrSQLitePermissions)
	if !errors.Is(sqliteOpenError(err), storage.ErrSQLitePermissions) {
		t.Fatal("expected safe permission advice without path")
	}
	if strings.Contains(sqliteOpenError(io.ErrUnexpectedEOF).Error(), io.ErrUnexpectedEOF.Error()) {
		t.Fatal("driver details disclosed")
	}
}
