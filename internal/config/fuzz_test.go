package config

import (
	"strconv"
	"strings"
	"testing"
)

func FuzzServerPort(f *testing.F) {
	for _, port := range []string{"", "0", "0080", "65535", "65536", "-1", "+1", " 80", "1.5"} {
		f.Add(port)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		// TestMain clears FINPLAN_* and home supplies a synthetic config directory.
		cfg, err := Load(flagsFor(t, "--server-port="+raw), home)
		if raw == "" {
			raw = "8080"
		}
		want, parseErr := strconv.Atoi(raw)
		valid := parseErr == nil && strings.Trim(raw, "0123456789") == "" && want <= 65535
		if (err == nil) != valid || (valid && cfg.Server.Port != want) {
			t.Fatalf("port %q resolved to %d, error %v", raw, cfg.Server.Port, err)
		}
	})
}
