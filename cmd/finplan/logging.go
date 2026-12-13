package main

import (
	"errors"
	"io"
	"log/slog"
)

type runtimeLogs struct{ out, err *slog.Logger }

func newLogs(stdout, stderr io.Writer) runtimeLogs {
	options := &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey {
			a.Value = slog.TimeValue(a.Value.Time().UTC())
		}
		return a
	}}
	return runtimeLogs{slog.New(slog.NewJSONHandler(stdout, options)), slog.New(slog.NewJSONHandler(stderr, options))}
}

// Only pass fixed operator guidance. Underlying errors may contain secrets.
func (l runtimeLogs) failure(reason string) error {
	l.err.Error("startup failed", "reason", reason)
	return errors.New(reason)
}
func (l runtimeLogs) finish(err error) error {
	if err != nil {
		l.err.Error("HTTP server stopped unexpectedly")
		return err
	}
	l.out.Info("shutdown complete")
	return nil
}

// net/http diagnostics can include arbitrary panic values or request data.
// Treat each write as one event, regardless of embedded newlines.
type serverDiagnostics struct{ logger *slog.Logger }

func (d serverDiagnostics) Write(p []byte) (int, error) {
	d.logger.Error("HTTP server diagnostic", "source", "net/http")
	return len(p), nil
}
