package main

import (
	"errors"
	"flag"
	"io"
	"net/netip"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
)

type config struct {
	bind, db, publicURL string
	port                int
}

func parseConfig(args []string, output io.Writer, env func(string) string, configDir func() (string, error)) (config, error) {
	var c config
	f := flag.NewFlagSet("finplan", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	port := f.String("port", "", "local port (0 for an available port)")
	f.StringVar(&c.db, "db", "", "SQLite file path")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			f.SetOutput(output)
			f.Usage()
			return c, err
		}
		return c, errors.New("invalid flags, see finplan --help")
	}
	if f.NArg() != 0 {
		return c, errors.New("unexpected argument, see finplan --help")
	}
	if *port == "" {
		*port = env("FINPLAN_PORT")
	}
	if *port == "" {
		*port = "8080"
	}
	p, err := strconv.ParseUint(*port, 10, 16)
	if err != nil {
		return c, errors.New("FINPLAN_PORT or --port must be an integer from 0 to 65535")
	}
	c.port = int(p)
	c.bind = env("FINPLAN_BIND")
	if c.bind == "" {
		c.bind = "127.0.0.1"
	}
	addr, err := netip.ParseAddr(c.bind)
	if err != nil || !addr.Is4() {
		return c, errors.New("FINPLAN_BIND must be an IPv4 address")
	}
	if raw := env("FINPLAN_PUBLIC_URL"); raw != "" {
		u, err := parseOrigin(strings.TrimSuffix(raw, "/"))
		if err != nil {
			return c, err
		}
		c.publicURL = u.String()
	} else if c.bind != "127.0.0.1" {
		return c, errors.New("set FINPLAN_PUBLIC_URL when binding outside 127.0.0.1")
	}
	if c.db == "" {
		c.db = env("FINPLAN_DB_PATH")
	}
	// Only SQLite needs a default file. Preserve explicit paths so
	// openDatabase can reject conflicting PostgreSQL settings.
	if driver := env("FINPLAN_DB_DRIVER"); (driver != "" && driver != "sqlite") || env("FINPLAN_DB_URL") != "" {
		return c, nil
	}
	if c.db == "" {
		root, err := configDir()
		if err != nil {
			return c, errors.New("set FINPLAN_DB_PATH because the user config directory is unavailable")
		}
		c.db = filepath.Join(root, "finplan", "finplan.db")
	}
	if strings.Contains(c.db, "?") || strings.HasPrefix(c.db, "file:") || strings.Contains(c.db, "://") || strings.TrimSpace(c.db) == "" {
		return c, errors.New("FINPLAN_DB_PATH or --db must be a SQLite file path")
	}
	return c, nil
}

func parseOrigin(raw string) (*url.URL, error) {
	raw = strings.ToLower(raw)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.Scheme+"://"+u.Host != raw || strings.HasSuffix(u.Host, ":") {
		return nil, errors.New("FINPLAN_PUBLIC_URL must be an HTTP or HTTPS origin without credentials, path, query or fragment")
	}
	// net/url recognizes only the last port. Any other colon must
	// belong to a bracketed IPv6 literal.
	port := u.Port()
	host := strings.TrimSuffix(u.Host, ":"+port)
	if strings.ContainsAny(host, ":[]") {
		addr, err := netip.ParseAddr(u.Hostname())
		if err != nil || !addr.Is6() || addr.Zone() != "" || host != "["+u.Hostname()+"]" {
			return nil, errors.New("FINPLAN_PUBLIC_URL requires a hostname or bracketed IPv6 address")
		}
		host = "[" + addr.String() + "]"
	}
	u.Host = host
	if port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 || strconv.Itoa(int(n)) != port {
			return nil, errors.New("FINPLAN_PUBLIC_URL requires a valid port from 1 to 65535")
		}
		if (u.Scheme == "http" && n != 80) || (u.Scheme == "https" && n != 443) {
			u.Host += ":" + port
		}
	}
	return u, nil
}
