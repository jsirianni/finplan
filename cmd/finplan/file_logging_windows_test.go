package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"finplan/internal/config"
)

func TestNewLogCaseAlias(t *testing.T) {
	dir := t.TempDir()
	c := config.Config{Logging: config.Logging{Path: filepath.Join(dir, "PLANS.db")}}
	c.Database.Path = filepath.Join(dir, "plans.db")
	if prepareLog(c) {
		if _, err := os.Stat(c.Database.Path); os.IsNotExist(err) {
			t.Skip("case-sensitive filesystem")
		}
		t.Fatal("log may overwrite the database")
	}
}

func TestInitialRolloverFailure(t *testing.T) {
	// The file fits on NTFS but adding the rotation timestamp exceeds the
	// 255-character component limit. Startup must fail before serving.
	path := filepath.Join(t.TempDir(), strings.Repeat("a", 245)+".log")
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), 1<<20), 0600); err != nil {
		t.Fatal(err)
	}
	c := config.Config{Logging: config.Logging{Output: "file", Path: path, MaxSizeMB: 1}}
	err := withServerLogs(t.Context(), c, newLogs(io.Discard, io.Discard), func(runtimeLogs) error {
		t.Fatal("server started without a writable log")
		return nil
	})
	if err == nil || err.Error() != "cannot write first server log record" {
		t.Fatal("wrong startup error", err)
	}
}
