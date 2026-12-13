package main

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"finplan/internal/config"
	"gopkg.in/natefinch/lumberjack.v2"
)

func withServerLogs(c config.Config, console runtimeLogs, start func(runtimeLogs) error) error {
	if c.Logging.Output == "stdio" {
		return start(console)
	}
	if !prepareLog(c) {
		return console.failure("cannot open logging.file.path, use a writable log file separate from configuration and data")
	}
	file := rotatingFile(c.Logging)
	defer file.Close()
	sink := logSink{file, console.err}
	return start(newLogs(sink, sink))
}

// Lumberjack opens lazily and may rename an existing path if append fails.
// Check the destination before the first write, including SQLite sidecars.
func prepareLog(c config.Config) bool {
	path := c.Logging.Path
	info, err := os.Lstat(path)
	if err == nil && !info.Mode().IsRegular() {
		return false
	}
	protected := []string{c.Source}
	if db := c.Database.Path; db != "" && db != ":memory:" {
		protected = append(protected, db, db+"-journal", db+"-wal", db+"-shm")
	}
	for _, name := range protected {
		if name != "" && sameDestination(path, info, name) {
			return false
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return false
	}
	// #nosec G304 -- explicitly configured log destination, opened without truncation.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	return err == nil && f.Close() == nil
}

func sameDestination(path string, info os.FileInfo, name string) bool {
	if info != nil {
		other, err := os.Stat(name)
		return err == nil && os.SameFile(info, other)
	}
	a, errA := filepath.Abs(path)
	b, errB := filepath.Abs(name)
	return errA != nil || errB != nil || a == b
}

func rotatingFile(c config.Logging) *lumberjack.Logger {
	return &lumberjack.Logger{Filename: c.Path, MaxSize: c.MaxSizeMB, MaxBackups: c.MaxBackups, MaxAge: c.MaxAgeDays, Compress: c.Compress}
}

// slog discards write errors. Report failures directly to stderr without
// recursing through the file handler or exposing a path or raw error.
type logSink struct {
	file   io.Writer
	stderr *slog.Logger
}

func (s logSink) Write(p []byte) (int, error) {
	n, err := s.file.Write(p)
	if err != nil || n != len(p) {
		s.stderr.Error("cannot write server log file")
	}
	return n, err
}
