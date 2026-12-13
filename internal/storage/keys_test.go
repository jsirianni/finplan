package storage

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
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

		// Reopen an occupied v2 schema, including a local and a hosted user.
		runSQL(t, db.db, "ALTER TABLE users DROP COLUMN suspended")
		runSQL(t, db.db, "ALTER TABLE users DROP COLUMN auth_version")
		runSQL(t, db.db, "DROP TABLE api_keys")
		runSQL(t, db.db, "UPDATE schema_migrations SET version=2")
		check(t, db.Close())
		db = open()
		owner, err = db.ForIdentity(ctx, "test", "issuer", "subject")
		check(t, err)
		expectPlan(t, owner, plan)
		if prefs(t, owner) != settings {
			t.Fatal("lost preferences on upgrade")
		}
		meta, secret, err := owner.CreateAPIKey(ctx, "  Example  ", func() error { return nil })
		check(t, err)
		if meta.Name != "Example" || meta.CreatedAt.IsZero() || !strings.HasPrefix(secret, strings.TrimSuffix(meta.Masked, "…")) {
			t.Fatal("invalid metadata")
		}
		var digest string
		check(t, db.db.QueryRow("SELECT verifier FROM api_keys WHERE id=$1", meta.ID).Scan(&digest))
		if digest != fmt.Sprintf("%x", sha256.Sum256([]byte(secret))) {
			t.Fatal("unexpected verifier")
		}
		for _, invalid := range []string{digest, meta.ID, meta.Masked, secret + "x"} {
			_, err := db.ForAPIKey(ctx, invalid)
			expect(t, err, ErrAPIKeyNotFound)
		}
		check(t, db.Close())
		db = open()
		scoped, err := db.ForAPIKey(ctx, secret)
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
		_, err = db.ForAPIKey(ctx, secret)
		expect(t, err, ErrAPIKeyNotFound)
	})
}

func TestAPIKeyFailure(t *testing.T) {
	db := mustOpen(t, ":memory:")
	ctx := t.Context()
	_, _, err := db.CreateAPIKey(ctx, "  ", func() error { return nil })
	expect(t, err, ErrInvalid)
	runSQL(t, db.db, "INSERT INTO api_keys VALUES ('id','local','name','bad time','digest')")
	if _, err := db.APIKeys(ctx); err == nil {
		t.Fatal("expected scan error")
	}
	check(t, db.Close())
	if _, err := db.APIKeys(ctx); err == nil {
		t.Fatal("expected query error")
	}
	if _, secret, err := db.CreateAPIKey(ctx, "Example", func() error { return nil }); err == nil || secret != "" {
		t.Fatal("issued a key on failed insert")
	}
	if _, err := db.ForAPIKey(ctx, "invalid"); err == nil {
		t.Fatal("expected lookup failure")
	}
}

func TestAPIKeyMigrationFailure(t *testing.T) {
	path := t.TempDir() + "/conflict.db"
	db := mustOpen(t, path)
	runSQL(t, db.db, "UPDATE schema_migrations SET version=2")
	check(t, db.Close())
	if _, err := Open(path); err == nil {
		t.Fatal("expected conflicting table to prevent migration")
	}
}

func TestRejectKeyBeforeCommit(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, secret, err := db.CreateAPIKey(t.Context(), "Pending", func() error { return ErrInvalid })
	if err != ErrInvalid || secret != "" {
		t.Fatal("issued a rejected key")
	}
	if keys, err := db.APIKeys(t.Context()); err != nil || len(keys) != 0 {
		t.Fatal(keys, err)
	}
}
