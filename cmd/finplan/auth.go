package main

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"finplan/internal/storage"
	"finplan/internal/web"
)

type authConfig struct {
	loginProxy       netip.Addr
	origin           *url.URL
	clientID, secret string
	ttl              time.Duration
}

func parseAuth(lookup func(string) (string, bool)) (authConfig, error) {
	var cfg authConfig
	values := make(map[string]string)
	for _, name := range []string{"FINPLAN_AUTH_MODE", "FINPLAN_PUBLIC_URL", "FINPLAN_GOOGLE_CLIENT_ID", "FINPLAN_GOOGLE_CLIENT_SECRET", "FINPLAN_SESSION_TTL", "FINPLAN_LOGIN_PROXY"} {
		if value, ok := lookup(name); ok {
			if name == "FINPLAN_PUBLIC_URL" && value == "" {
				continue
			}
			if value == "" || strings.TrimSpace(value) != value {
				return cfg, errors.New(name + " must be nonempty without surrounding whitespace")
			}
			values[name] = value
		}
	}
	mode := values["FINPLAN_AUTH_MODE"]
	if mode == "" || mode == "local" {
		delete(values, "FINPLAN_AUTH_MODE")
		delete(values, "FINPLAN_PUBLIC_URL")
		if len(values) > 0 {
			return cfg, errors.New("set FINPLAN_AUTH_MODE=google when configuring authentication")
		}
		return cfg, nil
	}
	if mode != "google" {
		return cfg, errors.New("FINPLAN_AUTH_MODE must be local or google")
	}
	cfg.clientID, cfg.secret = values["FINPLAN_GOOGLE_CLIENT_ID"], values["FINPLAN_GOOGLE_CLIENT_SECRET"]
	if cfg.clientID == "" || cfg.secret == "" {
		return cfg, errors.New("Google authentication requires FINPLAN_GOOGLE_CLIENT_ID and FINPLAN_GOOGLE_CLIENT_SECRET")
	}
	u, err := parseOrigin(values["FINPLAN_PUBLIC_URL"])
	if err != nil || (u.Scheme != "https" && u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
		return cfg, errors.New("FINPLAN_PUBLIC_URL must be an HTTPS origin without path or trailing slash (HTTP allowed only for localhost or 127.0.0.1)")
	}
	cfg.origin = u
	cfg.loginProxy = netip.MustParseAddr("127.0.0.1")
	if value := values["FINPLAN_LOGIN_PROXY"]; value != "" {
		addr, err := netip.ParseAddr(value)
		if err != nil || !addr.Is4() || addr.IsUnspecified() || u.Scheme != "https" {
			return cfg, errors.New("FINPLAN_LOGIN_PROXY requires a single IPv4 proxy address and HTTPS public origin")
		}
		cfg.loginProxy = addr
	}
	cfg.ttl = 12 * time.Hour
	if value := values["FINPLAN_SESSION_TTL"]; value != "" {
		cfg.ttl, err = time.ParseDuration(value)
		if err != nil || cfg.ttl < time.Minute || cfg.ttl > 7*24*time.Hour {
			return cfg, errors.New("FINPLAN_SESSION_TTL must be a duration between 1m and 168h")
		}
	}
	return cfg, nil
}

func (c authConfig) hosted(ctx context.Context, store *storage.Store) (http.Handler, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	provider, err := web.Google(ctx, c.clientID, c.secret, c.origin.String()+web.Callback)
	if err != nil {
		return nil, err
	}
	return web.HostedWithProxy(store, *c.origin, c.ttl, provider, c.loginProxy), nil
}
