package storage

import (
	"errors"
	"slices"
	"testing"
)

// Both writers use independent connection pools. A process-local mutex or
// SQLite's one-connection pool alone cannot enforce the last available slot.
func raceForSlot(t *testing.T, limit error, first, second func() (string, error)) string {
	t.Helper()
	type result struct {
		value string
		err   error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	for _, write := range []func() (string, error){first, second} {
		go func() {
			<-start
			v, err := write()
			results <- result{v, err}
		}()
	}
	close(start)
	winner, loser := <-results, <-results
	if winner.err != nil {
		winner, loser = loser, winner
	}
	check(t, winner.err)
	expect(t, loser.err, limit)
	if winner.value == "" || (errors.Is(limit, ErrKeyLimit) && loser.value != "") {
		t.Fatal("missing successful result or disclosed rejected key")
	}
	return winner.value
}

func TestConcurrentOwnerLimits(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		ctx := t.Context()
		limits := Limits{Plans: 2, Keys: 1}
		db, other := open().WithLimits(limits), open().WithLimits(limits)
		alice, err := db.ForIdentity(ctx, "test", "issuer", "alice")
		check(t, err)
		again, err := other.ForIdentity(ctx, "test", "issuer", "alice")
		check(t, err)
		authorize := func() error { return nil }
		issue := func(owner *Store) func() (string, error) {
			return func() (string, error) {
				_, secret, err := owner.CreateAPIKey(ctx, "Integration", PlansRead|PlansWrite|PreferencesWrite, 3600, authorize)
				return secret, err
			}
		}
		secret := raceForSlot(t, ErrKeyLimit, issue(alice), issue(again))
		bearer, _, err := other.ForAPIKey(ctx, secret)
		check(t, err)
		baseline := prefs(t, alice).Selected
		winner := raceForSlot(t, ErrPlanLimit, func() (string, error) {
			p, err := alice.Create(ctx, "New")
			return p.ID, err
		}, func() (string, error) {
			p, err := bearer.Duplicate(ctx, baseline, "Copy")
			return p.ID, err
		})
		settings := prefs(t, alice)
		plans, err := alice.List(ctx)
		check(t, err)
		keys, err := alice.APIKeys(ctx)
		check(t, err)
		if settings.Selected != winner || len(plans) != 2 || len(keys) != 1 {
			t.Fatal("wrong selection or owner counts after concurrent writes")
		}

		_, err = bearer.Create(ctx, "Over limit")
		expect(t, err, ErrPlanLimit)
		_, err = alice.Duplicate(ctx, baseline, "Over limit")
		expect(t, err, ErrPlanLimit)
		_, err = issue(again)()
		expect(t, err, ErrKeyLimit)
		bob, err := db.ForIdentity(ctx, "test", "issuer", "bob")
		check(t, err)
		_, err = bob.Create(ctx, "Independent")
		check(t, err)
		_, err = issue(bob)()
		check(t, err)
		gotPlans, err := again.List(ctx)
		check(t, err)
		gotKeys, err := again.APIKeys(ctx)
		check(t, err)
		if settings != prefs(t, again) || !slices.Equal(plans, gotPlans) || !slices.Equal(keys, gotKeys) {
			t.Fatal("rejected writes or another owner changed Alice's data")
		}
	})
}

func TestLoweredOwnerLimits(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		ctx := t.Context()
		db := open()
		owner, err := db.WithLimits(Limits{Plans: 3, Keys: 2}).ForIdentity(ctx, "test", "issuer", "alice")
		check(t, err)
		authorize := func() error { return nil }
		for range 2 {
			_, err = owner.Create(ctx, "Existing")
			check(t, err)
			_, _, err = owner.CreateAPIKey(ctx, "Existing", PlansRead, 3600, authorize)
			check(t, err)
		}
		owner, err = db.WithLimits(Limits{Plans: 2, Keys: 1}).ForIdentity(ctx, "test", "issuer", "alice")
		check(t, err)
		plans, err := owner.List(ctx)
		check(t, err)
		keys, err := owner.APIKeys(ctx)
		check(t, err)
		if len(plans) != 3 || len(keys) != 2 {
			t.Fatal("lowered limits hid existing resources")
		}
		for i := range 2 {
			_, err = owner.Create(ctx, "Blocked")
			expect(t, err, ErrPlanLimit)
			_, _, err = owner.CreateAPIKey(ctx, "Blocked", PlansRead, 3600, authorize)
			expect(t, err, ErrKeyLimit)
			check(t, owner.Delete(ctx, plans[i].ID))
			check(t, owner.RevokeAPIKey(ctx, keys[i].ID))
		}
		_, err = owner.Create(ctx, "Available again")
		check(t, err)
		_, _, err = owner.CreateAPIKey(ctx, "Available again", PlansRead, 3600, authorize)
		check(t, err)
	})
}

func TestUnavailablePlanQuota(t *testing.T) {
	db := mustOpen(t, ":memory:")
	alice, err := db.ForIdentity(t.Context(), "test", "issuer", "alice")
	check(t, err)
	before := prefs(t, alice)
	runSQL(t, db.db, "ALTER TABLE plans RENAME TO unavailable")
	if _, err := alice.Create(t.Context(), "Blocked"); err == nil || errors.Is(err, ErrPlanLimit) {
		t.Fatal("missing plan quota query failure")
	}
	if prefs(t, alice) != before {
		t.Fatal("changed selection on quota failure")
	}
}
