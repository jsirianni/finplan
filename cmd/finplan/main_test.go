package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"finplan/internal/testutil"
)

// Startup tests share the test process with the real environment parser.
// Keep only the explicit disposable PostgreSQL integration setting. Each
// test can still supply its own runtime options with t.Setenv.
func TestMain(m *testing.M) {
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		upper := strings.ToUpper(name)
		if strings.HasPrefix(upper, "FINPLAN_") && upper != "FINPLAN_TEST_POSTGRES_URL" {
			if err := os.Unsetenv(name); err != nil {
				panic(err)
			}
		}
	}
	os.Exit(m.Run())
}

func TestCommand(t *testing.T) {
	args, oldExit := os.Args, exit
	defer func() { os.Args, exit = args, oldExit }()
	var code int
	exit = func(c int) { code = c }
	os.Args = []string{"finplan", "--server-port=-1"}
	main()
	if code != 1 {
		t.Fatal(code)
	}
}
func TestStartup(t *testing.T) {
	clearDatabaseEnv(t)
	for _, key := range []string{"FINPLAN_SERVER_PORT", "FINPLAN_SERVER_PUBLIC_URL", "FINPLAN_SERVER_BIND"} {
		t.Setenv(key, "")
	}
	dir := t.TempDir()
	root := func() (string, error) { return dir, nil }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var log bytes.Buffer
	if err := run(ctx, []string{"--server-port", "0"}, &log, io.Discard, root); err != nil || !strings.Contains(log.String(), "http://127.0.0.1:") {
		t.Fatal(log.String(), err)
	}
	path := filepath.Join(dir, "finplan", "finplan.db")
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx, []string{"--help"}, io.Discard, io.Discard, root); err != nil {
		t.Fatal(err)
	}
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }() // Closed explicitly below to exercise Serve failure.
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	for _, args := range [][]string{{"extra"}, {"--bad"}, {"--database-path", filepath.Join(path, "nested")}, {"--database-path", dir}, {"--server-port", port}} {
		if err := run(ctx, args, io.Discard, io.Discard, root); err == nil {
			t.Fatal(args)
		}
	}
	if err := run(ctx, nil, io.Discard, io.Discard, func() (string, error) { return "", errors.New("missing home") }); err == nil {
		t.Fatal("config")
	}
	testutil.Close(t, ln)
	if err := serve(context.Background(), &http.Server{}, ln); err == nil { // #nosec G112 -- Closed listener cannot accept connections.
		t.Fatal("expected listener failure")
	}
}

func TestNetworkAuthenticationChoice(t *testing.T) {
	for _, tc := range []struct {
		bind, mode               string
		credentials, allow, warn bool
	}{
		{"127.0.0.1", "", false, true, false},
		{"127.0.0.2", "", false, true, false},
		{"0.0.0.0", "", false, false, false},
		{"192.0.2.1", "", false, false, false},
		{"0.0.0.0", "local", false, true, true},
		{"0.0.0.0", "google", false, false, false},
		{"0.0.0.0", "google", true, true, false},
	} {
		t.Run(tc.bind+"/"+tc.mode, func(t *testing.T) {
			clearDatabaseEnv(t)
			for _, key := range []string{"FINPLAN_AUTH_MODE", "FINPLAN_AUTH_GOOGLE_CLIENT_ID", "FINPLAN_AUTH_GOOGLE_CLIENT_SECRET", "FINPLAN_AUTH_SESSION_TTL"} {
				t.Setenv(key, "")
				if err := os.Unsetenv(key); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("FINPLAN_SERVER_BIND", tc.bind)
			t.Setenv("FINPLAN_SERVER_PUBLIC_URL", "https://plans.example")
			if tc.mode != "" {
				t.Setenv("FINPLAN_AUTH_MODE", tc.mode)
			}
			if tc.credentials {
				t.Setenv("FINPLAN_AUTH_GOOGLE_CLIENT_ID", "id")
				t.Setenv("FINPLAN_AUTH_GOOGLE_CLIENT_SECRET", "private")
			}
			var logs bytes.Buffer
			called := false
			listen := func(string, string) (net.Listener, error) {
				called = true
				return nil, errors.New("stop at listen")
			}
			err := start(t.Context(), []string{"--database-path", ":memory:", "--server-port", "0"}, io.Discard, &logs, nil, listen)
			if err == nil || called != tc.allow || strings.Contains(logs.String(), "shared local account") != tc.warn {
				t.Fatalf("listen=%t, logs=%s", called, logs.String())
			}
			if !tc.allow && tc.mode == "" && !strings.Contains(logs.String(), "FINPLAN_AUTH_MODE") {
				t.Fatal(err)
			}
		})
	}
}

func TestCommandRedactionAndHelp(t *testing.T) {
	for _, args := range [][]string{{"--port=SECRET"}, {"--db=SECRET"}, {"--auth-google-client-secret=SECRET", "--unknown"}, {"SECRET"}, {"owner", "enable", "SECRET", "extra"}} {
		var out bytes.Buffer
		err := run(t.Context(), args, &out, &out, nil)
		if err == nil || strings.Contains(err.Error()+out.String(), "SECRET") {
			t.Fatal(err, out.String())
		}
	}
	var out bytes.Buffer
	t.Setenv("FINPLAN_CONFIG", "missing")
	if err := run(t.Context(), []string{"--help"}, &out, io.Discard, nil); err != nil || !strings.Contains(out.String(), "--server-port") || !strings.Contains(out.String(), "--database-path") {
		t.Fatal(err, out.String())
	}
}

func TestCompletionRequestsCannotEchoSecrets(t *testing.T) {
	// Cobra's hidden completion handlers bypass the command's error writer.
	stderr, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stderr
	os.Stderr = stderr
	defer func() { os.Stderr = saved; testutil.Close(t, stderr) }()
	for _, args := range [][]string{
		{"__complete", "--auth-google-client-secret=EXAMPLE", "--bad", "abc"},
		{"__completeNoDesc", "--database-url=postgres://EXAMPLE@host/db", "--bad", "abc"},
	} {
		var out bytes.Buffer
		err := run(t.Context(), args, &out, &out, nil)
		if err == nil || strings.Contains(err.Error()+out.String(), "EXAMPLE") {
			t.Error("completion request succeeded or leaked arguments")
		}
	}
	raw, err := os.ReadFile(stderr.Name())
	if err != nil || len(raw) != 0 {
		t.Error("completion wrote directly to stderr", err)
	}
}
