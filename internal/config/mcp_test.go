package config

import (
	"strings"
	"testing"
)

func TestMCPSettings(t *testing.T) {
	const auth = "auth: {mode: google, google: {client_id: test, client_secret: secret}}\nserver: {public_url: 'https://plans.example'}\n"
	const client = `{"id":"app","secret":"synthetic_secret_12345678901234567890","redirect_uri":"https://app.example/callback"}`
	file := fileFor(t, auth+"mcp: {enabled: true, clients: '["+client+"]'}")
	cfg, err := Load(flagsFor(t, "--config", file), home)
	if err != nil || len(cfg.Auth.MCP) != 1 || cfg.Auth.MCP[0].ID != "app" {
		t.Fatal("invalid MCP config")
	}
	t.Setenv("FINPLAN_MCP_ENABLED", "false")
	if cfg, err = Load(flagsFor(t, "--config", file), home); err != nil || len(cfg.Auth.MCP) != 0 {
		t.Fatal("disable")
	}
	t.Setenv("FINPLAN_MCP_ENABLED", "true")
	for _, args := range [][]string{{}, {"--config", file, "--server-public-url=http://localhost"}, {"--mcp-enabled=yes"}} {
		if _, err := Load(flagsFor(t, args...), home); err == nil {
			t.Fatal("unsafe configuration")
		}
	}
	for _, bad := range []string{
		"", "[]", "null", "[{}]", "[" + client + "," + client + "]", strings.Replace(client, "app", "bad id", 1),
		strings.Replace(client, "https", "http", 1), strings.Replace(client, "callback", "callback#x", 1),
		strings.Replace(client, "callback", "*", 1), strings.Replace(client, "secret", "oops", 1),
		strings.Replace(client, "synthetic_secret_12345678901234567890", "short", 1), strings.Replace(client, `"id"`, `"id":"bad","id"`, 1),
		strings.Replace(client, "example/", "example:99999/", 1), strings.Replace(client, "example/", "example:/", 1),
		strings.Replace(client, "example/", "example:0/", 1),
	} {
		if strings.HasPrefix(bad, "{") {
			bad = "[" + bad + "]"
		}
		t.Setenv("FINPLAN_MCP_CLIENTS", bad)
		if _, err := Load(flagsFor(t, "--config", file), home); err == nil || strings.Contains(err.Error(), "synthetic") {
			t.Fatal("invalid client accepted or secret leaked")
		}
	}
}
