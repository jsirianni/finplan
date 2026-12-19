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

	"finplan/internal/config"
	"finplan/internal/storage"
	"finplan/internal/testutil"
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
	valid := map[string]string{"FINPLAN_AUTH_MODE": "google", "FINPLAN_SERVER_PUBLIC_URL": "https://plans.example", "FINPLAN_AUTH_GOOGLE_CLIENT_ID": "id", "FINPLAN_AUTH_GOOGLE_CLIENT_SECRET": "private"}
	parse := func(values map[string]string) (config.Auth, error) {
		args := []string{"--database-path", ":memory:"}
		for k, v := range values {
			args = append(args, "--"+strings.ReplaceAll(strings.ToLower(strings.TrimPrefix(k, "FINPLAN_")), "_", "-")+"="+v)
		}
		c, err := testConfig(t, args, nil)
		return c.Auth, err
	}
	cfg, err := parse(valid)
	if err != nil || cfg.Origin.String() != "https://plans.example" || cfg.TTL != 12*time.Hour {
		t.Fatal(err)
	}
	for _, ok := range []discovery{false, true} {
		ctx := oidc.ClientContext(context.Background(), &http.Client{Transport: ok})
		_, err := hosted(ctx, cfg, nil, nil)
		if (err == nil) != bool(ok) {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ key, value string }{
		{"FINPLAN_AUTH_MODE", "local"}, {"FINPLAN_AUTH_MODE", "other"}, {"FINPLAN_SERVER_PUBLIC_URL", "http://plans.example"}, {"FINPLAN_SERVER_PUBLIC_URL", "http://localhost:0"},
		{"FINPLAN_SERVER_PUBLIC_URL", "http://127.0.0.1:65536"}, {"FINPLAN_SERVER_PUBLIC_URL", "https://me:private@example.com"}, {"FINPLAN_SERVER_PUBLIC_URL", "https://example.com/"},
		{"FINPLAN_SERVER_PUBLIC_URL", "https://example.com?token=private"}, {"FINPLAN_SERVER_PUBLIC_URL", "not a URL"}, {"FINPLAN_AUTH_SESSION_TTL", "0s"}, {"FINPLAN_AUTH_SESSION_TTL", "169h"},
		{"FINPLAN_SERVER_PUBLIC_URL", "https://plans.example:443:443"}, {"FINPLAN_SERVER_PUBLIC_URL", "https://2001:db8::1"},
		{"FINPLAN_SERVER_PUBLIC_URL", "https://plans.example:0443"}, {"FINPLAN_SERVER_PUBLIC_URL", "http://EXAMPLE.com:80"},
		{"FINPLAN_AUTH_LOGIN_PROXY", "0.0.0.0"}, {"FINPLAN_AUTH_LOGIN_PROXY", "10.0.0.0/8"}, {"FINPLAN_AUTH_SESSION_TTL", "nonsense"}, {"FINPLAN_AUTH_GOOGLE_CLIENT_SECRET", " private"}, {"FINPLAN_AUTH_GOOGLE_CLIENT_SECRET", ""},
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
		v["FINPLAN_SERVER_PUBLIC_URL"] = origin
		v["FINPLAN_AUTH_SESSION_TTL"] = "45m"
		cfg, err := parse(v)
		if err != nil || cfg.TTL != 45*time.Minute || cfg.Origin.String() != origin {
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
		v["FINPLAN_SERVER_PUBLIC_URL"] = raw
		cfg, err := parse(v)
		if err != nil {
			t.Fatal(raw, err)
		}
		ctx := oidc.ClientContext(context.Background(), &http.Client{Transport: discovery(true)})
		handler, err := hosted(ctx, cfg, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(t.Context(), "GET", public+"/auth/login", nil)
		req.Header.Set("Origin", public)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		location, err := w.Result().Location()
		if w.Code != 302 || err != nil || location.Query().Get("redirect_uri") != public+"/auth/callback" {
			t.Fatal(raw, w.Code, location, err)
		}
	}
	for _, v := range []map[string]string{nil, {"FINPLAN_AUTH_MODE": "local"}, {"FINPLAN_SERVER_PUBLIC_URL": "http://127.0.0.1:8080"}, {"FINPLAN_SERVER_PUBLIC_URL": ""}} {
		if cfg, err := parse(v); err != nil || cfg.Origin != nil {
			t.Fatal(err)
		}
	}
}

func hostedStartupEnv(t *testing.T) {
	t.Helper()
	clearDatabaseEnv(t)
	t.Setenv("FINPLAN_DATABASE_PATH", ":memory:")
	t.Setenv("FINPLAN_SERVER_BIND", "127.0.0.1")
	t.Setenv("FINPLAN_SERVER_PORT", "0")
	t.Setenv("FINPLAN_AUTH_SESSION_TTL", "1h")
	t.Setenv("FINPLAN_AUTH_MODE", "google")
	t.Setenv("FINPLAN_AUTH_GOOGLE_CLIENT_ID", "id")
	t.Setenv("FINPLAN_AUTH_GOOGLE_CLIENT_SECRET", "private")
	t.Setenv("FINPLAN_SERVER_PUBLIC_URL", "https://plans.example")
}

func TestHostedMCPStartup(t *testing.T) {
	ctx := oidc.ClientContext(t.Context(), &http.Client{Transport: discovery(true)})
	hostedStartupEnv(t)
	t.Setenv("FINPLAN_MCP_ENABLED", "true")
	t.Setenv("FINPLAN_MCP_CLIENTS", `[{"id":"test","secret":"synthetic_1234567890123456789012345678","redirect_uri":"https://app.example/cb"}]`)
	cfg, err := testConfig(t, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	db, err := storage.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, db)
	handler, err := hosted(ctx, cfg.Auth, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "https://plans.example/.well-known/oauth-authorization-server", nil))
	if w.Code != 200 {
		t.Fatal("missing authorization server metadata")
	}
}

func TestHostedStartup(t *testing.T) {
	hostedStartupEnv(t)
	t.Setenv("FINPLAN_AUTH_MODE", "invalid")
	root := func() (string, error) { return t.TempDir(), nil }
	if err := run(context.Background(), []string{"--server-port", "0"}, io.Discard, io.Discard, root); err == nil {
		t.Fatal("unknown mode")
	}
	t.Setenv("FINPLAN_AUTH_MODE", "google")
	for _, ok := range []discovery{false, true} {
		ctx, cancel := context.WithCancel(oidc.ClientContext(context.Background(), &http.Client{Transport: ok}))
		cancel()
		var logs bytes.Buffer
		err := run(ctx, []string{"--server-port", "0"}, &logs, &logs, root)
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
	t.Setenv("FINPLAN_DATABASE_PATH", sentinel)
	t.Setenv("FINPLAN_DATABASE_DRIVER", "postgres")
	t.Setenv("FINPLAN_DATABASE_URL", "postgres://runtime.invalid/private")
	t.Setenv("FINPLAN_SERVER_BIND", "0.0.0.0")
	t.Setenv("FINPLAN_SERVER_PORT", "8080")
	t.Setenv("FINPLAN_AUTH_SESSION_TTL", "invalid")
	hostedStartupEnv(t)

	stopped := errors.New("stop before opening a database")
	called := false
	open := func(d config.Database) (*storage.Store, string, error) {
		called = true
		if d.Path != ":memory:" || d.Driver != "sqlite" || d.URL != "" {
			t.Fatal("runtime database settings reached the opener")
		}
		return nil, "", stopped
	}
	err := startWithDatabase(t.Context(), nil, io.Discard, io.Discard, nil, nil, open)
	if !called || err == nil || err.Error() != stopped.Error() || os.Getenv("FINPLAN_SERVER_BIND") != "127.0.0.1" || os.Getenv("FINPLAN_SERVER_PORT") != "0" {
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
