package storage

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"finplan/internal/pgtest"
	"finplan/internal/testutil"

	"github.com/gofrs/flock"
	"github.com/pressly/goose/v3"
)

// Exercise the same initialization paths as startup, including a single
// connection for SQLite and a separate disposable schema for each PG test.
type migrationDB struct {
	*Store
	postgres bool
}

func (m migrationDB) init(ctx context.Context, files fs.FS) error {
	if m.postgres {
		return m.initializePostgres(ctx, files)
	}
	return m.initialize(ctx, goose.DialectSQLite3, files)
}

func testMigrations(t *testing.T, test func(*testing.T, migrationDB)) {
	t.Helper()
	for _, driver := range []string{"sqlite", "pgx"} {
		t.Run(driver, func(t *testing.T) {
			dsn := ":memory:?" + sqlitePragmas
			if driver == "pgx" {
				dsn = pgtest.URL(t)
			}
			db, err := sql.Open(driver, dsn)
			check(t, err)
			t.Cleanup(func() { check(t, db.Close()) })
			if driver == "sqlite" {
				db.SetMaxOpenConns(1)
			}
			test(t, migrationDB{&Store{db: db, owner: "local", limits: DefaultLimits()}, driver == "pgx"})
		})
	}
}

func migrationSet(t *testing.T) fstest.MapFS {
	t.Helper()
	set := fstest.MapFS{}
	entries, err := migrations.ReadDir("migrations")
	check(t, err)
	for _, entry := range entries {
		path := "migrations/" + entry.Name()
		data, err := migrations.ReadFile(path)
		check(t, err)
		set[path] = &fstest.MapFile{Data: data}
	}
	return set
}

func up(sql string) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte("-- +goose Up\n" + sql + "\n")}
}

// Goose opens the SQL file after choosing which versions to apply. Pause
// there so a second opener would see the old history without an outer lock.
type pausedMigration struct {
	fs.FS
	path  string
	pause func()
}

func (p pausedMigration) Open(name string) (fs.File, error) {
	if name == p.path {
		p.pause()
	}
	return p.FS.Open(name)
}

func raceUpgrade(t *testing.T, first, second func(fs.FS) error) error {
	t.Helper()
	const path = "migrations/90001_increment.sql"
	files := migrationSet(t)
	files[path] = up("UPDATE plans SET revision = revision + 1;")
	ready, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	paused := pausedMigration{files, path, sync.OnceFunc(func() {
		close(ready)
		<-resume
	})}
	done, waiting := make(chan error, 1), make(chan error, 1)
	go func() { done <- first(paused) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("first opener did not reach pending migration: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("first opener timed out")
	}
	go func() { waiting <- second(files) }()
	select {
	case err := <-waiting:
		release()
		check(t, <-done)
		t.Fatalf("second opener finished before the first committed: %v", err)
	case <-time.After(250 * time.Millisecond):
		release()
	}
	check(t, <-done)
	return <-waiting
}

func TestSQLiteConcurrentUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "concurrent.db")
	s := mustOpen(t, path)
	reopen := func(files fs.FS) error {
		store, err := open(t.Context(), "sqlite", path, files)
		if err != nil {
			return err
		}
		return store.Close()
	}
	check(t, raceUpgrade(t, reopen, reopen))
	assertCount(t, s.db, "SELECT count(*) FROM goose_db_version WHERE version_id=90001", 1)
	assertCount(t, s.db, "SELECT revision FROM plans", 2)
}

func TestSQLiteMigrationLockTimeout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "busy.db")
	guard := flock.New(path + sqliteLockSuffix)
	check(t, guard.Lock())
	defer func() { _ = guard.Close() }() // Explicitly unlocked and checked below.
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err := open(ctx, "sqlite", path, migrations)
	expect(t, err, context.DeadlineExceeded)
	check(t, guard.Close())
	assertSeed(t, mustOpen(t, path).db)
}

func TestPostgresWaitingOlderBinary(t *testing.T) {
	raw := pgtest.URL(t)
	first, err := OpenPostgres(raw)
	check(t, err)
	defer testutil.Close(t, first)
	second, err := OpenPostgres(raw)
	check(t, err)
	defer testutil.Close(t, second)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	// The second binary has no pending migrations of its own.
	err = raceUpgrade(t,
		func(files fs.FS) error { return first.initializePostgres(ctx, files) },
		func(fs.FS) error { return second.initializePostgres(ctx, migrations) })
	expect(t, err, errUnsupported)
}

func assertCount(t *testing.T, db *sql.DB, query string, want int) {
	t.Helper()
	var n int
	check(t, db.QueryRowContext(t.Context(), query).Scan(&n))
	if n != want {
		t.Fatalf("%s: got %d, want %d", query, n, want)
	}
}

func assertSeed(t *testing.T, db *sql.DB) {
	t.Helper()
	assertCount(t, db, "SELECT count(*) FROM users", 1)
	assertCount(t, db, "SELECT count(*) FROM preferences", 1)
	assertCount(t, db, "SELECT count(*) FROM plans", 1)
	assertCount(t, db, "SELECT count(*) FROM plan_revisions WHERE revision=1 AND source='baseline'", 1)
	assertCount(t, db, `SELECT count(*) FROM users u JOIN preferences p ON u.id=p.owner_id
		JOIN plans s ON p.selected=s.id AND u.id=s.owner_id
		WHERE u.id='local' AND NOT u.suspended AND u.auth_version=0 AND s.name='Baseline'`, 1)
}

func TestEmbeddedMigrations(t *testing.T) {
	testMigrations(t, func(t *testing.T, m migrationDB) {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		check(t, m.init(ctx, migrations))
		assertSeed(t, m.db)
		initial := load(t, m.Store, prefs(t, m.Store).Selected)
		plan, err := m.Save(ctx, household(initial))
		check(t, err)
		check(t, m.init(ctx, migrations))
		expectPlan(t, m.Store, plan)
		assertCount(t, m.db, "SELECT count(*) FROM plans", 1)
		assertCount(t, m.db, "SELECT count(*) FROM goose_db_version WHERE is_applied AND version_id>0", len(migrationSet(t)))
		indexes := "SELECT count(*) FROM sqlite_master WHERE type='index' AND name IN ('plans_by_owner','api_keys_by_owner')"
		if m.postgres {
			indexes = "SELECT count(*) FROM pg_indexes WHERE schemaname=current_schema() AND indexname IN ('plans_by_owner','api_keys_by_owner')"
		}
		assertCount(t, m.db, indexes, 2)
		for _, query := range []string{
			"INSERT INTO users (id,provider,issuer,subject) VALUES ('dup','local','local','local')",
			"INSERT INTO api_keys (id,owner_id,name,created_at,verifier,grant_code,ends_at,end_kind) VALUES ('key','absent','name',0,'verifier',1,900000,'expiry')",
			"DELETE FROM users WHERE id='local'",
		} {
			if _, err := m.db.ExecContext(t.Context(), query); err == nil {
				t.Fatalf("missing constraint: %s", query)
			}
		}
		// The same key must be valid when only the owner changes.
		runSQL(t, m.db, "INSERT INTO api_keys (id,owner_id,name,created_at,verifier,grant_code,ends_at,end_kind) VALUES ('key','local','name',0,'verifier',1,900000,'expiry')")
	})
}

func TestForwardMigrationRecovery(t *testing.T) {
	testMigrations(t, func(t *testing.T, m migrationDB) {
		ctx := t.Context()
		check(t, m.init(ctx, migrations))
		owner, err := m.ForIdentity(ctx, "test", "issuer", "subject")
		check(t, err)
		settings := prefs(t, owner)
		plan, err := owner.Save(ctx, household(load(t, owner, settings.Selected)))
		check(t, err)
		_, key, err := owner.CreateAPIKey(ctx, "existing", PlansRead, 3600, func() error { return nil })
		check(t, err)

		set := migrationSet(t)
		set["migrations/90001_copy.sql"] = up("CREATE TABLE copied AS SELECT id FROM plans;")
		set["migrations/90002_change.sql"] = up("ALTER TABLE copied ADD COLUMN n INTEGER DEFAULT 0;\nINSERT INTO missing_table VALUES (1);")
		set["migrations/90003_finish.sql"] = up("UPDATE copied SET n=1;")
		if err := m.init(ctx, set); err == nil {
			t.Fatal("failed migration accepted")
		}
		assertCount(t, m.db, "SELECT count(*) FROM copied", 2)
		assertCount(t, m.db, "SELECT max(version_id) FROM goose_db_version", 90001)
		if _, err := m.db.ExecContext(t.Context(), "UPDATE copied SET n=2"); err == nil {
			t.Fatal("failed DDL was committed")
		}
		set["migrations/90002_change.sql"] = up("ALTER TABLE copied ADD COLUMN n INTEGER DEFAULT 0;")
		check(t, m.init(ctx, set))
		check(t, m.init(ctx, set))
		assertCount(t, m.db, "SELECT count(*) FROM copied WHERE n=1", 2)
		assertCount(t, m.db, "SELECT count(*) FROM goose_db_version WHERE version_id>=90001", 3)
		view, _, err := m.ForAPIKey(ctx, key)
		check(t, err)
		expectPlan(t, view, plan)
		if prefs(t, view) != settings {
			t.Fatal("preferences changed during upgrade")
		}
		expect(t, m.init(ctx, migrations), errUnsupported)
		runSQL(t, m.db, "DELETE FROM goose_db_version WHERE version_id=90002")
		if err := m.init(ctx, set); err == nil {
			t.Fatal("accepted migration history with a gap")
		}
	})
}

func TestSeedRetry(t *testing.T) {
	testMigrations(t, func(t *testing.T, m migrationDB) {
		set := migrationSet(t)
		set["migrations/90001_block.sql"] = up("ALTER TABLE plans ADD COLUMN blocker INTEGER NOT NULL;")
		if err := m.init(t.Context(), set); err == nil {
			t.Fatal("expected seed failure")
		}
		assertCount(t, m.db, "SELECT max(version_id) FROM goose_db_version", 90001)
		assertCount(t, m.db, "SELECT count(*) FROM users", 0)
		assertCount(t, m.db, "SELECT count(*) FROM preferences", 0)
		assertCount(t, m.db, "SELECT count(*) FROM plans", 0)
		runSQL(t, m.db, "ALTER TABLE plans DROP COLUMN blocker")
		check(t, m.init(t.Context(), set))
		assertSeed(t, m.db)
	})
}

type inaccessibleFS struct{ fs.FS }

func (inaccessibleFS) Sub(string) (fs.FS, error) { return nil, fs.ErrPermission }

func TestMigrationFailures(t *testing.T) {
	testMigrations(t, func(t *testing.T, m migrationDB) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		expect(t, m.init(ctx, migrations), context.Canceled)
		expect(t, m.init(t.Context(), inaccessibleFS{}), fs.ErrPermission)
		for _, files := range []fstest.MapFS{
			{},
			{"migrations/00001_bad.sql": {Data: []byte("SELECT 1;")}},
			{"migrations/00001_a.sql": up("SELECT 1;"), "migrations/00001_b.sql": up("SELECT 1;")},
		} {
			if err := m.init(t.Context(), files); err == nil {
				t.Fatal("invalid migrations accepted")
			}
		}
		runSQL(t, m.db, "DROP TABLE IF EXISTS goose_db_version")
		runSQL(t, m.db, "CREATE TABLE goose_db_version (invalid INTEGER)")
		if err := m.init(t.Context(), migrations); err == nil {
			t.Fatal("invalid history table accepted")
		}
		runSQL(t, m.db, "DROP TABLE goose_db_version")
		runSQL(t, m.db, "CREATE TABLE assets (marker INTEGER); INSERT INTO assets VALUES (42)")
		if err := m.init(t.Context(), migrations); err == nil {
			t.Fatal("conflicting schema accepted")
		}
		assertCount(t, m.db, "SELECT marker FROM assets", 42)
		assertCount(t, m.db, "SELECT max(version_id) FROM goose_db_version", 0)
		runSQL(t, m.db, "DROP TABLE assets")
		check(t, m.init(t.Context(), migrations))
		assertSeed(t, m.db)
	})
}

func TestSQLiteMigrationMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "metadata.db")
	s := mustOpen(t, path)
	runSQL(t, s.db, "INSERT INTO goose_db_version (version_id,is_applied) VALUES (9999,TRUE)")
	check(t, s.Close())
	_, err := Open(path)
	if !errors.Is(err, errUnsupported) {
		t.Fatal(err)
	}
}
