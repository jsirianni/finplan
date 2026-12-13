package storage

import (
	"errors"
	"net"
	"strings"
	"testing"

	"finplan/internal/pgtest"

	"github.com/jackc/pgx/v5/stdlib"
)

func TestPostgresConfig(t *testing.T) {
	const base = "postgres://user:secret@db.invalid/finplan"
	for _, raw := range []string{
		"", "mysql://user:secret@db.invalid/data", "postgres://user:secret@/db",
		"postgres://db.invalid/data", "postgres://user:secret@db.invalid/",
		"postgres://user:secret@db.invalid:99999/data", base + "#fragment",
		base + "?sslmode=%zz", base + "?host=other", base + "?sslmode=prefer",
		base + "?sslmode=disable&sslmode=require", base + "?sslmode=",
	} {
		_, err := OpenPostgres(raw)
		if !errors.Is(err, ErrInvalid) || strings.Contains(err.Error(), "secret") {
			t.Fatal("expected invalid URL with a sanitized error")
		}
	}
	cfg, err := postgresConfig(base)
	check(t, err)
	if cfg.TLSConfig == nil || cfg.TLSConfig.InsecureSkipVerify || cfg.TLSConfig.ServerName != "db.invalid" || len(cfg.Fallbacks) != 0 {
		t.Fatal("expected verify-full TLS with no plaintext fallback")
	}
	cfg, err = postgresConfig("postgresql://user:se%3Acret@127.0.0.1/db?sslmode=disable")
	check(t, err)
	if cfg.TLSConfig != nil || cfg.Password != "se:cret" {
		t.Fatal("unexpected local connection settings")
	}
	// A closed loopback listener gives a connection error without a live service.
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	check(t, err)
	addr := ln.Addr().String()
	check(t, ln.Close())
	_, err = OpenPostgres("postgres://user:secret@" + addr + "/finplan?sslmode=disable")
	if err == nil || !strings.Contains(err.Error(), "cannot connect") || strings.Contains(err.Error(), "secret") {
		t.Fatal("expected a sanitized connection failure")
	}
}

func TestPostgresMigration(t *testing.T) {
	raw := pgtest.URL(t)
	cfg, err := postgresConfig(raw)
	check(t, err)
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	t.Run("migration lock timeout", func(t *testing.T) {
		tx, err := db.Begin()
		check(t, err)
		defer tx.Rollback()
		_, err = tx.Exec("SELECT pg_advisory_xact_lock(hashtext('finplan.schema_migrations'))")
		check(t, err)
		t.Setenv("PGOPTIONS", "-c lock_timeout=100ms")
		_, err = OpenPostgres(raw)
		if err == nil || !strings.Contains(err.Error(), "migration failed") {
			t.Fatal("expected migration lock timeout")
		}
	})
	// Fail midway through DDL. A subsequent start should need no repair to
	// artifacts from the failed attempt.
	runSQL(t, db, "CREATE TABLE assets (bad_column TEXT)")
	_, err = OpenPostgres(raw)
	if err == nil || !strings.Contains(err.Error(), "migration failed") || strings.Contains(err.Error(), raw) {
		t.Fatal("expected a sanitized migration failure")
	}
	runSQL(t, db, "DROP TABLE assets")
	results := make(chan error, 2)
	for range 2 {
		go func() {
			s, err := OpenPostgres(raw)
			if err == nil {
				err = s.Close()
			}
			results <- err
		}()
	}
	a, b := <-results, <-results
	check(t, a)
	check(t, b)
	var count int
	check(t, db.QueryRow("SELECT count(*) FROM plans").Scan(&count))
	if count != 1 {
		t.Fatal("duplicate seed plans", count)
	}
	runSQL(t, db, "UPDATE schema_migrations SET version=1")
	_, err = OpenPostgres(raw)
	expect(t, err, errUnowned)
	runSQL(t, db, "UPDATE schema_migrations SET version=99")
	_, err = OpenPostgres(raw)
	expect(t, err, errUnsupported)
}
