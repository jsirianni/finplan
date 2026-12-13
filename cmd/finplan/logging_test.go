package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"testing"
	"time"
)

func TestRuntimeLogs(t *testing.T) {
	for _, key := range []string{"FINPLAN_PORT", "FINPLAN_DB_PATH", "FINPLAN_PUBLIC_URL", "FINPLAN_BIND"} {
		t.Setenv(key, "")
	}
	old := time.Local
	time.Local = time.FixedZone("test", -5*3600)
	defer func() { time.Local = old }()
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
	if err := run(ctx, []string{"--port", "0"}, &out, &diag, root); err != nil {
		t.Fatal(err)
	}
	check(&out, "INFO", "starting", "listening", "shutdown complete")
	check(&diag, "ERROR")
	if err := run(ctx, []string{"--port", "SECRET"}, &out, &diag, root); err == nil {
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
