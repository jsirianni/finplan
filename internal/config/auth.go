package config

import (
	"errors"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// Auth contains validated Google settings. A nil origin selects local mode.
type Auth struct {
	MCP              []MCPClient
	LoginProxy       netip.Addr
	Origin           *url.URL
	ClientID, Secret string
	TTL              time.Duration
}

func parseAuth(v *viper.Viper) (Auth, error) {
	var cfg Auth
	values := make(map[string]string)
	for _, name := range []string{"auth.mode", "server.public_url", "auth.google.client_id", "auth.google.client_secret", "auth.session_ttl", "auth.login_proxy"} {
		if v.IsSet(name) {
			value := v.GetString(name)
			if name == "server.public_url" && value == "" {
				continue
			}
			if value == "" || strings.TrimSpace(value) != value {
				return cfg, errors.New(envName(name) + " must be nonempty without surrounding whitespace")
			}
			values[name] = value
		}
	}
	mode := values["auth.mode"]
	if mode == "" || mode == "local" {
		delete(values, "auth.mode")
		delete(values, "server.public_url")
		if len(values) > 0 {
			return cfg, errors.New("set FINPLAN_AUTH_MODE=google when configuring authentication")
		}
		return cfg, nil
	}
	if mode != "google" {
		return cfg, errors.New("FINPLAN_AUTH_MODE must be local or google")
	}
	cfg.ClientID, cfg.Secret = values["auth.google.client_id"], values["auth.google.client_secret"]
	if cfg.ClientID == "" || cfg.Secret == "" {
		return cfg, errors.New("Google authentication requires FINPLAN_AUTH_GOOGLE_CLIENT_ID and FINPLAN_AUTH_GOOGLE_CLIENT_SECRET")
	}
	u, err := parseOrigin(values["server.public_url"])
	if err != nil || (u.Scheme != "https" && u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
		return cfg, errors.New("FINPLAN_SERVER_PUBLIC_URL must be an HTTPS origin without path or trailing slash (HTTP allowed only for localhost or 127.0.0.1)")
	}
	cfg.Origin = u
	cfg.LoginProxy = netip.MustParseAddr("127.0.0.1")
	if value := values["auth.login_proxy"]; value != "" {
		addr, err := netip.ParseAddr(value)
		if err != nil || !addr.Is4() || addr.IsUnspecified() || u.Scheme != "https" {
			return cfg, errors.New("FINPLAN_AUTH_LOGIN_PROXY requires a single IPv4 proxy address and HTTPS public origin")
		}
		cfg.LoginProxy = addr
	}
	cfg.TTL = 12 * time.Hour
	if value := values["auth.session_ttl"]; value != "" {
		cfg.TTL, err = time.ParseDuration(value)
		if err != nil || cfg.TTL < time.Minute || cfg.TTL > 7*24*time.Hour {
			return cfg, errors.New("FINPLAN_AUTH_SESSION_TTL must be a duration between 1m and 168h")
		}
	}
	return cfg, nil
}

func parseOrigin(raw string) (*url.URL, error) {
	raw = strings.ToLower(raw)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.Scheme+"://"+u.Host != raw || strings.HasSuffix(u.Host, ":") {
		return nil, errors.New("FINPLAN_SERVER_PUBLIC_URL must be an HTTP or HTTPS origin without credentials, path, query or fragment")
	}
	// net/url recognizes only the last port. Any other colon must
	// belong to a bracketed IPv6 literal.
	port := u.Port()
	host := strings.TrimSuffix(u.Host, ":"+port)
	if strings.ContainsAny(host, ":[]") {
		addr, err := netip.ParseAddr(u.Hostname())
		if err != nil || !addr.Is6() || addr.Zone() != "" || host != "["+u.Hostname()+"]" {
			return nil, errors.New("FINPLAN_SERVER_PUBLIC_URL requires a hostname or bracketed IPv6 address")
		}
		host = "[" + addr.String() + "]"
	}
	u.Host = host
	if port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 || strconv.Itoa(int(n)) != port {
			return nil, errors.New("FINPLAN_SERVER_PUBLIC_URL requires a valid port from 1 to 65535")
		}
		if (u.Scheme == "http" && n != 80) || (u.Scheme == "https" && n != 443) {
			u.Host += ":" + port
		}
	}
	return u, nil
}
