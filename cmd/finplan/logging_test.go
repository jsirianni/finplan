package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"finplan/internal/finance"
	"finplan/internal/web"
)

type failedCloser struct{}

func (failedCloser) Close() error { return errors.New("private failure") }

func TestCloseFailureIsRedacted(t *testing.T) {
	var out bytes.Buffer
	newLogs(&out, &out).closeResource(failedCloser{}, "database")
	if !strings.Contains(out.String(), "database") || strings.Contains(out.String(), "private") {
		t.Fatal("expected redacted close failure")
	}
}

func TestLogTimestampUTC(t *testing.T) {
	var out bytes.Buffer
	logs := newLogs(&out, &out)
	when := time.Date(2026, 1, 31, 23, 30, 0, 123456789, time.FixedZone("test", -5*3600))
	record := slog.NewRecord(when, slog.LevelInfo, "timestamp", 0)
	if err := logs.out.Handler().Handle(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	var got struct{ Time string }
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if want := when.UTC().Format(time.RFC3339Nano); got.Time != want {
		t.Fatalf("timestamp = %q, want %q", got.Time, want)
	}
}

func TestRuntimeLogs(t *testing.T) {
	clearDatabaseEnv(t)
	for _, key := range []string{"FINPLAN_SERVER_PORT", "FINPLAN_SERVER_PUBLIC_URL", "FINPLAN_SERVER_BIND"} {
		t.Setenv(key, "")
	}
	var out, diag bytes.Buffer
	check := func(b *bytes.Buffer, level string, messages ...string) {
		t.Helper()
		for _, msg := range messages {
			line, err := b.ReadString('\n')
			var rec struct{ Time, Level, Msg string }
			if err != nil || json.Unmarshal([]byte(line), &rec) != nil || rec.Msg != msg || rec.Level != level || strings.Contains(line, "SECRET") {
				t.Fatalf("unexpected record %q, wanted %s %s", line, level, msg)
			}
			if _, err := time.Parse(time.RFC3339Nano, rec.Time); err != nil || !strings.HasSuffix(rec.Time, "Z") {
				t.Fatal(rec.Time)
			}
		}
		if b.Len() != 0 {
			t.Fatalf("extra output %s", b.String())
		}
	}
	root := func() (string, error) { return t.TempDir(), nil }
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := run(ctx, []string{"--server-port", "0"}, &out, &diag, root); err != nil {
		t.Fatal(err)
	}
	check(&out, "INFO", "starting", "listening", "shutdown complete")
	check(&diag, "ERROR")
	if err := run(ctx, []string{"--server-port", "SECRET"}, &out, &diag, root); err == nil {
		t.Fatal("bad port succeeded")
	}
	check(&diag, "ERROR", "startup failed")
	if err := run(ctx, nil, &out, &diag, func() (string, error) { return "", errors.New("postgres://SECRET") }); err == nil {
		t.Fatal("missing config dir succeeded")
	}
	check(&out, "INFO")
	check(&diag, "ERROR", "startup failed")
	logs := newLogs(&out, &diag)
	log.New(serverDiagnostics{logs.err}, "", 0).Print("panic: cookie=SECRET\nplan=SECRET")
	if logs.finish(errors.New("token=SECRET")) == nil {
		t.Fatal("lost error")
	}
	check(&diag, "ERROR", "HTTP server diagnostic", "HTTP server stopped unexpectedly")
	check(&out, "INFO")
	if err := run(ctx, []string{"--help"}, &out, &diag, root); err != nil || !strings.Contains(out.String(), "Usage") {
		t.Fatal(err, out.String())
	}
	check(&diag, "ERROR")
}

type failingStore struct{ web.PlanStore }

func (failingStore) Get(context.Context, string) (finance.Plan, error) {
	return finance.Plan{}, errors.New("database SECRET")
}

func (failingStore) Duplicate(context.Context, string, string) (finance.Plan, error) {
	return finance.Plan{}, errors.New("database SECRET")
}

func TestHTTPServerErrors(t *testing.T) {
	var out, diag bytes.Buffer
	handler := newLogs(&out, &diag).logServerErrors(web.New(failingStore{}, 8080))
	request := func(method, path, body string, want int) {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), method, "http://localhost:8080"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("got status %d, want %d", w.Code, want)
		}
	}

	const path = "/api/v1/plans/SECRET/duplicate?token=SECRET"
	request("GET", "/api/v1/benefit?earnings=1&years=1&age=62", "", http.StatusOK)
	request("POST", path, "{", http.StatusBadRequest)
	if diag.Len() != 0 {
		t.Fatalf("unexpected diagnostic %s", diag.String())
	}
	for _, tc := range []struct{ method, path, body, route string }{
		{"POST", path, `{"Name":"SECRET"}`, "POST /api/v1/plans/{id}/duplicate"},
		{"PATCH", "/api/v1/plans/SECRET/assets/42", `{"Revision":1,"Asset":{"Name":"SECRET","Amount":987654321}}`, "PATCH /api/v1/plans/{id}/assets/{position}"},
	} {
		diag.Reset()
		request(tc.method, tc.path, tc.body, http.StatusInternalServerError)
		var record struct {
			Level, Method, Route string
			Status               int
		}
		if err := json.Unmarshal(diag.Bytes(), &record); err != nil || strings.Count(diag.String(), "\n") != 1 ||
			record.Level != "ERROR" || record.Status != 500 || record.Method != tc.method || record.Route != tc.route ||
			strings.Contains(diag.String(), "SECRET") || strings.Contains(diag.String(), "987654321") || out.Len() != 0 {
			t.Fatalf("unexpected HTTP logs: stdout=%q stderr=%q", out.String(), diag.String())
		}
	}
}

func TestUnknownMethodDiagnostics(t *testing.T) {
	var buf bytes.Buffer
	h := newLogs(&buf, &buf).logServerErrors(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), "PRIVATE", "/PRIVATE?secret", nil))
	if strings.Contains(buf.String(), "PRIVATE") || !strings.Contains(buf.String(), "unavailable") || !strings.Contains(buf.String(), "other") {
		t.Fatal("unsafe diagnostics")
	}
}
