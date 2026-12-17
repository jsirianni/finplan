package storage

import (
	"context"
	"testing"
	"time"
)

func TestConcurrentFirstLogin(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		pools := []*Store{open(), open()}
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		login := func(db *Store) (*Store, error) {
			return db.ForIdentity(ctx, "test", "issuer", "new-user")
		}

		type result struct {
			owner *Store
			err   error
		}
		ready, start := make(chan struct{}, 2), make(chan struct{})
		results := make(chan result, 2)
		for _, db := range pools {
			go func() {
				ready <- struct{}{}
				select {
				case <-ctx.Done():
					return
				case <-start:
				}
				owner, err := login(db)
				results <- result{owner, err}
			}()
		}
		for range pools {
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-ready:
			}
		}
		close(start)
		claim := func() *Store {
			t.Helper()
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
				return nil
			case r := <-results:
				check(t, r.err)
				return r.owner
			}
		}
		first, second := claim(), claim()
		if first.owner == "" || first.owner == "local" || first.owner != second.owner {
			t.Fatal("first claims did not return the same external owner")
		}
		checkCounts := func(s *Store) {
			t.Helper()
			var users, preferences, plans int
			check(t, s.db.QueryRowContext(ctx, `SELECT
				(SELECT count(*) FROM users WHERE provider='test' AND issuer='issuer' AND subject='new-user'),
				(SELECT count(*) FROM preferences WHERE owner_id=$1),
				(SELECT count(*) FROM plans WHERE owner_id=$1)`, s.owner).Scan(&users, &preferences, &plans))
			if users != 1 || preferences != 1 || plans != 1 {
				t.Fatalf("users %d, preferences %d, plans %d, want one of each", users, preferences, plans)
			}
		}
		checkCounts(first)
		initial := prefs(t, first)
		if initial.Selected == "" || initial.Theme != "light" || initial.Real || prefs(t, second) != initial {
			t.Fatal("inconsistent initial preferences")
		}
		base := load(t, first, initial.Selected)
		if base.Name != "Baseline" || base.Revision != 1 {
			t.Fatal("missing initial Baseline")
		}
		expectPlan(t, second, base)

		saved, err := first.Save(ctx, household(base))
		check(t, err)
		settings := Preferences{Selected: saved.ID, Theme: "dark", Real: true}
		check(t, first.SetPreferences(ctx, settings))
		expectPlan(t, second, saved)
		for _, db := range pools {
			check(t, db.Close())
		}

		again, err := login(open())
		check(t, err)
		if again.owner != second.owner || prefs(t, again) != settings {
			t.Fatal("login after reopening reset the owner or preferences")
		}
		expectPlan(t, again, saved)
		checkCounts(again)
	})
}
