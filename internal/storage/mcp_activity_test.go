package storage

import (
	"testing"
	"time"
)

func TestMCPActivityBounds(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		ctx := t.Context()
		now := time.UnixMilli(1800000000123)
		db := open().WithKeyClock(func() time.Time { return now })
		alice := mcpOwner(t, db, "alice")
		bob := mcpOwner(t, db, "bob")
		_, rest := issueKey(t, alice, 3600)
		check(t, admit(t, db, rest).RecordAPIKeyUse(ctx, ListPlans, 200))
		tokens := connectMCP(t, alice, "app", PlansRead)
		scoped, grant := admitMCP(t, db, tokens.Access)
		// Fill the owner's budget with same-millisecond calls. MCP must
		// evict the oldest of its own calls without touching REST history.
		runSQL(t, db.db, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<10000)
 INSERT INTO mcp_activity SELECT owner_id,i,id,created_at,'get_plan','success' FROM mcp_grants CROSS JOIN n`)
		runSQL(t, db.db, "UPDATE users SET mcp_seq=10000 WHERE subject='alice'")
		check(t, scoped.RecordMCPUse(ctx, grant.ID, "run_projection", "denied"))
		assertCount(t, db.db, "SELECT count(*) FROM mcp_activity", 10000)
		assertCount(t, db.db, "SELECT count(*) FROM mcp_activity WHERE seq=1", 0)
		assertCount(t, db.db, "SELECT count(*) FROM api_key_activity WHERE seq=1", 1)
		assertCount(t, db.db, "SELECT count(*) FROM users WHERE activity_seq=1 AND mcp_seq=10001", 1)
		events, next, err := alice.MCPHistory(ctx, "")
		check(t, err)
		if len(events) != 100 || next == nil || events[0].Tool != "run_projection" || events[0].Outcome != "denied" || events[0].ID != grant.ID || !events[0].At.Equal(now) {
			t.Fatal("wrong first page")
		}
		foreign, more, err := bob.MCPHistory(ctx, *next)
		check(t, err)
		if len(foreign) != 0 || more != nil {
			t.Fatal("history crossed owners")
		}
		check(t, scoped.RecordMCPUse(ctx, grant.ID, "estimate_benefit", "denied"))
		events, next, err = alice.MCPHistory(ctx, *next)
		check(t, err)
		if len(events) != 100 || next == nil {
			t.Fatal("missing second page")
		}
		pos, err := parsePosition(*next)
		check(t, err)
		if pos.seq != 9802 {
			t.Fatal("activity cursor drifted")
		}
		now = now.Add(30 * 24 * time.Hour)
		events, next, err = alice.MCPHistory(ctx, "")
		check(t, err)
		if len(events) != 0 || next != nil {
			t.Fatal("history visible after 30 days")
		}
		check(t, db.CleanupAPIKeys(ctx))
		assertCount(t, db.db, "SELECT count(*) FROM mcp_activity", 9936)
		assertCount(t, db.db, "SELECT count(*) FROM mcp_refresh", 0)
		assertCount(t, db.db, "SELECT count(*) FROM mcp_grants", 0)
	})
}

func TestMCPRejectedActivity(t *testing.T) {
	ctx := t.Context()
	db := mustOpen(t, ":memory:")
	owner := mcpOwner(t, db, "alice")
	tokens := connectMCP(t, owner, "app", PlansRead)
	scoped, grant := admitMCP(t, db, tokens.Access)
	for _, bad := range [][3]string{
		{"other", "list_plans", "success"}, {grant.ID, "private", "denied"},
		{grant.ID, "", "success"}, {grant.ID, "get_plan", "sensitive"},
	} {
		expect(t, scoped.RecordMCPUse(ctx, bad[0], bad[1], bad[2]), ErrActivityInvariant)
	}
	expect(t, owner.RecordMCPUse(ctx, grant.ID, "get_plan", "failed"), ErrActivityInvariant)
	_, _, err := owner.MCPHistory(ctx, "!")
	expect(t, err, ErrInvalid)
	assertCount(t, db.db, "SELECT count(*) FROM mcp_activity", 0)
	runSQL(t, db.db, `CREATE TRIGGER fail BEFORE UPDATE OF last_used_at ON mcp_grants BEGIN SELECT RAISE(ABORT,'blocked'); END`)
	expect(t, scoped.RecordMCPUse(ctx, grant.ID, "get_plan", "failed"), ErrActivityUnavailable)
	assertCount(t, db.db, "SELECT count(*) FROM mcp_activity", 0)
	assertCount(t, db.db, "SELECT count(*) FROM users WHERE mcp_seq<>0", 0)
	runSQL(t, db.db, "DROP TRIGGER fail")
	check(t, scoped.RecordMCPUse(ctx, grant.ID, "get_plan", "failed"))
	runSQL(t, db.db, "UPDATE users SET mcp_seq=9223372036854775807")
	expect(t, scoped.RecordMCPUse(ctx, grant.ID, "get_plan", "failed"), ErrActivityInvariant)

	// Never return arbitrary tool names or outcomes from a damaged database.
	runSQL(t, db.db, "PRAGMA ignore_check_constraints=ON; UPDATE mcp_activity SET tool='private'")
	_, _, err = owner.MCPHistory(ctx, "")
	expect(t, err, ErrActivityInvariant)
	runSQL(t, db.db, "UPDATE mcp_activity SET seq='bad'")
	if _, _, err = owner.MCPHistory(ctx, ""); err == nil {
		t.Fatal("invalid sequence accepted")
	}
	check(t, db.Close())
	if _, _, err = owner.MCPHistory(ctx, ""); err == nil {
		t.Fatal("closed database accepted")
	}
}

func TestMCPInvalidGrants(t *testing.T) {
	db := mustOpen(t, ":memory:")
	owner := mcpOwner(t, db, "alice")
	now := time.Now()
	ctx := t.Context()
	for _, mask := range []GrantSet{0, PlansDelete, PlansRead | PreferencesRead, 64} {
		_, err := owner.GrantMCP(ctx, "app", mask, now, now.Add(time.Hour), testResource, "")
		expect(t, err, ErrInvalid)
	}
	_, err := db.GrantMCP(ctx, "app", PlansRead, now, now.Add(time.Hour), testResource, "")
	expect(t, err, ErrInvalid)
	_, err = owner.GrantMCP(ctx, "app", PlansRead, now, now.Add(24*time.Hour+time.Millisecond), testResource, "")
	expect(t, err, ErrInvalid)
	_, err = owner.GrantMCP(ctx, "app", PlansRead, now.Add(-time.Hour), now, testResource, "")
	expect(t, err, ErrAccessRevoked)
	tokens := connectMCP(t, owner, "app", PlansRead)
	runSQL(t, db.db, "PRAGMA ignore_check_constraints=ON")
	for _, set := range []string{"grant_code=257", "grant_code=1.5", "grant_code=4", "grant_code=1,last_used_at=ends_at"} {
		runSQL(t, db.db, "UPDATE mcp_grants SET "+set)
		rejectMCP(t, db, tokens, "app")
	}
}

func TestMCPRollback(t *testing.T) {
	db := mustOpen(t, ":memory:")
	owner := mcpOwner(t, db, "alice")
	ctx := t.Context()
	first := connectMCP(t, owner, "app", PlansRead)
	expectedVersion, err := owner.MCPConsentVersion(ctx, "app")
	check(t, err)
	for _, stage := range []string{"DELETE ON mcp_grants", "INSERT ON mcp_consent_versions", "INSERT ON mcp_grants", "INSERT ON mcp_refresh", "UPDATE ON mcp_grants"} {
		runSQL(t, db.db, "CREATE TRIGGER fail BEFORE "+stage+" BEGIN SELECT RAISE(ABORT,'denied'); END")
		var tokens MCPTokens
		var err error
		if stage == "UPDATE ON mcp_grants" {
			tokens, err = db.RefreshMCP(ctx, "app", first.Refresh, testResource)
		} else {
			now := time.Now()
			tokens, err = owner.GrantMCP(ctx, "app", ProjectionsRun, now, now.Add(time.Hour), testResource, expectedVersion)
		}
		if err == nil || tokens != (MCPTokens{}) {
			t.Fatal("failed transaction issued credentials")
		}
		runSQL(t, db.db, "DROP TRIGGER fail")
		_, g := admitMCP(t, db, first.Access)
		if g.Grants != PlansRead {
			t.Fatal("previous grant changed")
		}
	}
	// Suspension of MCP and key credentials must commit or roll back together.
	_, rest := issueKey(t, owner, 3600)
	runSQL(t, db.db, "CREATE TRIGGER fail_mcp BEFORE DELETE ON mcp_grants BEGIN SELECT RAISE(ABORT,'blocked'); END")
	if db.SetSuspended(ctx, "test", "issuer", "alice", true) == nil {
		t.Fatal("partial suspension committed")
	}
	admitMCP(t, db, first.Access)
	admit(t, db, rest)
	runSQL(t, db.db, "DROP TABLE mcp_consent_versions")
	now := time.Now()
	if tokens, err := owner.GrantMCP(ctx, "app", PlansRead, now, now.Add(time.Hour), testResource, expectedVersion); err == nil || tokens != (MCPTokens{}) {
		t.Fatal("issued credentials without checking the consent version")
	}
}
