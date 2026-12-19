package storage

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"

	"finplan/internal/testutil"
)

func TestAPIKeyPersistence(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		ctx := t.Context()
		db := open()
		owner, err := db.ForIdentity(ctx, "test", "issuer", "subject")
		check(t, err)
		plan, err := owner.Save(ctx, household(load(t, owner, prefs(t, owner).Selected)))
		check(t, err)
		settings := prefs(t, owner)

		check(t, db.Close())
		db = open()
		owner, err = db.ForIdentity(ctx, "test", "issuer", "subject")
		check(t, err)
		expectPlan(t, owner, plan)
		if prefs(t, owner) != settings {
			t.Fatal("lost preferences on restart")
		}
		meta, secret, err := owner.CreateAPIKey(ctx, "  Example  ", PlansRead, 3600, func() error { return nil })
		check(t, err)
		if meta.Name != "Example" || meta.CreatedAt.IsZero() || !strings.HasPrefix(secret, strings.TrimSuffix(meta.Masked, "…")) {
			t.Fatal("invalid metadata")
		}
		var digest string
		check(t, db.db.QueryRowContext(t.Context(), "SELECT verifier FROM api_keys WHERE id=$1", meta.ID).Scan(&digest))
		if digest != fmt.Sprintf("%x", sha256.Sum256([]byte(secret))) {
			t.Fatal("unexpected verifier")
		}
		for _, invalid := range []string{digest, meta.ID, meta.Masked, secret + "x"} {
			_, _, err := db.ForAPIKey(ctx, invalid)
			expect(t, err, ErrAPIKeyNotFound)
		}
		check(t, db.Close())
		db = open()
		scoped, grants, err := db.ForAPIKey(ctx, secret)
		if grants != PlansRead || meta.Grants != grants || meta.InvalidPermissions {
			t.Fatal("lost grants on restart")
		}
		check(t, err)
		expectPlan(t, scoped, plan)
		owner, err = db.ForIdentity(ctx, "test", "issuer", "subject")
		check(t, err)
		keys, err := owner.APIKeys(ctx)
		check(t, err)
		if len(keys) != 1 || keys[0] != meta {
			t.Fatal("key metadata changed during restart")
		}
		expect(t, db.RevokeAPIKey(ctx, meta.ID), ErrAPIKeyNotFound)
		check(t, owner.RevokeAPIKey(ctx, meta.ID))
		_, _, err = db.ForAPIKey(ctx, secret)
		expect(t, err, ErrAPIKeyNotFound)
	})
}

func TestAPIKeyFailure(t *testing.T) {
	db := mustOpen(t, ":memory:")
	ctx := t.Context()
	_, _, err := db.CreateAPIKey(ctx, "  ", PlansRead, 3600, func() error { return nil })
	expect(t, err, ErrInvalid)
	runSQL(t, db.db, "PRAGMA ignore_check_constraints=ON; INSERT INTO api_keys (id,owner_id,name,created_at,verifier,grant_code,ends_at,end_kind) VALUES ('id','local','name','bad time','digest',1,900000,'expiry')")
	if keys, err := db.APIKeys(ctx); err != nil || keys[0].Status != "invalid" {
		t.Fatal("expected invalid metadata")
	}
	check(t, db.Close())
	if _, err := db.APIKeys(ctx); err == nil {
		t.Fatal("expected query error")
	}
	if _, secret, err := db.CreateAPIKey(ctx, "Example", PlansRead, 3600, func() error { return nil }); err == nil || secret != "" {
		t.Fatal("issued a key on failed insert")
	}
	if _, _, err := db.ForAPIKey(ctx, "invalid"); err == nil {
		t.Fatal("expected lookup failure")
	}
}

func TestRejectKeyBeforeCommit(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, db)
	_, secret, err := db.CreateAPIKey(t.Context(), "Pending", PlansRead, 3600, func() error { return ErrInvalid })
	if !errors.Is(err, ErrInvalid) || secret != "" {
		t.Fatal("issued a rejected key")
	}
	if keys, err := db.APIKeys(t.Context()); err != nil || len(keys) != 0 {
		t.Fatal(keys, err)
	}
}

func TestGrantMasks(t *testing.T) {
	if PlansRead != 1 || ProjectionsRun != 2 || PlansWrite != 4 || PlansDelete != 8 || PreferencesRead != 16 || PreferencesWrite != 32 {
		t.Fatal("persisted permission meanings changed")
	}
	for _, raw := range []any{nil, "3", []byte("3"), 3.0, 3.5, int64(-1), int64(0), int64(64), int64(259)} {
		if grants, ok := decodeGrants(raw); ok || grants != 0 {
			t.Fatalf("accepted %v", raw)
		}
	}
	withDatabases(t, func(t *testing.T, open func() *Store) {
		db := open()
		ctx := t.Context()
		authorize := func() error { return nil }
		for mask := 1; mask <= 63; mask++ {
			key, secret, err := db.CreateAPIKey(ctx, "Mask", GrantSet(mask), 3600, authorize)
			check(t, err)
			var raw int64
			check(t, db.db.QueryRowContext(ctx, "SELECT grant_code FROM api_keys WHERE id=$1", key.ID).Scan(&raw))
			_, grants, err := db.ForAPIKey(ctx, secret)
			check(t, err)
			if raw != int64(mask) || int(grants) != mask {
				t.Fatalf("mask %d changed", mask)
			}
		}
		for _, invalid := range []GrantSet{0, 64, 128, 255} {
			_, secret, err := db.CreateAPIKey(ctx, "Bad", invalid, 3600, authorize)
			expect(t, err, ErrInvalid)
			if secret != "" {
				t.Fatal("issued invalid key")
			}
		}
		assertCount(t, db.db, "SELECT count(*) FROM api_keys", 63)
	})
}

func TestAPIKeyTransactionFailures(t *testing.T) {
	db := mustOpen(t, ":memory:")
	owner, err := db.ForIdentity(t.Context(), "fixture", "issuer", "alice")
	check(t, err)
	for _, statement := range []string{
		"CREATE TRIGGER block_key BEFORE INSERT ON api_keys BEGIN SELECT RAISE(ABORT,'blocked'); END",
		"ALTER TABLE api_keys RENAME TO unavailable",
	} {
		runSQL(t, db.db, statement)
		_, secret, err := owner.CreateAPIKey(t.Context(), "Failed", PlansRead, 3600, func() error { t.Fatal("unexpected commit"); return nil })
		if err == nil || secret != "" {
			t.Fatal("issued a key on database error")
		}
	}
	assertCount(t, db.db, "SELECT count(*) FROM unavailable", 0)
}

func TestAPIKeyInvalidStoredGrants(t *testing.T) {
	db := mustOpen(t, ":memory:")
	ctx := t.Context()
	key, secret, err := db.CreateAPIKey(ctx, "Bad", PlansRead, 3600, func() error { return nil })
	check(t, err)
	// SQLite can return values with a different storage class even for a
	// SMALLINT column. Exercise actual driver values and out-of-range masks.
	if _, err := db.db.ExecContext(ctx, "UPDATE api_keys SET grant_code=3.5 WHERE id=$1", key.ID); err == nil {
		t.Fatal("fractional mask accepted")
	}
	for _, bad := range []any{3.5, "broken", []byte("3"), int64(-1), int64(0), int64(64), int64(259)} {
		runSQL(t, db.db, "PRAGMA ignore_check_constraints=ON")
		_, err = db.db.ExecContext(ctx, "UPDATE api_keys SET grant_code=$1 WHERE id=$2", bad, key.ID)
		check(t, err)
		runSQL(t, db.db, "PRAGMA ignore_check_constraints=OFF")
		scoped, grants, err := db.ForAPIKey(ctx, secret)
		expect(t, err, ErrAPIKeyNotFound)
		if scoped != nil || grants != 0 {
			t.Fatal("exposed access on malformed grants")
		}
		keys, err := db.APIKeys(ctx)
		check(t, err)
		if len(keys) != 1 || keys[0].ID != key.ID || !keys[0].InvalidPermissions || keys[0].Grants != 0 {
			t.Fatal("damaged grant not marked")
		}
	}
	check(t, db.RevokeAPIKey(ctx, key.ID))
}
