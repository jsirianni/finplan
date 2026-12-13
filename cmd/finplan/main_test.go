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
)

func TestCommand(t *testing.T) {
	args, oldExit := os.Args, exit
	defer func() { os.Args, exit = args, oldExit }()
	var code int
	exit = func(c int) { code = c }
	os.Args = []string{"finplan", "--port=-1"}
	main()
	if code != 1 {
		t.Fatal(code)
	}
}
func TestStartup(t *testing.T) {
	clearDatabaseEnv(t)
	for _, key := range []string{"FINPLAN_PORT", "FINPLAN_PUBLIC_URL", "FINPLAN_BIND"} {
		t.Setenv(key, "")
	}
	dir := t.TempDir()
	root := func() (string, error) { return dir, nil }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var log bytes.Buffer
	if err := run(ctx, []string{"--port", "0"}, &log, io.Discard, root); err != nil || !strings.Contains(log.String(), "http://127.0.0.1:") {
		t.Fatal(log.String(), err)
	}
	path := filepath.Join(dir, "finplan", "finplan.db")
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx, []string{"--help"}, io.Discard, io.Discard, root); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	for _, args := range [][]string{{"extra"}, {"--bad"}, {"--db", filepath.Join(path, "nested")}, {"--db", dir}, {"--port", port}} {
		if err := run(ctx, args, io.Discard, io.Discard, root); err == nil {
			t.Fatal(args)
		}
	}
	if err := run(ctx, nil, io.Discard, io.Discard, func() (string, error) { return "", errors.New("missing home") }); err == nil {
		t.Fatal("config")
	}
	ln.Close()
	if err := serve(context.Background(), &http.Server{}, ln); err == nil {
		t.Fatal("expected listener failure")
	}
}
