package storage

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"finplan/internal/finance"
	"finplan/internal/pgtest"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pressly/goose/v3"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// The frozen SQL is a copy from f1d6e80. Compare it independently of the
// upgrade, because Goose skips an already-applied migration even if edited.
func TestGooseV1Unchanged(t *testing.T) {
	want, err := os.ReadFile("testdata/goose-v1/00001_initial.sql")
	check(t, err)
	got, err := migrations.ReadFile("migrations/00001_initial.sql")
	check(t, err)
	// Git may check out the new fixture with CRLF alongside an older LF file.
	normalize := func(b []byte) []byte { return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")) }
	if !bytes.Equal(normalize(got), normalize(want)) {
		t.Fatal("the historical Goose v1 migration changed")
	}
}

func TestGooseV1Upgrade(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "prior.db")
		check(t, os.WriteFile(path, nil, 0600))
		raw, err := sql.Open("sqlite", path+"?"+sqlitePragmas)
		check(t, err)
		raw.SetMaxOpenConns(1)
		seedGooseV1(t, raw, goose.DialectSQLite3)
		verifyGooseUpgrade(t, func() *Store { return mustOpen(t, path) })
	})
	t.Run("postgres", func(t *testing.T) {
		source := pgtest.URL(t)
		raw, err := sql.Open("pgx", source)
		check(t, err)
		seedGooseV1(t, raw, goose.DialectPostgres)
		verifyGooseUpgrade(t, func() *Store {
			s, err := OpenPostgres(source)
			check(t, err)
			t.Cleanup(func() { check(t, s.Close()) })
			return s
		})
	})
}

// Use Goose directly to avoid running the current seeding code against
// an old schema. Only the two public openers see the current migrations.
func seedGooseV1(t *testing.T, raw *sql.DB, dialect goose.Dialect) {
	t.Helper()
	defer raw.Close()
	provider, err := goose.NewProvider(dialect, raw, os.DirFS("testdata/goose-v1"), goose.WithDisableGlobalRegistry(true))
	check(t, err)
	_, err = provider.Up(t.Context())
	check(t, err)
	assertCount(t, raw, "SELECT max(version_id) FROM goose_db_version", 1)
	data, err := os.ReadFile("testdata/v1_data.sql")
	check(t, err)
	_, err = raw.ExecContext(t.Context(), string(data))
	check(t, err)
}

func verifyGooseUpgrade(t *testing.T, open func() *Store) {
	t.Helper()
	ctx := t.Context()
	// There is only v1 today. Each new real migration must apply exactly
	// once across the first open and the following restart.
	files, err := migrations.ReadDir("migrations")
	check(t, err)
	for pass := range 2 {
		db := open()
		assertCount(t, db.db, "SELECT count(*) FROM goose_db_version WHERE version_id>0", len(files))
		for _, file := range files {
			version, err := goose.NumericComponent(file.Name())
			check(t, err)
			var count int
			check(t, db.db.QueryRowContext(ctx, "SELECT count(*) FROM goose_db_version WHERE version_id=$1 AND is_applied", version).Scan(&count))
			if count != 1 {
				t.Fatalf("open %d: migration %d applied %d times", pass+1, version, count)
			}
		}
		assertCount(t, db.db, "SELECT count(*) FROM users", 3)
		assertCount(t, db.db, "SELECT count(*) FROM preferences", 3)
		assertCount(t, db.db, "SELECT count(*) FROM plans", 3)
		alice, err := db.ForIdentity(ctx, "fixture", "issuer", "alice")
		check(t, err)
		if alice.owner != "alice-id" || alice.authVersion != 2 {
			t.Fatal("hosted owner identity changed")
		}
		_, err = db.ForIdentity(ctx, "fixture", "issuer", "bob")
		expect(t, err, ErrAccessRevoked)
		verifyPriorPlan(t, db, Summary{"home", "Local savings", 7}, "dark", true)
		verifyPriorPlan(t, alice, Summary{"travel", "Travel", 9}, "light", true)
		_, err = alice.Get(ctx, "home")
		expect(t, err, ErrNotFound)
		_, err = db.Get(ctx, "travel")
		expect(t, err, ErrNotFound)

		keys, err := alice.APIKeys(ctx)
		check(t, err)
		want := APIKey{ID: "active01", Name: "Active", Masked: "fp_active01…", CreatedAt: time.UnixMilli(1700000000123).UTC()}
		if len(keys) != 1 || keys[0] != want {
			t.Fatal("key metadata changed")
		}
		bearer, err := db.ForAPIKey(ctx, "fixture-active-key")
		check(t, err)
		verifyPriorPlan(t, bearer, Summary{"travel", "Travel", 9}, "light", true)
		_, err = db.ForAPIKey(ctx, "fixture-revoked-key")
		expect(t, err, ErrAPIKeyNotFound)

		verifyPriorConstraints(t, db.db)
		if pass == 1 {
			// Inspect the suspended owner's work only after both restarts.
			check(t, db.SetSuspended(ctx, "fixture", "issuer", "bob", false))
			bob, err := db.ForIdentity(ctx, "fixture", "issuer", "bob")
			check(t, err)
			if bob.owner != "bob-id" || bob.authVersion != 3 {
				t.Fatal("suspended owner's identity changed")
			}
			verifyPriorPlan(t, bob, Summary{"school", "School", 4}, "dark", false)
		}
		check(t, db.Close())
	}
}

// Each insert violates one invariant. A new column or unrelated SQL error
// must not make a missing constraint look like a successful rejection.
func verifyPriorConstraints(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, probe := range []struct {
		name, statement string
		sqliteCode      int
		sqlState        string
	}{
		{"unique identity", `INSERT INTO users (id, provider, issuer, subject)
			VALUES ('other', 'fixture', 'issuer', 'alice')`, sqlite3.SQLITE_CONSTRAINT_UNIQUE, "23505"},
		{"asset position", `INSERT INTO assets (plan_id, position, name, type, amount, start_year, expected_return)
			VALUES ('home', 0, 'Other', 'cash', 100, 2024, 0)`, sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY, "23505"},
		{"key owner", `INSERT INTO api_keys (id, owner_id, name, created_at, verifier)
			VALUES ('orphan', 'missing', 'Orphan', 1700000000789, 'digest')`, sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY, "23503"},
	} {
		_, err := db.ExecContext(t.Context(), probe.statement)
		if err == nil {
			t.Fatalf("%s constraint accepted invalid data", probe.name)
		}
		if e, ok := errors.AsType[*sqlite.Error](err); ok && e.Code() == probe.sqliteCode {
			continue
		}
		if e, ok := errors.AsType[*pgconn.PgError](err); ok && e.Code == probe.sqlState {
			continue
		}
		t.Fatalf("%s: expected SQLite code %d or SQLSTATE %s, got %v", probe.name, probe.sqliteCode, probe.sqlState, err)
	}
}

func verifyPriorPlan(t *testing.T, owner *Store, summary Summary, theme string, realTerms bool) {
	t.Helper()
	plans, err := owner.List(t.Context())
	check(t, err)
	if len(plans) != 1 || plans[0] != summary || prefs(t, owner) != (Preferences{Selected: summary.ID, Theme: theme, Real: realTerms}) {
		t.Fatal("saved plan, selection or settings changed", summary.ID)
	}
	expectPlan(t, owner, finance.Plan{
		ID: summary.ID, Name: summary.Name, Revision: summary.Revision,
		Year: 2024, LifeAge: 95, FIEnabled: true, Gross: true, State: "NC",
		Inflation: 225, WithdrawalRate: 350, DebtRate: 1200,
		Spending: 6000001, FISpending: 5000002, RetirementSpending: 4000003,
		People: []finance.Person{
			{Age: 34, FIAge: 54, RetirementAge: 67, Growth: 210, Income: 8200000, FIIncome: 75000, RetirementIncome: 360000},
			{Age: 32, FIAge: 52, RetirementAge: 65, Growth: 300, Income: 7500000, FIIncome: 50000, RetirementIncome: 240000},
		},
		Assets: []finance.Asset{
			{Name: "Savings", Type: "cash", Amount: 8000001, Start: 2024, Return: 125},
			{Name: "Home", Type: "property", Amount: 30000000, Start: 2026, Return: 200},
		},
		Liabilities: []finance.Liability{
			{Name: "Mortgage", Type: "mortgage", Amount: 24000000, Start: 2026, Duration: 30, Rate: 515},
			{Name: "Down payment", Type: "transfer", Amount: 6000000, Start: 2026, Duration: 1},
		},
	})
}
