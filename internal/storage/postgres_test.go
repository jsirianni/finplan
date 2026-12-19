package storage

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"finplan/internal/pgtest"
	"finplan/internal/testutil"

	"github.com/jackc/pgx/v5/stdlib"
)

func TestPostgresConfig(t *testing.T) {
	const base = "postgres://user:secret@db.invalid/finplan" // #nosec G101 -- Synthetic URL for configuration tests.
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
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp4", "127.0.0.1:0")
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
	defer testutil.Close(t, db)
	// Race the initial creation of both Goose's history and the application schema.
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
	assertSeed(t, db)
	assertCount(t, db, "SELECT count(*) FROM goose_db_version WHERE version_id=1", 1)
	runSQL(t, db, "INSERT INTO goose_db_version (version_id, is_applied) VALUES (9999, TRUE)")
	_, err = OpenPostgres(raw)
	expect(t, err, errUnsupported)

	// A different search_path in the same database has its own history.
	other, err := OpenPostgres(pgtest.URL(t))
	check(t, err)
	defer testutil.Close(t, other)
	assertSeed(t, other.db)
	assertCount(t, other.db, "SELECT count(*) FROM goose_db_version WHERE version_id=9999", 0)
}

func TestPostgresMigrationLock(t *testing.T) {
	raw := pgtest.URL(t)
	cfg, err := postgresConfig(raw)
	check(t, err)
	db := stdlib.OpenDB(*cfg)
	defer testutil.Close(t, db)
	s := &Store{db: db}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	// Hold the same lock on a separate connection to exercise the startup deadline.
	tx, err := db.BeginTx(ctx, nil)
	check(t, err)
	defer func() { _ = tx.Rollback() }() // Fallback on early exit. Commit or explicit rollback reports completion.
	_, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", migrationLockID)
	check(t, err)
	short, stop := context.WithTimeout(ctx, 250*time.Millisecond)
	defer stop()
	expect(t, s.initializePostgres(short, migrations), context.DeadlineExceeded)
	check(t, tx.Rollback())
	check(t, s.initializePostgres(ctx, migrations))

	// Independent pools cannot reenter a leaked advisory lock. Race two
	// upgrades, then retry after an error and a cancelled statement.
	other := &Store{db: stdlib.OpenDB(*cfg)}
	defer testutil.Close(t, other)
	files := migrationSet(t)
	files["migrations/90001_once.sql"] = up("CREATE TABLE once_only (id INTEGER);")
	done := make(chan error, 2)
	for _, store := range []*Store{s, other} {
		go func() { done <- store.initializePostgres(ctx, files) }()
	}
	for range 2 {
		check(t, <-done)
	}
	assertCount(t, db, "SELECT count(*) FROM goose_db_version WHERE version_id=90001", 1)
	assertSeed(t, db)
	files["migrations/90002_retry.sql"] = up("SELECT 1/0;")
	if err := s.initializePostgres(ctx, files); err == nil {
		t.Fatal("expected statement error")
	}
	files["migrations/90002_retry.sql"] = up("SELECT pg_sleep(20);")
	short, stop = context.WithTimeout(ctx, 1500*time.Millisecond)
	defer stop()
	if err := other.initializePostgres(short, files); err == nil || short.Err() == nil {
		t.Fatal("expected migration timeout")
	}
	files["migrations/90002_retry.sql"] = up("INSERT INTO once_only VALUES (1);")
	check(t, s.initializePostgres(ctx, files))
	assertCount(t, db, "SELECT count(*) FROM once_only", 1)
}

func TestPostgresReadOnlyMigration(t *testing.T) {
	raw := pgtest.URL(t)
	t.Setenv("PGOPTIONS", "-c default_transaction_read_only=on")
	if _, err := OpenPostgres(raw); err == nil || !strings.Contains(err.Error(), "migration failed") || strings.Contains(err.Error(), raw) {
		t.Fatal("expected sanitized failure on read-only database")
	}
}

func TestPostgresSelectionAfterDelete(t *testing.T) {
	s, err := OpenPostgres(pgtest.URL(t))
	check(t, err)
	defer testutil.Close(t, s)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	fallback := prefs(t, s)
	target, err := s.Create(ctx, "Delete me")
	check(t, err)

	// Hold an uncommitted deletion and its replacement selection on one
	// connection until SetPreferences has taken its first statement snapshot.
	tx, err := s.db.BeginTx(ctx, nil)
	check(t, err)
	defer func() { _ = tx.Rollback() }() // Fallback on early exit. Commit or explicit rollback reports completion.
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
	defer testutil.Close(t, s)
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
	check(t, s.db.QueryRowContext(t.Context(), "SELECT count(*), count(DISTINCT child) FROM inserts").Scan(&total, &tables))
	if total != 3 || tables != 3 {
		t.Fatalf("got %d insert statements across %d tables, want one per table", total, tables)
	}
}
