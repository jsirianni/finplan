package storage

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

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

func TestPostgresSelectionAfterDelete(t *testing.T) {
	s, err := OpenPostgres(pgtest.URL(t))
	check(t, err)
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	fallback := prefs(t, s)
	target, err := s.Create(ctx, "Delete me")
	check(t, err)

	// Hold an uncommitted deletion and its replacement selection on one
	// connection until SetPreferences has taken its first statement snapshot.
	tx, err := s.db.BeginTx(ctx, nil)
	check(t, err)
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, "UPDATE preferences SET selected=$1 WHERE owner_id=$2", fallback.Selected, s.owner)
	check(t, err)
	_, err = tx.ExecContext(ctx, "DELETE FROM plans WHERE id=$1", target.ID)
	check(t, err)
	result := make(chan error, 1)
	go func() {
		result <- s.SetPreferences(ctx, Preferences{Selected: target.ID, Theme: "dark", Real: true})
	}()
	for {
		var waiting bool
		check(t, tx.QueryRowContext(ctx, `SELECT EXISTS (
            SELECT 1 FROM pg_locks WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid))
        )`).Scan(&waiting))
		if waiting {
			break
		}
		select {
		case err := <-result:
			t.Fatalf("selection finished before deletion committed: %v", err)
		case <-time.After(5 * time.Millisecond):
		}
	}
	check(t, tx.Commit())
	expect(t, <-result, ErrNotFound)
	if got := prefs(t, s); got != fallback {
		t.Fatalf("got %+v, want fallback %+v", got, fallback)
	}
}

func TestPostgresFullPlanInsertCount(t *testing.T) {
	s, err := OpenPostgres(pgtest.URL(t))
	check(t, err)
	defer s.Close()
	runSQL(t, s.db, `CREATE TABLE inserts (child TEXT);
        CREATE FUNCTION count_insert() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            INSERT INTO inserts VALUES (TG_TABLE_NAME);
            RETURN NULL;
        END $$`)
	for _, table := range []string{"people", "assets", "liabilities"} {
		runSQL(t, s.db, "CREATE TRIGGER count_insert AFTER INSERT ON "+table+" FOR EACH STATEMENT EXECUTE FUNCTION count_insert()")
	}
	p := fullPlan(load(t, s, prefs(t, s).Selected))
	_, err = s.Save(t.Context(), p)
	check(t, err)
	var total, tables int
	check(t, s.db.QueryRow("SELECT count(*), count(DISTINCT child) FROM inserts").Scan(&total, &tables))
	if total != 3 || tables != 3 {
		t.Fatalf("got %d insert statements across %d tables, want one per table", total, tables)
	}
}
