package config

import (
	"errors"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"

	"finplan/internal/storage"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
)

// Config is the validated server configuration.
type Config struct {
	Source   string
	Logging  Logging
	Server   Server
	Database Database
	Auth     Auth
	Limits   storage.Limits
}

// Server selects the TCP listener and browser origin.
type Server struct {
	Bind, PublicURL string
	Port            int
}

// Database selects exactly one backend.
type Database struct{ Driver, Path, URL string }

// Load resolves a complete configuration for the server.
func Load(flags *pflag.FlagSet, configDir func() (string, error)) (Config, error) {
	var c Config
	v, err := sources(flags)
	if err != nil {
		return c, err
	}
	c.Source = v.GetString("config")
	c.Logging, err = logging(v)
	if err != nil {
		return c, err
	}
	c.Database, err = database(v)
	if err != nil {
		return c, err
	}
	if c.Database.Driver == "sqlite" && c.Database.Path == "" {
		root, err := configDir()
		if err != nil {
			return c, errors.New("set FINPLAN_DATABASE_PATH because the user config directory is unavailable")
		}
		c.Database.Path = filepath.Join(root, "finplan", "finplan.db")
	}
	c.Server, err = server(v)
	if err != nil {
		return c, err
	}
	c.Auth, err = parseAuth(v)
	if err != nil {
		return c, err
	}
	c.Auth.MCP, err = parseMCP(v, c.Auth.Origin)
	if err != nil {
		return c, err
	}
	c.Limits, err = hostedLimits(v)
	return c, err
}

// LoadDatabase resolves only the administrative settings. Never synthesize a
// default SQLite path for an owner operation.
func LoadDatabase(flags *pflag.FlagSet) (Database, error) {
	v, err := sources(flags)
	if err != nil {
		return Database{}, err
	}
	return database(v)
}

func database(v *viper.Viper) (Database, error) {
	d := Database{Driver: v.GetString("database.driver"), Path: v.GetString("database.path"), URL: v.GetString("database.url")}
	switch d.Driver {
	case "postgres":
		if d.Path != "" {
			return d, errors.New("clear FINPLAN_DATABASE_PATH when using PostgreSQL (Docker: -e FINPLAN_DATABASE_PATH=)")
		}
		if d.URL == "" {
			return d, errors.New("FINPLAN_DATABASE_URL is required for PostgreSQL")
		}
	case "", "sqlite":
		d.Driver = "sqlite"
		if d.URL != "" {
			return d, errors.New("FINPLAN_DATABASE_URL requires FINPLAN_DATABASE_DRIVER=postgres")
		}
		if d.Path != "" {
			if err := storage.ValidateSQLitePath(d.Path); err != nil {
				return d, err
			}
		}
	default:
		return d, errors.New("FINPLAN_DATABASE_DRIVER must be sqlite or postgres")
	}
	return d, nil
}

func server(v *viper.Viper) (Server, error) {
	s := Server{Bind: v.GetString("server.bind"), Port: 8080}
	if raw := v.GetString("server.port"); raw != "" {
		p, err := strconv.ParseUint(raw, 10, 16)
		if err != nil {
			return s, errors.New("FINPLAN_SERVER_PORT must be an integer from 0 to 65535")
		}
		s.Port = int(p)
	}
	if s.Bind == "" {
		s.Bind = "127.0.0.1"
	}
	addr, err := netip.ParseAddr(s.Bind)
	if err != nil || !addr.Is4() {
		return s, errors.New("FINPLAN_SERVER_BIND must be an IPv4 address")
	}
	if raw := v.GetString("server.public_url"); raw != "" {
		u, err := parseOrigin(strings.TrimSuffix(raw, "/"))
		if err != nil {
			return s, err
		}
		s.PublicURL = u.String()
	} else if s.Bind != "127.0.0.1" {
		return s, errors.New("set FINPLAN_SERVER_PUBLIC_URL when binding outside 127.0.0.1")
	}
	if !addr.IsLoopback() && !v.IsSet("auth.mode") {
		return s, errors.New("network listeners require FINPLAN_AUTH_MODE=google or explicit FINPLAN_AUTH_MODE=local to share one unauthenticated account")
	}
	return s, nil
}
