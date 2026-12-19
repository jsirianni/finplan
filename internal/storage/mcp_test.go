package storage

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

const testResource = "https://plans.example.test/mcp"

func mcpOwner(t *testing.T, db *Store, subject string) *Store {
	t.Helper()
	return mcpOwnerContext(t.Context(), t, db, subject)
}

func mcpOwnerContext(ctx context.Context, t *testing.T, db *Store, subject string) *Store {
	t.Helper()
	owner, err := db.ForIdentity(ctx, "test", "issuer", subject)
	check(t, err)
	return owner
}

func connectMCP(t *testing.T, owner *Store, client string, scopes GrantSet) MCPTokens {
	t.Helper()
	return connectMCPContext(t.Context(), t, owner, client, scopes)
}

func connectMCPContext(ctx context.Context, t *testing.T, owner *Store, client string, scopes GrantSet) MCPTokens {
	t.Helper()
	now := time.UnixMilli(owner.millis())
	expectedVersion, err := owner.MCPConsentVersion(ctx, client)
	check(t, err)
	tokens, err := owner.GrantMCP(ctx, client, scopes, now, now.Add(time.Hour), testResource, expectedVersion)
	check(t, err)
	if tokens.Access == "" || tokens.Refresh == "" || tokens.Access == tokens.Refresh || tokens.Grants != scopes {
		t.Fatal("missing or incorrect tokens")
	}
	return tokens
}

func admitMCP(t *testing.T, db *Store, access string) (*Store, MCPGrant) {
	t.Helper()
	owner, g, err := db.AuthenticateMCP(t.Context(), access, testResource)
	check(t, err)
	if owner.mcpID == "" || g.ID != owner.mcpID || owner.keyID != "" || g.Grants == 0 {
		t.Fatal("missing or mixed credential metadata")
	}
	return owner, g
}

func rejectMCP(t *testing.T, db *Store, tokens MCPTokens, client string) {
	t.Helper()
	rejectMCPContext(t.Context(), t, db, tokens, client)
}

func rejectMCPContext(ctx context.Context, t *testing.T, db *Store, tokens MCPTokens, client string) {
	t.Helper()
	s, _, err := db.AuthenticateMCP(ctx, tokens.Access, testResource)
	expect(t, err, ErrAccessRevoked)
	refreshed, err := db.RefreshMCP(ctx, client, tokens.Refresh, testResource)
	expect(t, err, ErrAccessRevoked)
	if s != nil || refreshed != (MCPTokens{}) {
		t.Fatal("invalid credential authorized")
	}
}

func TestMCPConnections(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		ctx := t.Context()
		now := time.UnixMilli(1800000000123)
		clock := func() time.Time { return now }
		db := open().WithKeyClock(clock).WithLimits(Limits{Keys: 1, Plans: 2})
		alice, bob := mcpOwner(t, db, "alice"), mcpOwner(t, db, "bob")
		_, rest := issueKey(t, alice, 3600)
		before := prefs(t, alice)
		first := connectMCP(t, alice, "app", PlansRead|ProjectionsRun)
		second := connectMCP(t, alice, "other", PlansRead)
		foreign := connectMCP(t, bob, "app", ProjectionsRun)
		early, grant := admitMCP(t, db, first.Access)
		if early.owner != alice.owner || grant.Client != "app" || grant.Grants != 3 || grant.LastUsedAt != nil ||
			!grant.CreatedAt.Equal(now) || !grant.ExpiresAt.Equal(now.Add(time.Hour)) || !first.Expires.Equal(now.Add(15*time.Minute)) {
			t.Fatal("wrong owner, permission or grant lifetime")
		}
		_, err := early.Get(ctx, prefs(t, bob).Selected)
		expect(t, err, ErrNotFound)
		expect(t, bob.DisconnectMCP(ctx, grant.ID), ErrNotFound)
		expect(t, alice.DisconnectMCP(ctx, "unknown"), ErrNotFound)
		for _, token := range []string{rest, first.Refresh, "", "invalid"} {
			_, _, err = db.AuthenticateMCP(ctx, token, testResource)
			expect(t, err, ErrAccessRevoked)
		}
		for _, token := range []string{first.Access, first.Refresh} {
			_, _, err = db.ForAPIKey(ctx, token)
			expect(t, err, ErrAPIKeyNotFound)
		}
		_, _, err = db.AuthenticateMCP(ctx, first.Access, testResource+"/other")
		expect(t, err, ErrAccessRevoked)
		for _, tc := range [][3]string{
			{"other", first.Refresh, testResource}, {"app", first.Refresh, "https://elsewhere.example.test/mcp"},
			{"app", first.Access, testResource}, {"app", rest, testResource},
		} {
			_, err = db.RefreshMCP(ctx, tc[0], tc[1], tc[2])
			expect(t, err, ErrAccessRevoked)
		}
		assertCount(t, db.db, "SELECT count(*) FROM mcp_grants WHERE length(access_verifier)=64", 3)
		assertCount(t, db.db, "SELECT count(*) FROM mcp_refresh WHERE length(verifier)=64", 3)
		now = now.Add(time.Second)
		later, _ := admitMCP(t, db, first.Access)
		check(t, later.RecordMCPUse(ctx, grant.ID, "get_plan", "failed"))
		check(t, early.RecordMCPUse(ctx, grant.ID, "list_plans", "success"))
		check(t, db.Close())

		db = open().WithKeyClock(clock)
		alice = mcpOwner(t, db, "alice")
		grants, err := alice.MCPGrants(ctx)
		check(t, err)
		if len(grants) != 2 {
			t.Fatal("connections missing or crossed owners")
		}
		_, active := admitMCP(t, db, first.Access)
		if active.ID != grant.ID || active.LastUsedAt == nil || !active.LastUsedAt.Equal(now) {
			t.Fatal("last use or connection lost on restart")
		}

		newer := connectMCP(t, alice, "app", PlansRead)
		rejectMCP(t, db, first, "app")
		reconnected, replacement := admitMCP(t, db, newer.Access)
		if replacement.ID == grant.ID || replacement.Grants != PlansRead {
			t.Fatal("reconnection retained old permissions or identity")
		}
		check(t, reconnected.RecordMCPUse(ctx, replacement.ID, "", "denied"))
		check(t, alice.DisconnectMCP(ctx, replacement.ID))
		rejectMCP(t, db, newer, "app")
		expect(t, alice.DisconnectMCP(ctx, replacement.ID), ErrNotFound)
		admitMCP(t, db, second.Access)
		check(t, db.SetSuspended(ctx, "test", "issuer", "alice", true))
		rejectMCP(t, db, second, "other")
		check(t, db.SetSuspended(ctx, "test", "issuer", "alice", false))
		expect(t, alice.DisconnectMCP(ctx, grant.ID), ErrAccessRevoked)
		_, err = alice.GrantMCP(ctx, "app", PlansRead, now, now.Add(time.Hour), testResource, "")
		expect(t, err, ErrAccessRevoked)
		check(t, db.Close())
		db = open().WithKeyClock(clock)
		rejectMCP(t, db, second, "other")
		admitMCP(t, db, foreign.Access)
		restored := mcpOwner(t, db, "alice")
		if prefs(t, restored) != before {
			t.Fatal("preferences changed")
		}
		connectMCP(t, restored, "app", PlansRead)
		history, next, err := restored.MCPHistory(ctx, "")
		check(t, err)
		if len(history) != 3 || next != nil || history[0].ID != replacement.ID || history[1].ID != grant.ID ||
			history[1].Outcome != "failed" || history[2].Tool != "list_plans" {
			t.Fatal("history lost or misattributed")
		}
	})
}

func TestMCPExpirationAndRotation(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		ctx := t.Context()
		start := time.UnixMilli(1800000000123)
		now := start
		db := open().WithKeyClock(func() time.Time { return now })
		alice := mcpOwner(t, db, "alice")
		for _, seconds := range []int{900, 3600, 86400, 604800, 2592000, 7776000} {
			end := start.Add(time.Duration(seconds) * time.Second)
			now = start.Add(time.Minute)
			version, err := alice.MCPConsentVersion(ctx, "app")
			check(t, err)
			tokens, err := alice.GrantMCP(ctx, "app", PlansRead, start, end, testResource, version)
			check(t, err)
			if tokens.Expires.UnixMilli() != min(now.Add(15*time.Minute).UnixMilli(), end.UnixMilli()) {
				t.Fatal("lifetime did not start at approval")
			}
			now = start
			rejectMCP(t, db, tokens, "app")
			now = tokens.Expires.Add(-time.Millisecond)
			admitMCP(t, db, tokens.Access)
			now = tokens.Expires
			_, _, err = db.AuthenticateMCP(ctx, tokens.Access, testResource)
			expect(t, err, ErrAccessRevoked)
			now = now.Add(-time.Millisecond)
			_, _, err = db.AuthenticateMCP(ctx, tokens.Access, testResource)
			expect(t, err, ErrAccessRevoked)
			if seconds != 900 {
				now = end.Add(-time.Millisecond)
				tokens, err = db.RefreshMCP(ctx, "app", tokens.Refresh, testResource)
				check(t, err)
				if tokens.Grants != PlansRead || !tokens.Expires.Equal(end) {
					t.Fatal("renewal changed scope or outlived grant")
				}
				admitMCP(t, db, tokens.Access)
			}
			now = end
			rejectMCP(t, db, tokens, "app")
			grants, err := alice.MCPGrants(ctx)
			check(t, err)
			if len(grants) != 0 {
				t.Fatal("expired grant visible")
			}
		}
		now = start
		first := connectMCP(t, alice, "app", PlansRead)
		current := first
		for range 3 {
			next, err := db.RefreshMCP(ctx, "app", current.Refresh, testResource)
			check(t, err)
			_, _, err = db.AuthenticateMCP(ctx, current.Access, testResource)
			expect(t, err, ErrAccessRevoked)
			admitMCP(t, db, next.Access)
			current = next
		}
		_, err := db.RefreshMCP(ctx, "app", first.Refresh, testResource)
		expect(t, err, ErrAccessRevoked)
		rejectMCP(t, db, current, "app")
		assertCount(t, db.db, "SELECT count(*) FROM mcp_refresh", 0)

		limited := connectMCP(t, alice, "app", PlansRead)
		runSQL(t, db.db, "UPDATE mcp_grants SET generation=32768; UPDATE mcp_refresh SET generation=32768")
		_, err = db.RefreshMCP(ctx, "app", limited.Refresh, testResource)
		expect(t, err, ErrAccessRevoked)
		rejectMCP(t, db, limited, "app")
	})
}

func TestMCPRegistrations(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		ctx := t.Context()
		db := open()
		alice := mcpOwner(t, db, "alice")
		current := connectMCP(t, alice, "app", PlansRead)
		other := connectMCP(t, alice, "other", PlansRead)
		expect(t, db.ReconcileMCP(ctx, nil, testResource), ErrInvalid)
		expect(t, db.ReconcileMCP(ctx, []string{"bad name"}, testResource), ErrInvalid)
		check(t, db.ReconcileMCP(ctx, []string{"app", "third"}, testResource))
		assertCount(t, db.db, "SELECT count(*) FROM mcp_consent_versions", 1)
		admitMCP(t, db, current.Access)
		check(t, db.ReconcileMCP(ctx, []string{"app", "other"}, testResource))
		rejectMCP(t, db, other, "other")
		check(t, db.ReconcileMCP(ctx, []string{"app"}, "https://new.example.test/mcp"))
		assertCount(t, db.db, "SELECT count(*) FROM mcp_consent_versions", 0)
		rejectMCP(t, db, current, "app")
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		expect(t, db.ReconcileMCP(canceled, []string{"app"}, testResource), context.Canceled)
	})
}

func TestSameOwner(t *testing.T) {
	db := mustOpen(t, ":memory:")
	alice := mcpOwner(t, db, "alice")
	again := mcpOwner(t, db, "alice")
	bob := mcpOwner(t, db, "bob")
	if !alice.SameOwner(again) || !again.SameOwner(alice) || alice.SameOwner(bob) {
		t.Fatal("session owner comparison failed")
	}
	var absent *Store
	if alice.SameOwner(absent) || absent.SameOwner(alice) || db.unscoped().SameOwner(db.unscoped()) {
		t.Fatal("matched unbound sessions")
	}
	// Both local handles have the same owner ID, but distinct databases.
	if db.SameOwner(mustOpen(t, ":memory:")) {
		t.Fatal("matched sessions across databases")
	}
}

func TestMCPPendingExchange(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		ctx := t.Context()
		now := time.UnixMilli(1800000000123)
		db := open().WithKeyClock(func() time.Time { return now })
		alice, bob := mcpOwner(t, db, "alice"), mcpOwner(t, db, "bob")
		deny := func(expected string) {
			t.Helper()
			tokens, err := alice.GrantMCP(ctx, "app", ProjectionsRun, now, now.Add(time.Hour), testResource, expected)
			expect(t, err, ErrAccessRevoked)
			if tokens != (MCPTokens{}) {
				t.Fatal("stale approval disclosed tokens")
			}
		}
		// A has consumed its code but has not inserted its grant. B sees
		// the same state even on another pool. Neither version may be
		// redeemed after A commits and the owner disconnects.
		versionA, err := alice.MCPConsentVersion(ctx, "app")
		check(t, err)
		other := mcpOwner(t, open().WithKeyClock(func() time.Time { return now }), "alice")
		versionB, err := other.MCPConsentVersion(ctx, "app")
		check(t, err)
		if versionA != versionB {
			t.Fatal("simultaneous approvals saw different initial states")
		}
		a, err := alice.GrantMCP(ctx, "app", PlansRead, now, now.Add(time.Hour), testResource, versionA)
		check(t, err)
		_, issued := admitMCP(t, db, a.Access)
		check(t, other.DisconnectMCP(ctx, issued.ID))
		deny(versionB)
		rejectMCP(t, db, a, "app")
		assertCount(t, db.db, "SELECT count(*) FROM mcp_grants", 0)
		inactive, err := alice.MCPConsentVersion(ctx, "app")
		check(t, err)
		if inactive == versionB || inactive == issued.ID {
			t.Fatal("disconnect reused a previous consent version")
		}

		first := connectMCP(t, alice, "app", PlansRead)
		id, err := alice.MCPConsentVersion(ctx, "app")
		check(t, err)
		foreignID, err := bob.MCPConsentVersion(ctx, "app")
		check(t, err)
		if id == "" || foreignID != "" {
			t.Fatal("connection lookup crossed owners")
		}
		deny("")
		admitMCP(t, db, first.Access)
		second := connectMCP(t, alice, "app", PlansRead)
		deny(id)
		_, current := admitMCP(t, db, second.Access)
		check(t, alice.DisconnectMCP(ctx, current.ID))
		deny(current.ID)
		deny(inactive)

		// A consent that saw a live grant cannot renew it after the
		// deadline. Fresh approval works before physical cleanup.
		connectMCP(t, alice, "app", PlansRead)
		id, err = alice.MCPConsentVersion(ctx, "app")
		check(t, err)
		now = now.Add(time.Hour)
		deny(id)
		expired, err := alice.MCPConsentVersion(ctx, "app")
		check(t, err)
		if expired == id || expired == inactive {
			t.Fatal("expired connection reused a prior consent version")
		}
		connectMCP(t, alice, "app", PlansRead)
	})
}

func TestMCPConcurrentRefresh(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		db, other := open(), open()
		alice := mcpOwner(t, db, "alice")
		before := load(t, alice, prefs(t, alice).Selected)
		first := connectMCP(t, alice, "app", PlansRead)
		type result struct {
			tokens MCPTokens
			err    error
		}
		start := make(chan struct{})
		done := make(chan result, 2)
		for _, pool := range []*Store{db, other} {
			go func() {
				<-start
				tokens, err := pool.RefreshMCP(ctx, "app", first.Refresh, testResource)
				done <- result{tokens, err}
			}()
		}
		close(start)
		a, b := <-done, <-done
		if a.err != nil {
			a, b = b, a
		}
		if a.err != nil || !errors.Is(b.err, ErrAccessRevoked) || b.tokens != (MCPTokens{}) {
			t.Fatal("refresh was not single use")
		}
		rejectMCP(t, db, a.tokens, "app")
		if !reflect.DeepEqual(before, load(t, alice, before.ID)) {
			t.Fatal("plan changed")
		}
	})
}
