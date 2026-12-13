package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConfig(t *testing.T) {
	root := func() (string, error) { return "home", nil }
	for _, tc := range []struct {
		name string
		env  map[string]string
		args []string
		want config
	}{
		{"defaults", nil, nil, config{"127.0.0.1", filepath.Join("home", "finplan", "finplan.db"), "", 8080}},
		{"container", map[string]string{"FINPLAN_BIND": "0.0.0.0", "FINPLAN_PORT": "9999", "FINPLAN_PUBLIC_URL": "https://Planner.example:443/", "FINPLAN_DB_PATH": "/data/app.db"}, nil, config{"0.0.0.0", "/data/app.db", "https://planner.example", 9999}},
		{"IPv6", map[string]string{"FINPLAN_PUBLIC_URL": "https://[2001:0DB8::1]:8443/"}, nil, config{"127.0.0.1", filepath.Join("home", "finplan", "finplan.db"), "https://[2001:db8::1]:8443", 8080}},
		{"IPv6 default port", map[string]string{"FINPLAN_PUBLIC_URL": "http://[::1]:80"}, nil, config{"127.0.0.1", filepath.Join("home", "finplan", "finplan.db"), "http://[::1]", 8080}},
		{"flags", map[string]string{"FINPLAN_PORT": "bad", "FINPLAN_DB_PATH": "unused"}, []string{"--port", "0", "--db", "local.db"}, config{"127.0.0.1", "local.db", "", 0}},
	} {
		got, err := parseConfig(tc.args, io.Discard, func(k string) string { return tc.env[k] }, root)
		if err != nil || got != tc.want {
			t.Errorf("%s: %+v %v", tc.name, got, err)
		}
	}
	for key, values := range map[string][]string{
		"FINPLAN_PORT":    {"-1", "65536", "secret"},
		"FINPLAN_BIND":    {"localhost", "::1", "0.0.0.0"},
		"FINPLAN_DB_PATH": {"file:secret", "postgres://secret", " "},
		"FINPLAN_PUBLIC_URL": {
			"/", "https://user:secret@example.com", "http://example.com:0", "https://example.com:99999",
			"http://example.com/path", "http://example.com?secret", "https://example.com#secret", "ftp://example.com", "http://%zz",
			"https://plans.example.org:8443:9443", "https://plans.example.org:8443:443",
			"https://2001:db8::1", "https://2001:db8::1:8443", "https://[bad:host]", "https://[127.0.0.1]",
		},
	} {
		for _, value := range values {
			_, err := parseConfig(nil, io.Discard, func(k string) string {
				if k == key {
					return value
				}
				return ""
			}, root)
			if err == nil || strings.Contains(err.Error(), "secret") {
				t.Errorf("%s=%s: %v", key, value, err)
			}
		}
	}
}

// A real proxy keeps the browser Host and Origin while changing the TCP destination.
func TestMappedPort(t *testing.T) {
	clearDatabaseEnv(t)
	t.Setenv("FINPLAN_BIND", "127.0.0.1")
	t.Setenv("FINPLAN_PORT", "0")
	t.Setenv("FINPLAN_DB_PATH", filepath.Join(t.TempDir(), "volume", "test.db"))
	proxy := httptest.NewUnstartedServer(nil)
	defer proxy.Close()
	public := "http://" + proxy.Listener.Addr().String()
	t.Setenv("FINPLAN_PUBLIC_URL", public)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	target := &url.URL{Scheme: "http", Host: ln.Addr().String()}
	proxy.Config.Handler = httputil.NewSingleHostReverseProxy(target)
	proxy.Start()
	client := &http.Client{Timeout: 5 * time.Second}
	for i := 0; i < 2; i++ {
		if i == 1 {
			ln, err = net.Listen("tcp4", target.Host)
			if err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			done <- start(ctx, nil, io.Discard, io.Discard, nil, func(network, address string) (net.Listener, error) {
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
		resp.Body.Close()
		cancel()
		if stopErr := <-done; stopErr != nil || err != nil || resp.StatusCode != 200 || !strings.Contains(string(data), "Persistent test") {
			t.Fatal(stopErr, err, resp.StatusCode, string(data))
		}
	}
}
