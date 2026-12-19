package config

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/pflag"
)

func TestMain(m *testing.M) {
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(strings.ToUpper(key), "FINPLAN_") {
			if err := os.Unsetenv(key); err != nil {
				panic(err)
			}
		}
	}
	os.Exit(m.Run())
}

func flagsFor(t *testing.T, args ...string) *pflag.FlagSet {
	t.Helper()
	f := pflag.NewFlagSet("finplan", pflag.ContinueOnError)
	Flags(f, f)
	if err := f.Parse(args); err != nil {
		t.Fatal(err)
	}
	return f
}

func fileFor(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.yaml")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func home() (string, error) { return "home", nil }

func TestSettingsSources(t *testing.T) {
	for path := range options {
		t.Run(path, func(t *testing.T) {
			name := strings.ReplaceAll(strings.ReplaceAll(path, ".", "-"), "_", "-")
			env := "FINPLAN_" + strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
			content := "'00123'"
			parts := strings.Split(path, ".")
			for _, part := range slices.Backward(parts) {
				content = "{" + part + ": " + content + "}"
			}
			file := fileFor(t, content)
			check := func(want string, args ...string) {
				t.Helper()
				v, err := sources(flagsFor(t, args...))
				if err != nil || v.GetString(path) != want {
					t.Fatalf("expected %q, error %v", want, err)
				}
			}
			check("00123", "--config", file)
			t.Setenv("FINPLAN_CONFIG", file)
			check("00123")
			t.Setenv(env, "environment")
			check("environment")
			check("flag", "--"+name+"=flag")
			t.Setenv(env, "")
			check("")
			t.Setenv("FINPLAN_CONFIG", "missing.yaml")
			check("", "--config", file)
		})
	}
}

func TestServerSettings(t *testing.T) {
	c, err := Load(flagsFor(t), home)
	if err != nil || c.Server.Bind != "127.0.0.1" || c.Server.Port != 8080 || c.Database.Path != filepath.Join("home", "finplan", "finplan.db") || c.Auth.Origin != nil {
		t.Fatal(c, err)
	}
	_, err = Load(flagsFor(t), func() (string, error) { return "", errors.New("sensitive-value") })
	if err == nil || strings.Contains(err.Error(), "sensitive-value") {
		t.Fatal(err)
	}
	file := fileFor(t, `server:
  public_url: https://[2001:0db8::1]:443
  bind: 0.0.0.0
  port: 9000
database:
  driver: postgres
  url: postgres://host/db
  path: ignored.db
auth:
  mode: google
  google:
    client_id: 00123
    client_secret: value
  session_ttl: 2h
  login_proxy: 192.0.2.1
limits:
  max_plans: 32
  max_api_keys: 9
`)
	t.Setenv("FINPLAN_DATABASE_PATH", "")
	t.Setenv("FINPLAN_SERVER_PORT", "invalid")
	t.Setenv("FINPLAN_AUTH_GOOGLE_CLIENT_SECRET", "override")
	c, err = Load(flagsFor(t, "--config", file, "--server-port=0"), nil)
	if err != nil || c.Server.Port != 0 || c.Server.PublicURL != "https://[2001:db8::1]" || c.Database.Driver != "postgres" || c.Database.Path != "" || c.Database.URL != "postgres://host/db" || c.Auth.TTL != 2*time.Hour || c.Auth.ClientID != "00123" || c.Auth.Secret != "override" || c.Auth.LoginProxy.String() != "192.0.2.1" || c.Limits.Plans != 32 || c.Limits.Keys != 9 {
		t.Fatal(c, err)
	}
	d, err := LoadDatabase(flagsFor(t, "--config", file))
	if err != nil || d != c.Database {
		t.Fatal(d, err)
	}
}

func TestInvalidFile(t *testing.T) {
	for _, data := range []string{"", "[", "- item", "server: x", "secret: {}", "server: {Port: 1}", "server.port: 8080", "database: {path: null}", "server: {port: []}", "server: {port: 1, port: 2}", "server: {}\nserver: {}", "{}\n---\n{}", "auth: {google: {oops: sensitive-value}}"} {
		flags := flagsFor(t, "--config", fileFor(t, data))
		if _, err := Load(flags, home); err == nil || strings.Contains(err.Error(), "sensitive-value") {
			t.Errorf("accepted or leaked input %q: %v", data, err)
		}
	}
	if _, err := LoadDatabase(flagsFor(t, "--config", "missing-sensitive-value")); err == nil || strings.Contains(err.Error(), "sensitive-value") {
		t.Fatal(err)
	}
}

func TestInvalidSettings(t *testing.T) {
	google := []string{"--auth-mode=google", "--auth-google-client-id=id", "--auth-google-client-secret=sensitive-value", "--server-public-url=https://example.org"}
	for _, args := range [][]string{
		{"--database-driver=other"}, {"--database-url=sensitive-value"}, {"--database-driver=postgres"}, {"--database-driver=postgres", "--database-path=x"}, {"--database-path=../x"},
		{"--server-port=sensitive-value"}, {"--server-bind=localhost"}, {"--server-bind=0.0.0.0"}, {"--server-bind=0.0.0.0", "--server-public-url=https://example.org"},
		{"--server-public-url=https://[127.0.0.1]"}, {"--server-public-url=https://[bad:host]"}, {"--server-public-url=https://example.org:1:2"}, {"--server-public-url=https://user:sensitive-value@example.org"}, {"--server-public-url=http://example.org:0001"},
		{"--auth-mode="}, {"--auth-mode=bad"}, {"--auth-mode=google"}, {"--auth-login-proxy=127.0.0.1"},
		append(google, "--auth-session-ttl=200h"), append(google, "--auth-login-proxy=bad"), append(google, "--server-public-url=http://example.org"),
		{"--limits-max-plans=0"},
	} {
		if _, err := Load(flagsFor(t, args...), home); err == nil || strings.Contains(err.Error(), "sensitive-value") {
			t.Error(args, err)
		}
	}
	t.Setenv("FINPLAN_SERVER_PUBLIC_URL", "")
	if _, err := Load(flagsFor(t, "--server-public-url=", "--database-path=:memory:"), home); err != nil {
		t.Fatal(err)
	}
	c, err := Load(flagsFor(t, "--server-public-url=http://localhost:8081"), home)
	if err != nil || c.Server.PublicURL != "http://localhost:8081" {
		t.Fatal(c, err)
	}
}

// Applications can opt out of net/url's strict HTTP colon handling.
// Finplan still expects a single authority.
func TestAmbiguousOrigin(t *testing.T) {
	t.Setenv("GODEBUG", "urlstrictcolons=0")
	if _, err := parseOrigin("https://example.org:1:2"); err == nil {
		t.Fatal("accepted two ports")
	}
}
