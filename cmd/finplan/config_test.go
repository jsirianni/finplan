package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"finplan/internal/config"
	"github.com/spf13/pflag"
	"go.uber.org/goleak"
)

func testConfig(t *testing.T, args []string, root func() (string, error)) (config.Config, error) {
	t.Helper()
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	config.Flags(flags, flags)
	if err := flags.Parse(args); err != nil {
		t.Fatal(err)
	}
	return config.Load(flags, root)
}

func TestConfig(t *testing.T) {
	type expected struct {
		bind, db, url string
		port          int
	}

	root := func() (string, error) { return "home", nil }
	for _, tc := range []struct {
		name string
		env  map[string]string
		args []string
		want expected
	}{
		{"defaults", nil, nil, expected{"127.0.0.1", filepath.Join("home", "finplan", "finplan.db"), "", 8080}},
		{"container", map[string]string{"FINPLAN_SERVER_BIND": "0.0.0.0", "FINPLAN_AUTH_MODE": "local", "FINPLAN_SERVER_PORT": "9999", "FINPLAN_SERVER_PUBLIC_URL": "https://Planner.example:443/", "FINPLAN_DATABASE_PATH": "/data/app.db"}, nil, expected{"0.0.0.0", "/data/app.db", "https://planner.example", 9999}},
		{"IPv6", map[string]string{"FINPLAN_SERVER_PUBLIC_URL": "https://[2001:0DB8::1]:8443/"}, nil, expected{"127.0.0.1", filepath.Join("home", "finplan", "finplan.db"), "https://[2001:db8::1]:8443", 8080}},
		{"IPv6 default port", map[string]string{"FINPLAN_SERVER_PUBLIC_URL": "http://[::1]:80"}, nil, expected{"127.0.0.1", filepath.Join("home", "finplan", "finplan.db"), "http://[::1]", 8080}},
		{"flags", map[string]string{"FINPLAN_SERVER_PORT": "bad", "FINPLAN_DATABASE_PATH": "unused"}, []string{"--server-port", "0", "--database-path", "local.db"}, expected{"127.0.0.1", "local.db", "", 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			c, err := testConfig(t, tc.args, root)
			got := expected{c.Server.Bind, c.Database.Path, c.Server.PublicURL, c.Server.Port}
			if err != nil || got != tc.want {
				t.Errorf("%+v %v", got, err)
			}
		})
	}
	for key, values := range map[string][]string{
		"FINPLAN_SERVER_PORT":   {"-1", "65536", "secret"},
		"FINPLAN_SERVER_BIND":   {"localhost", "::1", "0.0.0.0"},
		"FINPLAN_DATABASE_PATH": {"file:secret", "postgres://secret", " "},
		"FINPLAN_SERVER_PUBLIC_URL": {
			"/", "https://user:secret@example.com", "http://example.com:0", "https://example.com:99999",
			"http://example.com/path", "http://example.com?secret", "https://example.com#secret", "ftp://example.com", "http://%zz",
			"https://plans.example.org:8443:9443", "https://plans.example.org:8443:443",
			"https://2001:db8::1", "https://2001:db8::1:8443", "https://[bad:host]", "https://[127.0.0.1]",
		},
	} {
		for _, value := range values {
			t.Run(key, func(t *testing.T) {
				t.Setenv(key, value)
				_, err := testConfig(t, nil, root)
				if err == nil || strings.Contains(err.Error(), "secret") {
					t.Errorf("%s=%s: %v", key, value, err)
				}
			})
		}
	}
}

// A real proxy keeps the browser Host and Origin while changing the TCP destination.
func TestMappedPort(t *testing.T) {
	// Keep this sequential. Check after both proxy and server fixtures close.
	before := goleak.IgnoreCurrent()
	t.Cleanup(func() { goleak.VerifyNone(t, before) })
	for _, source := range []string{"environment", "combined"} {
		t.Run(source, func(t *testing.T) { testMappedPort(t, source == "combined") })
	}
}
func testMappedPort(t *testing.T, combined bool) {
	t.Helper()
	clearDatabaseEnv(t)
	var args []string
	t.Setenv("FINPLAN_SERVER_BIND", "127.0.0.1")
	t.Setenv("FINPLAN_SERVER_PORT", "0")
	dir := t.TempDir()
	path := filepath.Join(dir, "volume", "test.db")
	if combined {
		file := filepath.Join(dir, "server.yaml")
		if err := os.WriteFile(file, []byte("server:\n  port: 1234\n  public_url: https://unused.invalid\ndatabase:\n  path: '"+path+"'\n"), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("FINPLAN_SERVER_PORT", "invalid")
		if err := os.Unsetenv("FINPLAN_DATABASE_PATH"); err != nil {
			t.Fatal(err)
		}
		args = []string{"--config", file, "--server-port", "0"}
	} else {
		t.Setenv("FINPLAN_DATABASE_PATH", path)
	}
	proxy := httptest.NewUnstartedServer(nil)
	defer proxy.Close()
	public := "http://" + proxy.Listener.Addr().String()
	t.Setenv("FINPLAN_SERVER_PUBLIC_URL", public)
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	target := &url.URL{Scheme: "http", Host: ln.Addr().String()}
	proxy.Config.Handler = httputil.NewSingleHostReverseProxy(target)
	proxy.Start()
	client := &http.Client{Timeout: 5 * time.Second}
	for i := range 2 {
		if i == 1 {
			ln, err = (&net.ListenConfig{}).Listen(t.Context(), "tcp4", target.Host)
			if err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			done <- start(ctx, args, io.Discard, io.Discard, nil, func(network, address string) (net.Listener, error) {
				if network != "tcp4" || address != "127.0.0.1:0" {
					t.Errorf("unexpected listener %s %s", network, address)
				}
				return ln, nil
			})
		}()
		method, body := "GET", ""
		if i == 0 {
			method, body = "POST", `{"Name":"Persistent test"}`
		}
		req, _ := http.NewRequestWithContext(ctx, method, public+"/api/v1/plans", strings.NewReader(body))
		req.Header.Set("Origin", public)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		data, err := io.ReadAll(resp.Body)
		if err := resp.Body.Close(); err != nil {
			t.Error(err)
		}
		cancel()
		if stopErr := <-done; stopErr != nil || err != nil || resp.StatusCode != 200 || !strings.Contains(string(data), "Persistent test") {
			t.Fatal(stopErr, err, resp.StatusCode, string(data))
		}
	}
}
