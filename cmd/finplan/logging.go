package main

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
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

// Report shutdown failures without logging potentially sensitive driver errors.
func (l runtimeLogs) closeResource(c io.Closer, resource string) {
	if err := c.Close(); err != nil {
		l.err.Error("cannot close resource", "resource", resource)
	}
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

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 && code >= 200 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(p)
}

// Log the mux pattern only. The URL may contain private IDs or query values.
func (l runtimeLogs) logServerErrors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		response := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(response, r)
		if response.status >= 500 && response.status < 600 {
			method, pattern := r.Method, r.Pattern
			switch method {
			case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE":
			default:
				method = "other"
			}
			if pattern == "" {
				pattern = "unavailable"
			}
			l.err.Error("HTTP request failed", "status", response.status, "method", method, "route", pattern)
		}
	})
}
