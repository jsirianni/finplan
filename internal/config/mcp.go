package config

import (
	"encoding/json/v2"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"github.com/spf13/viper"
)

// MCPClient is a confidential client with one exact HTTPS callback.
type MCPClient struct {
	ID          string `json:"id"`
	RedirectURI string `json:"redirect_uri"`
	Secret      string `json:"secret"`
}

var clientValue = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func parseMCP(v *viper.Viper, origin *url.URL) ([]MCPClient, error) {
	switch v.GetString("mcp.enabled") {
	case "", "false":
		return nil, nil
	case "true":
	default:
		return nil, errors.New("FINPLAN_MCP_ENABLED must be true or false")
	}
	if origin == nil || origin.Scheme != "https" {
		return nil, errors.New("MCP requires Google sign-in and an HTTPS public origin")
	}
	var clients []MCPClient
	raw := v.GetString("mcp.clients")
	if len(raw) > 256<<10 || json.Unmarshal([]byte(raw), &clients, json.RejectUnknownMembers(true)) != nil || len(clients) == 0 || len(clients) > 100 {
		return nil, errors.New("FINPLAN_MCP_CLIENTS requires a JSON array of 1 to 100 registered clients")
	}
	seen := map[string]bool{}
	for _, c := range clients {
		u, err := url.Parse(c.RedirectURI)
		if err == nil {
			_, err = parseOrigin("https://" + u.Host)
		}
		if !clientValue.MatchString(c.ID) || seen[c.ID] || !clientValue.MatchString(c.Secret) || len(c.Secret) < 32 || c.Secret == c.ID ||
			err != nil || u.Scheme != "https" || u.User != nil || u.Path == "" || strings.ContainsAny(c.RedirectURI, "?#*;,\\") || len(c.RedirectURI) > 2048 || u.String() != c.RedirectURI {
			return nil, errors.New("each MCP client needs a unique ID, a secret and an exact HTTPS redirect URI")
		}
		seen[c.ID] = true
	}
	return clients, nil
}
