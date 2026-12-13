package storage

import (
	"database/sql"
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
		_, err := db.ForIdentity(key[0], key[1], key[2])
		expect(t, err, ErrInvalid)
	}
	a, err := db.ForIdentity("test", "issuer", "1")
	check(t, err)
	private, err := a.Create("Private")
	check(t, err)
	original := Preferences{Selected: private.ID, Theme: "dark", Real: true}
	check(t, a.SetPreferences(original))
	for _, key := range [][3]string{{"other", "issuer", "1"}, {"test", "other", "1"}, {"test", "issuer", "2"}} {
		b, err := db.ForIdentity(key[0], key[1], key[2])
		check(t, err)
		first := prefs(t, b)
		plans, err := b.List()
		check(t, err)
		if len(plans) != 1 || plans[0].ID != first.Selected || first.Theme != "light" || first.Real || first.Selected == private.ID || first.Selected == prefs(t, db).Selected {
			t.Fatal(first, plans)
		}
		_, err = b.Get(private.ID)
		expect(t, err, ErrNotFound)
		_, err = b.Duplicate(private.ID, "Copy")
		expect(t, err, ErrNotFound)
		_, err = b.Save(private)
		expect(t, err, ErrNotFound)
		expect(t, b.SetPreferences(original), ErrNotFound)
		expect(t, b.Delete(private.ID), ErrNotFound)
		expect(t, b.Delete(first.Selected), ErrInvalid)
		if prefs(t, b) != first {
			t.Fatal("rejected update changed preferences")
		}
		other, err := b.Create("Mine")
		check(t, err)
		check(t, b.Delete(other.ID))
		if prefs(t, b) != first {
			t.Fatal("wrong owner after delete")
		}
	}
	check(t, db.Close())
	db = openStore()
	again, err := db.ForIdentity("test", "issuer", "1")
	check(t, err)
	if again.owner != a.owner || prefs(t, again) != original {
		t.Fatal("identity or preferences changed")
	}
	expectPlan(t, again, private)
	plans, err := again.List()
	check(t, err)
	if len(plans) != 2 {
		t.Fatal(plans)
	}
}

func TestUnownedDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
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
		if _, err := s.ForIdentity("test", "issuer", "1"); err == nil {
			t.Fatal(table)
		}
		runSQL(t, s.db, "DROP TRIGGER block")
		view, err := s.ForIdentity("test", "issuer", "1")
		check(t, err)
		load(t, view, prefs(t, view).Selected)
	}
}
