package storage

import (
	"context"
	"database/sql"
	"errors"
	"runtime"
	"testing"
	"time"
)

func TestConcurrentIssueAndSuspend(t *testing.T) {
	for _, ordering := range []string{"issue first", "suspend first"} {
		t.Run(ordering, func(t *testing.T) {
			withDatabases(t, func(t *testing.T, open func() *Store) {
				testIssueAndSuspend(t, open, ordering == "issue first")
			})
		})
	}
}

func testIssueAndSuspend(t *testing.T, open func() *Store, issueFirst bool) {
	issuer, admin := open(), open()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	alice, err := issuer.ForIdentity(ctx, "test", "issuer", "alice")
	check(t, err)
	bob, err := issuer.ForIdentity(ctx, "test", "issuer", "bob")
	check(t, err)
	plan, err := alice.Create(ctx, "Saved work")
	check(t, err)
	settings := Preferences{Selected: plan.ID, Theme: "dark", Real: true}
	check(t, alice.SetPreferences(ctx, settings))
	authorize := func() error { return nil }
	issue := func(owner *Store) string {
		t.Helper()
		_, secret, err := owner.CreateAPIKey(ctx, "Integration", authorize)
		if err != nil || secret == "" {
			t.Fatal("expected a successful issuance")
		}
		return secret
	}
	old := []string{issue(alice), issue(alice)}
	other := issue(bob)

	// Start the competitor while the first transaction owns the write
	// lock. Each pool is otherwise idle, so the first writer can wait
	// for checkout on the other pool before allowing its own commit.
	done := make(chan error, 1)
	overlap := func(pool *Store, write func() error) error {
		go func() { done <- write() }()
		for pool.db.Stats().InUse == 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-done:
				return errors.New("competing write returned before first commit")
			default:
				runtime.Gosched()
			}
		}
		return nil
	}
	wait := func() error {
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if issueFirst {
		_, secret, err := alice.CreateAPIKey(ctx, "Concurrent", func() error {
			return overlap(admin, func() error {
				return admin.SetSuspended(ctx, "test", "issuer", "alice", true)
			})
		})
		check(t, err)
		if secret == "" {
			t.Fatal("first commit returned no key")
		}
		old = append(old, secret)
		check(t, wait())
	} else {
		check(t, admin.transact(ctx, nil, func(tx *sql.Tx) error {
			if err := setSuspended(ctx, tx, "test", "issuer", "alice", true); err != nil {
				return err
			}
			return overlap(issuer, func() error {
				_, secret, err := alice.CreateAPIKey(ctx, "Concurrent", authorize)
				if secret != "" {
					return errors.New("stale issuer received a secret")
				}
				return err
			})
		}))
		expect(t, wait(), ErrAccessRevoked)
	}

	checkRevoked := func() {
		t.Helper()
		expect(t, alice.CheckAccess(ctx), ErrAccessRevoked)
		for _, secret := range old {
			_, err := admin.ForAPIKey(ctx, secret)
			expect(t, err, ErrAPIKeyNotFound)
		}
		keys, err := alice.APIKeys(ctx)
		check(t, err)
		if len(keys) != 0 {
			t.Fatal("suspension retained active keys")
		}
		unaffected, err := admin.ForAPIKey(ctx, other)
		check(t, err)
		if unaffected.owner != bob.owner {
			t.Fatal("wrong owner for unaffected key")
		}
	}
	checkRevoked()
	check(t, admin.SetSuspended(ctx, "test", "issuer", "alice", false))
	check(t, admin.Close())
	admin = open()
	checkRevoked()
	_, secret, err := alice.CreateAPIKey(ctx, "Stale", authorize)
	expect(t, err, ErrAccessRevoked)
	if secret != "" {
		t.Fatal("stale owner issued a key after re-enabling")
	}
	fresh, err := admin.ForIdentity(ctx, "test", "issuer", "alice")
	check(t, err)
	replacement, err := issuer.ForAPIKey(ctx, issue(fresh))
	check(t, err)
	if replacement.owner != alice.owner || prefs(t, replacement) != settings {
		t.Fatal("wrong owner or lost settings after fresh login")
	}
	expectPlan(t, replacement, plan)
}
