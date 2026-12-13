package config

import (
	"path/filepath"
	"testing"
)

func TestLinuxPackageConfig(t *testing.T) {
	path := filepath.Join("..", "..", "package", "config.yaml")
	c, err := Load(flagsFor(t, "--config", path), nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Server != (Server{Bind: "127.0.0.1", Port: 8080}) || c.Auth.Origin != nil {
		t.Fatal("expected local loopback server")
	}
	if c.Database != (Database{Driver: "sqlite", Path: "/var/lib/finplan/data/finplan.db"}) {
		t.Fatal(c.Database)
	}
	want := Logging{Output: "file", Path: "/var/log/finplan/finplan.log", MaxSizeMB: 100, MaxAgeDays: 30, MaxBackups: 7, Compress: true}
	if c.Logging != want {
		t.Fatal(c.Logging)
	}
	if _, err := Load(flagsFor(t, "--config", path, "--server-bind=0.0.0.0", "--server-public-url=https://plans.example.org"), nil); err == nil {
		t.Fatal("package opted into unauthenticated network access")
	}
}
