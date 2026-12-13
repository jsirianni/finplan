//go:build unix

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"finplan/internal/storage"
)

func TestUnsafeSQLiteFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "unsafe.db")
	if err := os.Symlink("missing", path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := openSQLite(path); !errors.Is(err, storage.ErrSQLitePermissions) {
		t.Fatal(err)
	}
}
