// Package config resolves Finplan's startup settings without opening a database or listener.
package config

import (
	"errors"
	"os"
	"strings"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"go.yaml.in/yaml/v4"
)

// These paths are the single source for the YAML vocabulary, CLI and env bindings.
var options = map[string]string{ // #nosec G101 -- CLI help strings, no credentials.
	"logging.output":                     "stdio or file (default stdio)",
	"logging.file.path":                  "log file path (required for file output)",
	"logging.file.rotation.max_size_mb":  "maximum size in MiB (default 100)",
	"logging.file.rotation.max_backups":  "maximum number of backups (default 7)",
	"logging.file.rotation.max_age_days": "maximum backup age in days (default 30)",
	"logging.file.rotation.compress":     "gzip rotated log files (default true)",
	"database.driver":                    "sqlite or postgres",
	"database.path":                      "SQLite file path",
	"database.url":                       "PostgreSQL URL (prefer a secret store)",
	"server.bind":                        "IPv4 listen address (default 127.0.0.1)",
	"server.port":                        "TCP port (default 8080, 0 selects a free port)",
	"server.public_url":                  "external HTTP or HTTPS origin",
	"auth.mode":                          "local or google",
	"auth.google.client_id":              "Google OAuth client ID",
	"auth.google.client_secret":          "Google OAuth client secret (prefer a secret store)",
	"auth.session_ttl":                   "Google session lifetime (default 12h)",
	"auth.login_proxy":                   "trusted proxy IPv4 address",
	"mcp.enabled":                        "enable hosted read-only MCP (default false)",
	"mcp.clients":                        "JSON list of OAuth clients (prefer a secret store)",
	"limits.max_plans":                   "plans per hosted owner (default 50)",
	"limits.max_api_keys":                "active keys per hosted owner (default 10)",
}

func flagName(path string) string {
	return strings.NewReplacer(".", "-", "_", "-").Replace(path)
}

func envName(path string) string {
	return "FINPLAN_" + strings.ToUpper(strings.ReplaceAll(path, ".", "_"))
}

// Flags registers shared options on the root command and server-only options locally.
func Flags(shared, server *pflag.FlagSet) {
	shared.String("config", "", "YAML configuration file (or FINPLAN_CONFIG)")
	for path, help := range options {
		flags := server
		if strings.HasPrefix(path, "database.") {
			flags = shared
		}
		flags.String(flagName(path), "", help+" ("+envName(path)+")")
	}
}

// Keep source values as strings until after precedence is resolved. In particular
// a malformed lower-priority port must not turn into a request for port zero.
func sources(flags *pflag.FlagSet) (*viper.Viper, error) {
	v := viper.New()
	v.AllowEmptyEnv(true)
	v.MustBindEnv("config", "FINPLAN_CONFIG")
	if flags.Changed("config") {
		v.Set("config", flags.Lookup("config").Value.String())
	}
	if path := v.GetString("config"); path != "" {
		// #nosec G304 -- the operator explicitly selects the configuration file.
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, errors.New("cannot read configuration file, check --config or FINPLAN_CONFIG")
		}
		var doc yaml.Node
		if yaml.Load(data, &doc) != nil || doc.Kind != yaml.DocumentNode || !loadGroup(v, doc.Content[0], "") {
			return nil, errors.New("invalid configuration file, expected one YAML mapping with known, unique settings")
		}
	}
	for key := range options {
		v.MustBindEnv(key, envName(key))
		if f := flags.Lookup(flagName(key)); f != nil && f.Changed {
			v.Set(key, f.Value.String())
		}
	}
	return v, nil
}

// YAML is the lowest explicit layer. Walk the nodes to preserve literal scalars,
// reject nulls and duplicate or dotted keys and never echo user input on errors.
func loadGroup(v *viper.Viper, node *yaml.Node, prefix string) bool {
	if node.Kind != yaml.MappingNode {
		return false
	}
	seen := map[string]bool{}
	for i := 0; i < len(node.Content); i += 2 {
		name, value := node.Content[i], node.Content[i+1]
		if name.Kind != yaml.ScalarNode || strings.Contains(name.Value, ".") || seen[name.Value] {
			return false
		}
		seen[name.Value] = true
		key := prefix + name.Value
		if _, ok := options[key]; ok {
			if value.Kind != yaml.ScalarNode || value.ShortTag() == "!!null" {
				return false
			}
			v.SetDefault(key, value.Value)
			continue
		}
		group := key + "."
		known := false
		for option := range options {
			if strings.HasPrefix(option, group) {
				known = true
				break
			}
		}
		if !known || !loadGroup(v, value, group) {
			return false
		}
	}
	return true
}
