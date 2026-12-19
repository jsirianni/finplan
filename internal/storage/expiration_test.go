package storage

import (
	"errors"
	"testing"
	"time"
)

// The process performing the next lookup, a rotation or an operator command
// may have a slightly slower clock than the one that observed the deadline.
func TestObservedExpiration(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		ctx := t.Context()
		start := time.UnixMilli(1800000000123).UTC()
		at := func(s *Store, instant time.Time) *Store {
			return s.WithKeyClock(func() time.Time { return instant }).WithLimits(Limits{Plans: 2, Keys: 1})
		}
		login := func(s *Store, name string) *Store {
			owner, err := s.ForIdentity(ctx, "test", "issuer", name)
			check(t, err)
			return owner
		}
		for _, source := range []string{"lookup", "cleanup"} {
			t.Run(source, func(t *testing.T) {
				ctx := t.Context()
				db := open()
				key, secret := issueKey(t, login(at(db, start), source), 900)
				early := key.ExpiresAt.Add(-time.Millisecond)
				admit(t, at(db, early), secret)
				reject := func(s *Store) {
					t.Helper()
					scoped, grants, err := s.ForAPIKey(ctx, secret)
					expect(t, err, ErrAPIKeyNotFound)
					if scoped != nil || grants != 0 {
						t.Fatal("expired key granted access")
					}
				}
				if source == "lookup" {
					reject(at(db, key.ExpiresAt))
				} else {
					check(t, at(db, key.ExpiresAt).CleanupAPIKeys(ctx))
				}
				// The first observation must retire the verifier. A subsequent
				// lookup past the deadline must not mask a missed first write.
				var retired bool
				check(t, db.db.QueryRowContext(ctx, "SELECT verifier IS NULL FROM api_keys WHERE id=$1", key.ID).Scan(&retired))
				if !retired {
					t.Fatal("verifier still present at expiration")
				}
				check(t, db.Close())
				reopened := open()
				reject(at(reopened, key.ExpiresAt.Add(time.Millisecond)))
				slower := at(reopened, early)
				reject(slower)
				owner := login(slower, source)
				checkExpired := func(s *Store) {
					t.Helper()
					keys, err := s.APIKeys(ctx)
					check(t, err)
					if len(keys) != 1 || keys[0].ID != key.ID || keys[0].Status != "expired" || keys[0].ExpiresAt != key.ExpiresAt {
						t.Fatal("lost terminal metadata")
					}
					events, _, err := s.APIKeyActivityPage(ctx, "")
					check(t, err)
					if len(events) != 2 || events[0].Type != "expired" || events[0].KeyID != key.ID || events[0].At != key.ExpiresAt || events[1].Type != "issued" {
						t.Fatal("lost or changed expiration")
					}
				}
				checkExpired(owner)
				expect(t, owner.RevokeAPIKey(ctx, key.ID), ErrAPIKeyNotFound)
				check(t, slower.SetSuspended(ctx, "test", "issuer", source, true))
				later := at(reopened, key.ExpiresAt.Add(time.Millisecond))
				check(t, later.SetSuspended(ctx, "test", "issuer", source, false))
				checkExpired(login(later, source))
				reject(slower)
				issueKey(t, login(slower, source), 900)
				check(t, reopened.Close())
			})
		}
	})
}

func TestFailedExpiryRetirement(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		ctx := t.Context()
		db := open()
		key, secret := issueKey(t, db, 900)
		// Force the conditional erasure to fail on both database engines.
		runSQL(t, db.db, "ALTER TABLE api_keys ADD COLUMN block_retirement INTEGER CHECK (verifier IS NOT NULL)")
		expired := db.WithKeyClock(func() time.Time { return key.ExpiresAt })
		_, _, err := expired.ForAPIKey(ctx, "unknown")
		if !errors.Is(err, ErrAPIKeyNotFound) {
			t.Fatal("unexpected lookup error for unknown key")
		}
		scoped, grants, err := expired.ForAPIKey(ctx, secret)
		expect(t, err, ErrKeyRetirement)
		expect(t, err, ErrAPIKeyNotFound)
		if scoped != nil || grants != 0 {
			t.Fatal("failed retirement granted access")
		}
		assertCount(t, db.db, "SELECT count(*) FROM api_keys WHERE verifier IS NOT NULL", 1)
	})
}

func TestDamagedPublicKeyID(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		db := open()
		_, secret := issueKey(t, db, 900)
		runSQL(t, db.db, "UPDATE api_keys SET id='bad!'")
		ctx := t.Context()
		scoped, grants, err := db.ForAPIKey(ctx, secret)
		expect(t, err, ErrAPIKeyNotFound)
		keys, err := db.APIKeys(ctx)
		expect(t, err, ErrActivityInvariant)
		events, cursor, err := db.APIKeyActivityPage(ctx, "")
		expect(t, err, ErrActivityInvariant)
		if scoped != nil || grants != 0 || len(keys) != 0 || len(events) != 0 || cursor != nil {
			t.Fatal("damaged ID exposed")
		}
	})
}
