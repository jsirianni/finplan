package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"finplan/internal/config"
	"finplan/internal/testutil"
)

func TestFileServerLifecycle(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "logs", "server.log")
	file := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(file, []byte("logging:\n  output: file\n  file:\n    path: '"+path+"'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"--config", file, "--database-path=:memory:", "--server-port=0"}
	var out, diag bytes.Buffer
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := run(ctx, args, &out, &diag, nil); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx, append(args, "--database-path="+dir), &out, &diag, nil); err == nil {
		t.Fatal("accepted directory as SQLite file")
	}
	if out.Len() != 0 || diag.Len() != 0 {
		t.Fatal(out.String(), diag.String())
	}
	// Both successful shutdown and failed startup must release the handle.
	moved := filepath.Join(dir, "after.log")
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(moved) // #nosec G304 -- Rotated log under the test directory.
	if err != nil || bytes.Contains(data, []byte(dir)) {
		t.Fatal(err, string(data))
	}
	records := bytes.Split(bytes.TrimSpace(data), []byte("\n"))
	want := []string{"starting", "listening", "shutdown complete", "starting", "startup failed"}
	if len(records) != len(want) {
		t.Fatal(string(data))
	}
	for i, line := range records {
		var rec struct{ Msg, Level, Time string }
		level := "INFO"
		if i == len(records)-1 {
			level = "ERROR"
		}
		if json.Unmarshal(line, &rec) != nil || rec.Msg != want[i] || rec.Level != level || !strings.HasSuffix(rec.Time, "Z") {
			t.Fatal(string(line))
		}
	}
	if err := run(ctx, []string{"owner", "enable", "subject", "--config", file}, &out, &diag, nil); err == nil || diag.Len() == 0 {
		t.Fatal("expected owner diagnostic")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("owner opened server log")
	}
}

func TestLogStartupFailures(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "SECRET.yaml")
	if err := os.WriteFile(file, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(dir, "data.db")
	for _, path := range []string{
		dir, file, filepath.Join(dir, strings.Repeat("a", 300)), filepath.Join(file, "sub", "SECRET.log"),
		db, db + "-wal", db + "-journal", db + "-shm", db + ".migrate.lock",
	} {
		var diag bytes.Buffer
		args := []string{"--config", file, "--logging-output=file", "--logging-file-path", path, "--database-path", db}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := run(ctx, args, io.Discard, &diag, nil); err == nil || !strings.Contains(diag.String(), "logging.file.path") || strings.Contains(diag.String(), "SECRET") {
			t.Fatal(path, err, diag.String())
		}
	}
	for _, path := range []string{db, db + ".migrate.lock"} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("created before logging validation", path)
		}
	}
}

func TestFileConcurrency(t *testing.T) {
	c := config.Config{Logging: config.Logging{Output: "file", Path: filepath.Join(t.TempDir(), "server.log"), MaxSizeMB: 1}}
	var diag bytes.Buffer
	err := withServerLogs(t.Context(), c, newLogs(io.Discard, &diag), func(l runtimeLogs) error {
		var wg sync.WaitGroup
		for i := range 64 {
			wg.Go(func() {
				l.out.Info("event", "id", i)
				_, _ = serverDiagnostics{l.err}.Write([]byte("SECRET"))
			})
		}
		wg.Wait()
		return nil
	})
	if err != nil || diag.Len() != 0 {
		t.Fatal(err, diag.String())
	}
	data, err := os.ReadFile(c.Logging.Path)
	if err != nil || bytes.Count(data, []byte("\n")) != 129 || bytes.Contains(data, []byte("SECRET")) {
		t.Fatal(err, string(data))
	}
	for line := range bytes.SplitSeq(bytes.TrimSpace(data), []byte("\n")) {
		if !json.Valid(line) {
			t.Fatal(string(line))
		}
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("SECRET") }
func TestLogWriteFailure(t *testing.T) {
	var diag bytes.Buffer
	w := logSink{brokenWriter{}, newLogs(io.Discard, &diag).err}
	newLogs(w, w).out.Info("message")
	if !strings.Contains(diag.String(), "cannot write server log") || strings.Contains(diag.String(), "SECRET") {
		t.Fatal(diag.String())
	}
}

func TestRotationAndRetention(t *testing.T) {
	for _, test := range []struct {
		age, backups int
		compress     bool
	}{{30, 1, true}, {1, 10, false}} {
		t.Run(fmt.Sprintf("age-%d", test.age), func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "finplan.log")
			old := filepath.Join(dir, "finplan-"+time.Now().UTC().Add(-72*time.Hour).Format("2006-01-02T15-04-05.000")+".log")
			if err := os.WriteFile(old, []byte("expired"), 0600); err != nil {
				t.Fatal(err)
			}
			w := rotatingFile(config.Logging{Path: path, MaxSizeMB: 1, MaxBackups: test.backups, MaxAgeDays: test.age, Compress: test.compress})
			defer testutil.Close(t, w)
			before := bytes.Repeat([]byte("x"), 1024*1024)
			if _, err := w.Write(before); err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write([]byte("after")); err != nil {
				t.Fatal(err)
			}
			// Lumberjack prunes and compresses asynchronously.
			deadline := time.Now().Add(10 * time.Second)
			for {
				if rotationComplete(dir, before, test.compress) {
					break
				}
				if time.Now().After(deadline) {
					files, _ := os.ReadDir(dir)
					t.Fatal(files)
				}
				time.Sleep(20 * time.Millisecond)
			}
			data, err := os.ReadFile(path) // #nosec G304 -- Log path under the test directory.
			if err != nil || string(data) != "after" {
				t.Fatal(err, string(data))
			}
		})
	}
}

func rotationComplete(dir string, want []byte, compressed bool) bool {
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 2 {
		return false
	}
	for _, f := range files {
		if f.Name() == "finplan.log" || strings.HasSuffix(f.Name(), ".gz") != compressed {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, f.Name())) // #nosec G304 -- Only inspect this test's log directory.
		if err != nil {
			return false
		}
		if compressed {
			r, err := gzip.NewReader(bytes.NewReader(data))
			if err != nil {
				return false
			}
			data, err = io.ReadAll(r)
			if closeErr := r.Close(); err != nil || closeErr != nil {
				return false
			}
		}
		return bytes.Equal(data, want)
	}
	return false
}
