package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"finplan/internal/finance"
	"finplan/internal/pgtest"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func expect(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("got %v, want %v", err, want)
	}
}
func mustOpen(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path)
	check(t, err)
	t.Cleanup(func() { check(t, s.Close()) })
	return s
}
func runSQL(t *testing.T, db *sql.DB, q string) {
	t.Helper()
	_, err := db.Exec(q)
	check(t, err)
}
func load(t *testing.T, s *Store, id string) finance.Plan {
	t.Helper()
	p, err := s.Get(t.Context(), id)
	check(t, err)
	return p
}
func prefs(t *testing.T, s *Store) Preferences {
	t.Helper()
	p, err := s.Preferences(t.Context())
	check(t, err)
	return p
}
func expectPlan(t *testing.T, s *Store, want finance.Plan) {
	t.Helper()
	if got := load(t, s, want.ID); !reflect.DeepEqual(got, want) {
		t.Fatalf("stored %#v, want %#v", got, want)
	}
}

func household(p finance.Plan) finance.Plan {
	p.Name = "O'Brien 🏡"
	p.LifeAge = 93
	p.Gross, p.FIEnabled = true, false
	p.State = "NC"
	p.Inflation, p.WithdrawalRate, p.DebtRate = 231, 350, 1365
	p.Spending, p.FISpending, p.RetirementSpending = 7000123, 6000456, 5000789
	p.People = append([]finance.Person(nil), p.People...)
	p.People[0].Income = 10000000
	p.People = append(p.People, finance.Person{Age: 35, FIAge: 54, RetirementAge: 65, Growth: 212, Income: 7200000, FIIncome: 100000, RetirementIncome: 250000})
	p.Assets = append(p.Assets, finance.Asset{Name: "Rental", Type: "property", Amount: 42000000, Start: p.Year + 2, Return: -100})
	p.Liabilities = []finance.Liability{{Name: "Mortgage", Type: "mortgage", Amount: 32000000, Start: p.Year + 2, Duration: 30, Rate: 645}}
	return p
}

func withDatabases(t *testing.T, test func(*testing.T, func() *Store)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "personal finances.db")
		test(t, func() *Store { return mustOpen(t, path) })
	})
	t.Run("postgres", func(t *testing.T) {
		raw := pgtest.URL(t)
		test(t, func() *Store {
			s, err := OpenPostgres(raw)
			check(t, err)
			t.Cleanup(func() { check(t, s.Close()) })
			return s
		})
	})
}

func TestPersistenceAndIndependence(t *testing.T) {
	withDatabases(t, testPersistenceAndIndependence)
}

func testPersistenceAndIndependence(t *testing.T, openStore func() *Store) {
	s := openStore()
	first := prefs(t, s)
	base := load(t, s, first.Selected)
	if base.Name != "Baseline" || base.Revision != 1 || base.ID == "" || first.Theme != "light" || first.Real {
		t.Fatal(base, first)
	}
	input := household(base)
	input.FIEnabled = true
	input.Spending, input.FISpending, input.RetirementSpending = finance.MaxMoney, finance.MaxMoney-1, finance.MaxMoney-2
	input.People[0].Income, input.People[0].FIIncome, input.People[0].RetirementIncome = finance.MaxMoney-3, finance.MaxMoney-4, finance.MaxMoney-5
	input.Assets[0].Amount, input.Assets[0].Return = finance.MaxMoney-6, -9999
	input.Liabilities = append(input.Liabilities, finance.Liability{
		Name: "Car", Type: "loan", Amount: finance.MaxMoney - 7, Rate: 9999, Start: input.Year, Duration: 5,
	})
	p, err := s.Save(t.Context(), input)
	check(t, err)
	if p.Revision != 2 {
		t.Fatal(p)
	}
	_, err = s.Save(t.Context(), base)
	expect(t, err, ErrConflict)
	expectPlan(t, s, p)

	alt, err := s.Duplicate(t.Context(), p.ID, "  Alternative  ")
	check(t, err)
	if alt.ID == p.ID || alt.Name != "Alternative" || alt.Revision != 1 || prefs(t, s).Selected != alt.ID {
		t.Fatal(alt)
	}
	wantCopy := p
	wantCopy.ID, wantCopy.Name, wantCopy.Revision = alt.ID, alt.Name, 1
	expectPlan(t, s, wantCopy)
	alt.Assets[1].Amount++
	alt.People = alt.People[:1]
	alt.Liabilities = []finance.Liability{}
	alt, err = s.Save(t.Context(), alt)
	check(t, err)
	blank, err := s.Create(t.Context(), "Zero")
	check(t, err)
	if prefs(t, s).Selected != blank.ID || blank.Spending != 0 {
		t.Fatal(blank)
	}
	settings := Preferences{Selected: p.ID, Theme: "dark", Real: true}
	check(t, s.SetPreferences(t.Context(), settings))
	check(t, s.Close())
	s = openStore()
	if got := prefs(t, s); got != settings {
		t.Fatal(got)
	}
	plans, err := s.List(t.Context())
	check(t, err)
	if len(plans) != 3 || plans[1] != (Summary{ID: p.ID, Name: p.Name, Revision: 2}) {
		t.Fatal(plans)
	}
	expectPlan(t, s, p)
	expectPlan(t, s, alt)
	check(t, s.Delete(t.Context(), blank.ID))
	if prefs(t, s) != settings {
		t.Fatal("deleting inactive plan changed preferences")
	}
	check(t, s.Delete(t.Context(), p.ID))
	if prefs(t, s).Selected != alt.ID {
		t.Fatal("selection was not updated")
	}
	for _, table := range []string{"people", "assets", "liabilities"} {
		var count int
		check(t, s.db.QueryRow("SELECT count(*) FROM "+table+" WHERE plan_id=$1", p.ID).Scan(&count))
		if count != 0 {
			t.Fatalf("%s records orphaned", table)
		}
	}
	expect(t, s.Delete(t.Context(), alt.ID), ErrInvalid)
	expectPlan(t, s, alt)
}

func TestInvalidRequests(t *testing.T) {
	s := mustOpen(t, ":memory:")
	initial := prefs(t, s)
	p := load(t, s, initial.Selected)
	_, err := s.Duplicate(t.Context(), "missing", "Copy")
	expect(t, err, ErrNotFound)
	expect(t, s.Delete(t.Context(), "missing"), ErrNotFound)
	expect(t, s.SetPreferences(t.Context(), Preferences{Theme: "dark", Selected: "missing"}), ErrNotFound)
	expect(t, s.SetPreferences(t.Context(), Preferences{Theme: "unknown", Selected: p.ID}), ErrInvalid)
	if prefs(t, s) != initial {
		t.Fatal("invalid settings changed preferences")
	}
	_, err = s.Create(t.Context(), "   ")
	expect(t, err, ErrInvalid)
	p.ID = "missing"
	_, err = s.Save(t.Context(), p)
	expect(t, err, ErrNotFound)
	p.ID = initial.Selected
	p.People = nil
	_, err = s.Save(t.Context(), p)
	expect(t, err, ErrInvalid)
	check(t, s.Close())
	if _, err := s.Get(t.Context(), p.ID); err == nil {
		t.Fatal("read after close")
	}
}

func TestRollback(t *testing.T) {
	for _, action := range []string{"UPDATE ON plans", "DELETE ON people", "INSERT ON people", "INSERT ON assets", "INSERT ON liabilities", "INSERT ON plans"} {
		t.Run(action, func(t *testing.T) {
			s := mustOpen(t, ":memory:")
			base := load(t, s, prefs(t, s).Selected)
			runSQL(t, s.db, "CREATE TRIGGER stop BEFORE "+action+" BEGIN SELECT RAISE(ABORT,'write blocked'); END;")
			var err error
			if action == "INSERT ON plans" || action == "INSERT ON people" {
				_, err = s.Create(t.Context(), "New")
			} else {
				_, err = s.Save(t.Context(), household(base))
			}
			if err == nil || !strings.Contains(err.Error(), "write blocked") {
				t.Fatalf("expected trigger failure, got %v", err)
			}
			expectPlan(t, s, base)
			plans, err := s.List(t.Context())
			check(t, err)
			if len(plans) != 1 || prefs(t, s).Selected != base.ID {
				t.Fatal("incomplete rollback")
			}
		})
	}
}

func TestDatabaseFailures(t *testing.T) {
	if _, err := open("unknown-driver", ""); err == nil {
		t.Fatal("unknown driver accepted")
	}
	if _, err := Open(""); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "broken.db")
	check(t, os.WriteFile(path, []byte("corrupt"), 0600))
	if _, err := Open(path); err == nil {
		t.Fatal("bad database accepted")
	}
	for _, q := range []string{
		"CREATE TABLE schema_migrations (bad_column TEXT)",
		"CREATE TABLE plans (bad_column TEXT)",
		"CREATE TABLE schema_migrations (version INTEGER); INSERT INTO schema_migrations VALUES(9)",
	} {
		t.Run(q, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "bad_schema.db")
			check(t, os.WriteFile(path, nil, 0600))
			db, err := sql.Open("sqlite", path)
			check(t, err)
			runSQL(t, db, q)
			check(t, db.Close())
			if _, err := Open(path); err == nil {
				t.Fatal("bad schema accepted")
			}
		})
	}
	// A failed seed must roll back DDL and permit a clean installation.
	seedPath := filepath.Join(t.TempDir(), "seed.db")
	func() {
		orig := initialSchema
		defer func() { initialSchema = orig }()
		initialSchema += "\nCREATE TRIGGER block BEFORE INSERT ON plans BEGIN SELECT RAISE(ABORT,'seed blocked'); END;"
		if _, err := Open(seedPath); err == nil || !strings.Contains(err.Error(), "seed blocked") {
			t.Fatal(err)
		}
	}()
	mustOpen(t, seedPath)
	for _, q := range []string{"DROP TABLE people", "UPDATE assets SET amount='broken'"} {
		t.Run(q, func(t *testing.T) {
			s := mustOpen(t, ":memory:")
			runSQL(t, s.db, q)
			if _, err := s.Get(t.Context(), prefs(t, s).Selected); err == nil {
				t.Fatal("invalid rows accepted")
			}
		})
	}
}
func TestConcurrentSave(t *testing.T) {
	withDatabases(t, testConcurrentSave)
}

func testConcurrentSave(t *testing.T, openStore func() *Store) {
	s := openStore()
	other := openStore()
	original := load(t, s, prefs(t, s).Selected)
	type result struct {
		plan finance.Plan
		err  error
	}
	results := make(chan result, 2)
	for i, writer := range []*Store{s, other} {
		go func() {
			p := original
			p.Name = []string{"First", "Second"}[i]
			p.Spending = int64(i+1) * 100
			p.People = append([]finance.Person(nil), original.People...)
			p.People[0].Income = p.Spending * 3
			saved, err := writer.Save(t.Context(), p)
			results <- result{saved, err}
		}()
	}
	winner, stale := <-results, <-results
	if winner.err != nil {
		winner, stale = stale, winner
	}
	check(t, winner.err)
	expect(t, stale.err, ErrConflict)
	if winner.plan.Revision != 2 {
		t.Fatal("unexpected revision", winner.plan.Revision)
	}
	expectPlan(t, s, winner.plan)
}

func TestConcurrentDelete(t *testing.T) {
	withDatabases(t, func(t *testing.T, openStore func() *Store) {
		s, other := openStore(), openStore()
		first := prefs(t, s).Selected
		second, err := s.Create(t.Context(), "Second")
		check(t, err)
		results := make(chan error, 2)
		go func() { results <- s.Delete(t.Context(), first) }()
		go func() { results <- other.Delete(t.Context(), second.ID) }()
		a, b := <-results, <-results
		if a != nil {
			a, b = b, a
		}
		check(t, a)
		expect(t, b, ErrInvalid)
		plans, err := s.List(t.Context())
		check(t, err)
		if len(plans) != 1 || plans[0].ID != prefs(t, s).Selected {
			t.Fatal("expected one selected plan after concurrent deletion", plans)
		}
	})
}

func TestChildWriteRollback(t *testing.T) {
	withDatabases(t, func(t *testing.T, openStore func() *Store) {
		s := openStore()
		base := load(t, s, prefs(t, s).Selected)
		// Fail on the second person after updating the parent and replacing children.
		runSQL(t, s.db, "CREATE UNIQUE INDEX one_person ON people(plan_id)")
		if _, err := s.Save(t.Context(), household(base)); err == nil {
			t.Fatal("expected a unique constraint failure")
		}
		expectPlan(t, s, base)
		if _, err := s.db.Exec("INSERT INTO assets VALUES ('unknown',0,'asset','equity',1,2020,0)"); err == nil {
			t.Fatal("missing parent accepted")
		}
	})
}

func TestDeleteLockFailure(t *testing.T) {
	s := mustOpen(t, ":memory:")
	p, err := s.Create(t.Context(), "Pinned")
	check(t, err)
	runSQL(t, s.db, "CREATE TRIGGER stop BEFORE UPDATE ON preferences BEGIN SELECT RAISE(ABORT,'blocked'); END;")
	if err := s.Delete(t.Context(), p.ID); err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Fatal("expected selection lock failure")
	}
	expectPlan(t, s, p)
}

func TestCanceledSaveWaitingForConnection(t *testing.T) {
	withDatabases(t, func(t *testing.T, openStore func() *Store) {
		s := openStore()
		original := load(t, s, prefs(t, s).Selected)
		pending := original
		pending.Name = "Abandoned"
		s.db.SetMaxOpenConns(1)
		conn, err := s.db.Conn(t.Context())
		check(t, err)
		defer conn.Close()
		waits := s.db.Stats().WaitCount
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		result := make(chan error, 1)
		go func() {
			_, err := s.Save(ctx, pending)
			result <- err
		}()
		timeout := time.After(5 * time.Second)
		for s.db.Stats().WaitCount == waits {
			select {
			case <-timeout:
				t.Fatal("save never waited for a pool slot")
			case <-time.After(time.Millisecond):
			}
		}
		cancel()
		select {
		case err := <-result:
			expect(t, err, context.Canceled)
		case <-timeout:
			t.Fatal("save kept waiting after cancellation")
		}
		check(t, conn.Close())
		expectPlan(t, s, original)
	})
}

func fullPlan(p finance.Plan) finance.Plan {
	p = household(p)
	p.Assets, p.Liabilities = nil, nil
	for i := range 256 {
		p.Assets = append(p.Assets, finance.Asset{Name: fmt.Sprintf("Owner's asset %d", i), Type: "equity", Amount: int64(i), Start: p.Year, Return: i})
		p.Liabilities = append(p.Liabilities, finance.Liability{Name: fmt.Sprintf("Loan %d", i), Type: "loan", Amount: int64(i + 1), Start: p.Year, Duration: 30, Rate: i})
	}
	return p
}

func TestFullPlanRollback(t *testing.T) {
	withDatabases(t, func(t *testing.T, openStore func() *Store) {
		s := openStore()
		base := load(t, s, prefs(t, s).Selected)
		p, err := s.Save(t.Context(), fullPlan(base))
		check(t, err)
		expectPlan(t, s, p)
		runSQL(t, s.db, "CREATE UNIQUE INDEX distinct_loans ON liabilities(plan_id,name)")
		next := fullPlan(p)
		next.Assets[0].Amount++
		next.Liabilities[255].Name = next.Liabilities[0].Name
		if _, err := s.Save(t.Context(), next); err == nil {
			t.Fatal("expected a conflict on the final liability")
		}
		expectPlan(t, s, p)
	})
}
