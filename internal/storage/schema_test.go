package storage

import (
	"database/sql"
	"errors"
	"testing"

	"finplan/internal/finance"

	"github.com/jackc/pgx/v5/pgconn"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func TestFreshSchema(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		db := open()
		// Exercise the current schema independently of the write path. Insert
		// children in reverse order to check ordering by position on reopen.
		runSQL(t, db.db, `INSERT INTO users (id,provider,issuer,subject,auth_version) VALUES ('alice-id','fixture','issuer','alice',2);
            INSERT INTO plans VALUES ('alice-id','travel','Travel',9,2024,95,TRUE,TRUE,'NC',225,350,1200,6000001,5000002,4000003);
            INSERT INTO people VALUES ('travel',1,32,52,65,300,7500000,50000,240000), ('travel',0,34,54,67,210,8200000,75000,360000);
            INSERT INTO assets VALUES ('travel',1,'Home','property',30000000,2026,200), ('travel',0,'Savings','cash',8000001,2024,125);
            INSERT INTO liabilities VALUES ('travel',1,'Down payment','transfer',6000000,2026,1,0), ('travel',0,'Mortgage','mortgage',24000000,2026,30,515);
            INSERT INTO preferences VALUES ('alice-id','travel','light',TRUE);`)
		check(t, db.Close())
		db = open()
		assertCount(t, db.db, "SELECT count(*) FROM goose_db_version WHERE version_id=1 AND is_applied", 1)
		alice, err := db.ForIdentity(t.Context(), "fixture", "issuer", "alice")
		check(t, err)
		if alice.owner != "alice-id" || alice.authVersion != 2 {
			t.Fatal("hosted identity changed")
		}
		_, err = db.Get(t.Context(), "travel")
		expect(t, err, ErrNotFound)
		_, err = alice.Get(t.Context(), prefs(t, db).Selected)
		expect(t, err, ErrNotFound)
		verifyStoredPlan(t, alice, Summary{"travel", "Travel", 9}, "light", true)
		// Opening the database never fabricates history for a fixture.
		assertCount(t, db.db, "SELECT count(*) FROM plan_revisions WHERE plan_id='travel'", 0)
		verifyConstraints(t, db.db)
	})
}

// Each insert violates one invariant. A new column or unrelated SQL error
// must not make a missing constraint look like a successful rejection.
func verifyConstraints(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, probe := range []struct {
		name, statement string
		sqliteCode      int
		sqlState        string
	}{
		{"unique identity", `INSERT INTO users (id, provider, issuer, subject)
			VALUES ('other', 'fixture', 'issuer', 'alice')`, sqlite3.SQLITE_CONSTRAINT_UNIQUE, "23505"},
		{"asset position", `INSERT INTO assets (plan_id, position, name, type, amount, start_year, expected_return)
			VALUES ('travel', 0, 'Other', 'cash', 100, 2024, 0)`, sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY, "23505"},
		{"orphan revision", `INSERT INTO plan_revisions VALUES ('missing',1,0,'browser',NULL,NULL,'{}')`, sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY, "23503"},
		{"unattributed API revision", `INSERT INTO plan_revisions VALUES ('travel',1,0,'apiKey',NULL,NULL,'{}')`, sqlite3.SQLITE_CONSTRAINT_CHECK, "23514"},
		{"restore from current", `INSERT INTO plan_revisions VALUES ('travel',3,0,'restore',NULL,2,'{}')`, sqlite3.SQLITE_CONSTRAINT_CHECK, "23514"},
		{"forged restore", `INSERT INTO plan_revisions VALUES ('travel',3,0,'browser',NULL,1,'{}')`, sqlite3.SQLITE_CONSTRAINT_CHECK, "23514"},
		{"key owner", `INSERT INTO api_keys (id, owner_id, name, created_at, verifier, grant_code,ends_at,end_kind)
			VALUES ('orphan', 'missing', 'Orphan', 1700000000789, 'digest', 1,1700000900789,'expiry')`, sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY, "23503"},
		{"negative grants", `INSERT INTO api_keys (id,owner_id,name,created_at,verifier,grant_code,ends_at,end_kind) VALUES ('bad','local','Bad',0,'digest',-1,900000,'expiry')`, sqlite3.SQLITE_CONSTRAINT_CHECK, "23514"},
		{"empty grants", `INSERT INTO api_keys (id,owner_id,name,created_at,verifier,grant_code,ends_at,end_kind) VALUES ('bad','local','Bad',0,'digest',0,900000,'expiry')`, sqlite3.SQLITE_CONSTRAINT_CHECK, "23514"},
		{"unknown grant", `INSERT INTO api_keys (id,owner_id,name,created_at,verifier,grant_code,ends_at,end_kind) VALUES ('bad','local','Bad',0,'digest',64,900000,'expiry')`, sqlite3.SQLITE_CONSTRAINT_CHECK, "23514"},
		{"missing grants", `INSERT INTO api_keys (id,owner_id,name,created_at,verifier,ends_at,end_kind) VALUES ('bad','local','Bad',0,'digest',900000,'expiry')`, sqlite3.SQLITE_CONSTRAINT_CHECK, "23514"},
		{"MCP write scope", `INSERT INTO mcp_grants
			(id,owner_id,auth_version,client_id,resource,grant_code,created_at,ends_at,issued_at,access_ends,generation)
			VALUES ('id','alice-id',2,'app','https://example.test/mcp',4,0,3600000,0,900000,0)`, sqlite3.SQLITE_CONSTRAINT_CHECK, "23514"},
		{"MCP overlong access", `INSERT INTO mcp_grants
			(id,owner_id,auth_version,client_id,resource,grant_code,created_at,ends_at,issued_at,access_ends,generation)
			VALUES ('id','alice-id',2,'app','https://example.test/mcp',3,0,3600000,0,900001,0)`, sqlite3.SQLITE_CONSTRAINT_CHECK, "23514"},
		{"MCP refresh owner", `INSERT INTO mcp_refresh (verifier,grant_id,generation)
			VALUES ('digest','missing',0)`, sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY, "23503"},
		{"MCP unregistered tool", `INSERT INTO mcp_activity (owner_id,seq,grant_id,at_ms,tool,outcome)
			VALUES ('alice-id',1,'id',0,'delete_plan','denied')`, sqlite3.SQLITE_CONSTRAINT_CHECK, "23514"},
		{"MCP unmapped success", `INSERT INTO mcp_activity (owner_id,seq,grant_id,at_ms,tool,outcome)
			VALUES ('alice-id',1,'id',0,'','success')`, sqlite3.SQLITE_CONSTRAINT_CHECK, "23514"},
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

func verifyStoredPlan(t *testing.T, owner *Store, summary Summary, theme string, realTerms bool) {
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
