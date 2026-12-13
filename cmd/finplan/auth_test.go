package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"finplan/internal/storage"
	"github.com/coreos/go-oidc/v3/oidc"
)

type discovery bool

func (d discovery) RoundTrip(*http.Request) (*http.Response, error) {
	if !d {
		return nil, errors.New("discovery unavailable: SECRET")
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"issuer":"https://accounts.google.com"}`))}, nil
}

func TestAuthConfig(t *testing.T) {
	valid := map[string]string{"FINPLAN_AUTH_MODE": "google", "FINPLAN_PUBLIC_URL": "https://plans.example", "FINPLAN_GOOGLE_CLIENT_ID": "id", "FINPLAN_GOOGLE_CLIENT_SECRET": "private"}
	parse := func(values map[string]string) (authConfig, error) {
		return parseAuth(func(name string) (string, bool) { v, ok := values[name]; return v, ok })
	}
	cfg, err := parse(valid)
	if err != nil || cfg.origin.String() != "https://plans.example" || cfg.ttl != 12*time.Hour {
		t.Fatal(err)
	}
	for _, ok := range []discovery{false, true} {
		ctx := oidc.ClientContext(context.Background(), &http.Client{Transport: ok})
		_, err := cfg.hosted(ctx, nil)
		if (err == nil) != bool(ok) {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ key, value string }{
		{"FINPLAN_AUTH_MODE", "local"}, {"FINPLAN_AUTH_MODE", "other"}, {"FINPLAN_PUBLIC_URL", "http://plans.example"}, {"FINPLAN_PUBLIC_URL", "http://localhost:0"},
		{"FINPLAN_PUBLIC_URL", "http://127.0.0.1:65536"}, {"FINPLAN_PUBLIC_URL", "https://me:private@example.com"}, {"FINPLAN_PUBLIC_URL", "https://example.com/"},
		{"FINPLAN_PUBLIC_URL", "https://example.com?token=private"}, {"FINPLAN_PUBLIC_URL", "not a URL"}, {"FINPLAN_SESSION_TTL", "0s"}, {"FINPLAN_SESSION_TTL", "169h"},
		{"FINPLAN_PUBLIC_URL", "https://plans.example:443:443"}, {"FINPLAN_PUBLIC_URL", "https://2001:db8::1"},
		{"FINPLAN_PUBLIC_URL", "https://plans.example:0443"}, {"FINPLAN_PUBLIC_URL", "http://EXAMPLE.com:80"},
		{"FINPLAN_SESSION_TTL", "nonsense"}, {"FINPLAN_GOOGLE_CLIENT_SECRET", " private"}, {"FINPLAN_GOOGLE_CLIENT_SECRET", ""},
	} {
		v := maps.Clone(valid)
		v[tc.key] = tc.value
		if _, err := parse(v); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal(tc.key, err)
		}
	}
	for key := range valid {
		v := maps.Clone(valid)
		delete(v, key)
		if _, err := parse(v); err == nil {
			t.Fatal(key)
		}
	}
	for _, origin := range []string{"http://localhost:9090", "http://127.0.0.1:9191", "https://plans.example:9443"} {
		v := maps.Clone(valid)
		v["FINPLAN_PUBLIC_URL"] = origin
		v["FINPLAN_SESSION_TTL"] = "45m"
		cfg, err := parse(v)
		if err != nil || cfg.ttl != 45*time.Minute || cfg.origin.String() != origin {
			t.Fatal(origin, err)
		}
	}
	for raw, public := range map[string]string{
		"https://Plans.Example:443":  "https://plans.example",
		"https://PLANS.example:8443": "https://plans.example:8443",
		"http://LOCALHOST:80":        "http://localhost",
		"https://[2001:0db8::1]:443": "https://[2001:db8::1]",
	} {
		v := maps.Clone(valid)
		v["FINPLAN_PUBLIC_URL"] = raw
		cfg, err := parse(v)
		if err != nil {
			t.Fatal(raw, err)
		}
		ctx := oidc.ClientContext(context.Background(), &http.Client{Transport: discovery(true)})
		handler, err := cfg.hosted(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("GET", public+"/auth/login", nil)
		req.Header.Set("Origin", public)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		location, err := w.Result().Location()
		if w.Code != 302 || err != nil || location.Query().Get("redirect_uri") != public+"/auth/callback" {
			t.Fatal(raw, w.Code, location, err)
		}
	}
	for _, v := range []map[string]string{nil, {"FINPLAN_AUTH_MODE": "local"}, {"FINPLAN_PUBLIC_URL": "http://127.0.0.1:8080"}, {"FINPLAN_PUBLIC_URL": ""}} {
		if cfg, err := parse(v); err != nil || cfg.origin != nil {
			t.Fatal(err)
		}
	}
}

func hostedStartupEnv(t *testing.T) {
	t.Helper()
	clearDatabaseEnv(t)
	// Ignore additional runtime options as the server gains settings.
	// Empty auth variables are invalid, so remove them for this test.
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		upper := strings.ToUpper(name)
		if strings.HasPrefix(upper, "FINPLAN_") && !strings.HasPrefix(upper, "FINPLAN_TEST_") {
			t.Setenv(name, "")
			if err := os.Unsetenv(name); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Setenv("FINPLAN_DB_PATH", ":memory:")
	t.Setenv("FINPLAN_BIND", "127.0.0.1")
	t.Setenv("FINPLAN_PORT", "0")
	t.Setenv("FINPLAN_SESSION_TTL", "1h")
	t.Setenv("FINPLAN_AUTH_MODE", "google")
	t.Setenv("FINPLAN_GOOGLE_CLIENT_ID", "id")
	t.Setenv("FINPLAN_GOOGLE_CLIENT_SECRET", "private")
	t.Setenv("FINPLAN_PUBLIC_URL", "https://plans.example")
}

func TestHostedStartup(t *testing.T) {
	hostedStartupEnv(t)
	t.Setenv("FINPLAN_AUTH_MODE", "invalid")
	root := func() (string, error) { return t.TempDir(), nil }
	if err := run(context.Background(), []string{"--port", "0"}, io.Discard, io.Discard, root); err == nil {
		t.Fatal("unknown mode")
	}
	t.Setenv("FINPLAN_AUTH_MODE", "google")
	for _, ok := range []discovery{false, true} {
		ctx, cancel := context.WithCancel(oidc.ClientContext(context.Background(), &http.Client{Transport: ok}))
		cancel()
		var logs bytes.Buffer
		err := run(ctx, []string{"--port", "0"}, &logs, &logs, root)
		if strings.Contains(logs.String(), "private") || strings.Contains(logs.String(), "SECRET") {
			t.Fatal("logged Google credentials or raw discovery error")
		}
		if (err == nil) != bool(ok) {
			t.Fatal(err)
		}
	}
}

func TestHostedStartupIgnoresRuntimeDatabase(t *testing.T) {
	sentinel := filepath.Join(t.TempDir(), "runtime.db")
	t.Setenv("FINPLAN_DB_PATH", sentinel)
	t.Setenv("FINPLAN_DB_DRIVER", "postgres")
	t.Setenv("FINPLAN_DB_URL", "postgres://runtime.invalid/private")
	t.Setenv("FINPLAN_BIND", "0.0.0.0")
	t.Setenv("FINPLAN_PORT", "8080")
	t.Setenv("FINPLAN_SESSION_TTL", "invalid")
	t.Setenv("FINPLAN_UNRELATED_OPTION", "inherited")
	hostedStartupEnv(t)
	if _, ok := os.LookupEnv("FINPLAN_UNRELATED_OPTION"); ok {
		t.Fatal("runtime option inherited")
	}

	stopped := errors.New("stop before opening a database")
	called := false
	open := func(path string) (*storage.Store, string, error) {
		called = true
		if path != ":memory:" || os.Getenv("FINPLAN_DB_DRIVER") != "" || os.Getenv("FINPLAN_DB_URL") != "" {
			t.Fatal("runtime database settings reached the opener")
		}
		return nil, "", stopped
	}
	err := startWithDatabase(t.Context(), nil, io.Discard, io.Discard, nil, nil, open)
	if !called || err == nil || err.Error() != stopped.Error() || os.Getenv("FINPLAN_BIND") != "127.0.0.1" || os.Getenv("FINPLAN_PORT") != "0" {
		t.Fatal("unexpected startup", err)
	}
	ctx, cancel := context.WithCancel(oidc.ClientContext(t.Context(), &http.Client{Transport: discovery(true)}))
	cancel()
	if err := run(ctx, nil, io.Discard, io.Discard, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatal("runtime database path touched", err)
	}
}
