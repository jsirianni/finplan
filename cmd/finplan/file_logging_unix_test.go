//go:build unix

package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"finplan/internal/config"
	"finplan/internal/storage"
)

func TestNewLogDoesNotWriteThroughDirectoryAlias(t *testing.T) {
	for _, suffix := range []string{"", "-wal", "-shm", "-journal", ".migrate.lock"} {
		dir := t.TempDir()
		alias := filepath.Join(dir, "alias")
		if err := os.Symlink(dir, alias); err != nil {
			t.Fatal(err)
		}
		db := filepath.Join(dir, "plans.db")
		log := filepath.Join(alias, "plans.db"+suffix)
		assertLogStartupFailure(t, db, log)
		if info, err := os.Stat(db + suffix); err == nil && info.Size() != 0 {
			t.Fatal("wrote log records into SQLite file", suffix)
		}
	}
}

func TestLogRejectsExistingMigrationLockAlias(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "plans.db")
	lock := db + ".migrate.lock"
	log := filepath.Join(dir, "server.log")
	if err := os.WriteFile(lock, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(lock, log); err != nil {
		t.Fatal(err)
	}
	assertLogStartupFailure(t, db, log)
	if info, err := os.Stat(lock); err != nil || info.Size() != 0 {
		t.Fatal("migration lock changed during log startup", err)
	}
}

func TestInitialRolloverFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory mode restrictions")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "blocked.log")
	if err := os.WriteFile(log, bytes.Repeat([]byte("x"), 1<<20), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0500); err != nil { // #nosec G302 -- Owner needs directory traversal to test read-only access.
		t.Fatal(err)
	}
	defer func() {
		if err := os.Chmod(dir, 0700); err != nil {
			t.Error(err)
		}
	}() // #nosec G302 -- Restore private directory access for cleanup.
	assertLogStartupFailure(t, filepath.Join(dir, "plans.db"), log)
}

func assertLogStartupFailure(t *testing.T, db, log string) {
	t.Helper()
	args := []string{"--logging-output=file", "--logging-file-path", log, "--logging-file-rotation-max-size-mb=1", "--database-path", db}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var diag bytes.Buffer
	called := false
	open := func(config.Database) (*storage.Store, string, error) {
		called = true
		return nil, "", context.Canceled
	}
	err := startWithDatabase(ctx, args, io.Discard, &diag, nil, nil, open)
	if err == nil || called || diag.Len() == 0 || strings.Contains(diag.String(), log) {
		t.Errorf("database opened=%t, error=%v, diagnostics=%s", called, err, diag.String())
	}
}
