package storage

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOwnerIsolation(t *testing.T) {
	withDatabases(t, testOwnerIsolation)
}

func testOwnerIsolation(t *testing.T, openStore func() *Store) {
	db := openStore()
	for _, key := range [][3]string{{}, {"local", "local", "local"}, {"test", "", "1"}, {"test", "issuer", ""}} {
		_, err := db.ForIdentity(t.Context(), key[0], key[1], key[2])
		expect(t, err, ErrInvalid)
	}
	a, err := db.ForIdentity(t.Context(), "test", "issuer", "1")
	check(t, err)
	private, err := a.Create(t.Context(), "Private")
	check(t, err)
	original := Preferences{Selected: private.ID, Theme: "dark", Real: true}
	check(t, a.SetPreferences(t.Context(), original))
	for _, key := range [][3]string{{"other", "issuer", "1"}, {"test", "other", "1"}, {"test", "issuer", "2"}} {
		b, err := db.ForIdentity(t.Context(), key[0], key[1], key[2])
		check(t, err)
		first := prefs(t, b)
		plans, err := b.List(t.Context())
		check(t, err)
		if len(plans) != 1 || plans[0].ID != first.Selected || first.Theme != "light" || first.Real || first.Selected == private.ID || first.Selected == prefs(t, db).Selected {
			t.Fatal(first, plans)
		}
		_, err = b.Get(t.Context(), private.ID)
		expect(t, err, ErrNotFound)
		_, err = b.Duplicate(t.Context(), private.ID, "Copy")
		expect(t, err, ErrNotFound)
		_, err = b.Save(t.Context(), private)
		expect(t, err, ErrNotFound)
		expect(t, b.SetPreferences(t.Context(), original), ErrNotFound)
		expect(t, b.Delete(t.Context(), private.ID), ErrNotFound)
		expect(t, b.Delete(t.Context(), first.Selected), ErrInvalid)
		if prefs(t, b) != first {
			t.Fatal("rejected update changed preferences")
		}
		other, err := b.Create(t.Context(), "Mine")
		check(t, err)
		check(t, b.Delete(t.Context(), other.ID))
		if prefs(t, b) != first {
			t.Fatal("wrong owner after delete")
		}
	}
	check(t, db.Close())
	db = openStore()
	again, err := db.ForIdentity(t.Context(), "test", "issuer", "1")
	check(t, err)
	if again.owner != a.owner || prefs(t, again) != original {
		t.Fatal("identity or preferences changed")
	}
	expectPlan(t, again, private)
	plans, err := again.List(t.Context())
	check(t, err)
	if len(plans) != 2 {
		t.Fatal(plans)
	}
}

func TestUnownedDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	check(t, os.WriteFile(path, nil, 0600))
	db, err := sql.Open("sqlite", path)
	check(t, err)
	runSQL(t, db, "CREATE TABLE schema_migrations (version INTEGER); INSERT INTO schema_migrations VALUES(1)")
	check(t, db.Close())
	if _, err = Open(path); err == nil || !strings.Contains(err.Error(), "unowned") {
		t.Fatal(err)
	}
}

func TestIdentityRollback(t *testing.T) {
	for _, table := range []string{"users", "preferences", "plans"} {
		s := mustOpen(t, ":memory:")
		runSQL(t, s.db, "CREATE TRIGGER block BEFORE INSERT ON "+table+" BEGIN SELECT RAISE(ABORT,'blocked'); END;")
		if _, err := s.ForIdentity(t.Context(), "test", "issuer", "1"); err == nil {
			t.Fatal(table)
		}
		runSQL(t, s.db, "DROP TRIGGER block")
		view, err := s.ForIdentity(t.Context(), "test", "issuer", "1")
		check(t, err)
		load(t, view, prefs(t, view).Selected)
	}
}

func TestOwnerAccessGeneration(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		db := open()
		ctx := t.Context()
		change := func(suspend bool) error { return db.SetSuspended(ctx, "test", "issuer", "1", suspend) }
		expect(t, change(true), ErrUnknownOwner)
		expect(t, db.SetSuspended(ctx, "local", "local", "local", true), ErrInvalid)
		stale, err := db.ForIdentity(ctx, "test", "issuer", "1")
		check(t, err)
		check(t, change(true))
		check(t, db.Close())
		db = open()
		_, err = db.ForIdentity(ctx, "test", "issuer", "1")
		expect(t, err, ErrAccessRevoked)
		check(t, change(false))
		fresh, err := db.ForIdentity(ctx, "test", "issuer", "1")
		check(t, err)
		check(t, fresh.CheckAccess(ctx))
		check(t, change(true))
		check(t, change(false))
		expect(t, fresh.CheckAccess(ctx), ErrAccessRevoked)
		_, secret, err := fresh.CreateAPIKey(ctx, "pending", func() error { return nil })
		expect(t, err, ErrAccessRevoked)
		if secret != "" || stale.owner != fresh.owner {
			t.Fatal("stale session issued key or owner changed")
		}
	})
}
