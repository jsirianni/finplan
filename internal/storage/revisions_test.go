package storage

import (
	"context"
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"finplan/internal/finance"
)

func expectRevision(t *testing.T, s *Store, old, current finance.Plan, source string) Revision {
	t.Helper()
	d, err := s.GetRevision(t.Context(), old.ID, old.Revision)
	check(t, err)
	r := d.Metadata
	if !reflect.DeepEqual(d.Historical, old) || !reflect.DeepEqual(d.Current, current) ||
		r.Revision != old.Revision || r.Source != source || r.At.IsZero() || r.At.Location() != time.UTC ||
		(r.KeyID != nil) != (source == "apiKey") || (r.RestoredFrom != nil) != (source == "restore") {
		t.Fatalf("unexpected revision %d for %s: %+v", old.Revision, old.ID, d)
	}
	return r
}

func TestRevisionRecovery(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		ctx := t.Context()
		db := open()
		owner, err := db.ForIdentity(ctx, "test", "issuer", "alice")
		check(t, err)
		base := load(t, owner, prefs(t, owner).Selected)
		expectRevision(t, owner, base, base, "baseline")

		// Distinct positions with identical names, exact zeroes and disabled FI inputs.
		p := household(base)
		p.Assets[0].Name = p.Assets[1].Name
		p.Liabilities = append(p.Liabilities, finance.Liability{Name: p.Liabilities[0].Name, Type: "transfer", Start: p.Year, Duration: 2})
		p.People[0].FIAge = 0
		for p.Revision < 7 {
			p.Spending++
			p, err = owner.Save(ctx, p)
			check(t, err)
		}
		other, err := owner.Create(ctx, "Other")
		check(t, err)
		settings := Preferences{Selected: other.ID, Theme: "dark", Real: true}
		check(t, owner.SetPreferences(ctx, settings))
		key, secret := issueKey(t, owner, 3600)
		agent := admit(t, db, secret)
		edit := p
		edit.RetirementSpending = 0
		eight, err := agent.SaveRevision(ctx, edit, UpdateSpending, 0)
		check(t, err)
		check(t, owner.RevokeAPIKey(ctx, key.ID))
		check(t, db.Close())

		db = open()
		owner, err = db.ForIdentity(ctx, "test", "issuer", "alice")
		check(t, err)
		expectRevision(t, owner, p, eight, "browser")
		if *expectRevision(t, owner, eight, eight, "apiKey").KeyID != key.ID {
			t.Fatal("wrong public key ID")
		}
		candidate := p
		candidate.Revision = eight.Revision
		nine, err := owner.SaveRevision(ctx, candidate, SavePlan, p.Revision)
		check(t, err)
		want := p
		want.Revision = 9
		if !reflect.DeepEqual(nine, want) || *expectRevision(t, owner, want, want, "restore").RestoredFrom != 7 {
			t.Fatal("restore did not create revision 9 from 7")
		}
		_, err = owner.Save(ctx, eight)
		expect(t, err, ErrConflict)
		expectRevision(t, owner, eight, nine, "apiKey")
		expectRevision(t, owner, base, nine, "baseline")
		expectRevision(t, owner, other, other, "browser")
		if prefs(t, owner) != settings {
			t.Fatal("restore changed preferences or selection")
		}
		_, _, err = db.ForAPIKey(ctx, secret)
		expect(t, err, ErrAPIKeyNotFound)
		page, err := owner.RevisionPage(ctx, p.ID, 0)
		check(t, err)
		if len(page.Items) != 9 || page.NextBefore != nil {
			t.Fatal("unexpected history length after recovery")
		}
		_, err = db.GetRevision(ctx, p.ID, p.Revision)
		expect(t, err, ErrNotFound)
		_, err = db.RevisionPage(ctx, p.ID, 0)
		expect(t, err, ErrNotFound)
		_, err = db.SaveRevision(ctx, candidate, SavePlan, p.Revision)
		expect(t, err, ErrNotFound)
	})
}

func TestRevisionRetention(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		ctx := t.Context()
		s := open()
		base := load(t, s, prefs(t, s).Selected)
		p := base
		var err error
		for p.Revision < RevisionLimit {
			p.Spending++
			p, err = s.Save(ctx, p)
			check(t, err)
		}
		expectRevision(t, s, base, p, "baseline")
		page, err := s.RevisionPage(ctx, p.ID, 0)
		check(t, err)
		if len(page.Items) != RevisionPageSize || page.NextBefore == nil || page.Items[0].Revision != RevisionLimit {
			t.Fatal("expected full first page with continuation")
		}
		// Fail after pruning. Rolling back the activity write must also undo
		// the insert, delete and changes to the current plan.
		_, secret := issueKey(t, s, 3600)
		agent := admit(t, s, secret)
		runSQL(t, s.db, "ALTER TABLE api_key_activity RENAME TO offline")
		_, err = agent.SaveRevision(ctx, p, UpdateSpending, 0)
		expect(t, err, ErrActivityUnavailable)
		expectRevision(t, s, base, p, "baseline")
		assertCount(t, s.db, "SELECT count(*) FROM plan_revisions", RevisionLimit)
		runSQL(t, s.db, "ALTER TABLE offline RENAME TO api_key_activity")

		// Restoring the oldest revision can prune its source. The restore
		// still carries its own complete copy and source revision number.
		candidate := base
		candidate.Revision = p.Revision
		next, err := s.SaveRevision(ctx, candidate, SavePlan, 1)
		check(t, err)
		if *expectRevision(t, s, next, next, "restore").RestoredFrom != 1 {
			t.Fatal("pruned restore reference lost")
		}
		_, err = s.GetRevision(ctx, p.ID, 1)
		expect(t, err, ErrNotFound)
		_, err = s.SaveRevision(ctx, next, SavePlan, 1)
		expect(t, err, ErrNotFound)
		expectPlan(t, s, next)
		assertCount(t, s.db, "SELECT count(*) FROM plan_revisions", RevisionLimit)

		// Continue past the concurrent save without repeating an entry.
		want := int64(RevisionLimit)
		for {
			for _, item := range page.Items {
				if item.Revision != want || item.Source != "local" {
					t.Fatal("noncontiguous page", item, want)
				}
				want--
			}
			if page.NextBefore == nil {
				break
			}
			page, err = s.RevisionPage(ctx, p.ID, *page.NextBefore)
			check(t, err)
		}
		if want != 1 {
			t.Fatal("unexpected last revision")
		}
		copyPlan, err := agent.Duplicate(ctx, p.ID, "Copy")
		check(t, err)
		expectRevision(t, s, copyPlan, copyPlan, "apiKey")
		check(t, s.Delete(ctx, p.ID))
		assertCount(t, s.db, "SELECT count(*) FROM plan_revisions", 1)
		_, err = s.GetRevision(ctx, p.ID, next.Revision)
		expect(t, err, ErrNotFound)
		expect(t, s.Delete(ctx, copyPlan.ID), ErrInvalid)
		expectRevision(t, s, copyPlan, copyPlan, "apiKey")
	})
}

func TestRevisionSnapshotFailures(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		ctx := t.Context()
		s := open()
		base := load(t, s, prefs(t, s).Selected)
		runSQL(t, s.db, "CREATE UNIQUE INDEX block_snapshot ON plan_revisions(plan_id)")
		if _, err := s.Save(ctx, household(base)); err == nil {
			t.Fatal("save without snapshot succeeded")
		}
		runSQL(t, s.db, "DROP INDEX block_snapshot")
		expectRevision(t, s, base, base, "baseline")
		p := base
		p.Assets, p.Liabilities = nil, nil
		p, err := s.Save(ctx, p)
		check(t, err)
		expectRevision(t, s, p, p, "local")
		_, err = s.SaveRevision(ctx, p, CompareScenarios, 0)
		expect(t, err, ErrInvalid)
		_, err = s.SaveRevision(ctx, p, SavePlan, 1)
		expect(t, err, ErrInvalid) // These are not the inputs of revision 1.
		_, secret := issueKey(t, s, 3600)
		agent := admit(t, s, secret)
		mcp := *s
		mcp.mcpID = "test"
		for _, limited := range []*Store{agent, &mcp} {
			_, err = limited.RevisionPage(ctx, p.ID, 0)
			expect(t, err, ErrAccessRevoked)
			_, err = limited.GetRevision(ctx, p.ID, 1)
			expect(t, err, ErrAccessRevoked)
			_, err = limited.SaveRevision(ctx, p, SavePlan, 1)
			expect(t, err, ErrInvalid)
		}
		b, err := json.Marshal(base)
		check(t, err)
		for _, bad := range []string{"{", strings.Replace(string(b), `"Gross":false,`, "", 1), strings.Replace(string(b), base.ID, "other", 1)} {
			_, err = s.db.ExecContext(ctx, "UPDATE plan_revisions SET snapshot=$1 WHERE revision=1", bad)
			check(t, err)
			_, err = s.GetRevision(ctx, p.ID, 1)
			expect(t, err, ErrInvalid)
		}
		runSQL(t, s.db, "UPDATE plan_revisions SET source='apiKey',key_id='bad id!' WHERE revision=1")
		_, err = s.RevisionPage(ctx, p.ID, 0)
		expect(t, err, ErrInvalid)
		expectPlan(t, s, p)
		assertCount(t, s.db, "SELECT count(*) FROM plan_revisions", 2)
	})
}

func TestRevisionByteLimit(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		s := open()
		ctx := t.Context()
		p := load(t, s, prefs(t, s).Selected)
		for p.Revision < 7 {
			next, err := s.Save(ctx, p)
			check(t, err)
			p = next
		}
		p = fullPlan(p)
		// Fill the budget exactly with the largest possible future metadata.
		p.Gross = false
		p.State = "界&"
		largest := p
		largest.Name, largest.Revision = strings.Repeat("&", finance.MaxNameBytes), math.MaxInt64
		b, err := json.Marshal(largest)
		check(t, err)
		p.State += strings.Repeat("x", MaxPlanBytes-len(b))
		eight, err := s.Save(ctx, p)
		check(t, err)
		expectRevision(t, s, eight, eight, "local")
		large := eight
		large.State += "x"
		_, err = s.Save(ctx, large)
		expect(t, err, ErrInvalid)
		if _, err := s.db.ExecContext(ctx, "UPDATE plan_revisions SET snapshot=$1 WHERE revision=1", strings.Repeat("界", MaxPlanBytes/3+1)); err == nil {
			t.Fatal("database permitted oversized payload")
		}
		expectPlan(t, s, eight)
		assertCount(t, s.db, "SELECT count(*) FROM plan_revisions", 8)

		edit := eight
		edit.Assets, edit.Name = edit.Assets[1:], largest.Name
		nine, err := s.Save(ctx, edit)
		check(t, err)
		restore := eight
		restore.Name, restore.Revision = nine.Name, nine.Revision
		ten, err := s.SaveRevision(ctx, restore, SavePlan, 8)
		check(t, err)
		restore.Revision = 10
		expectRevision(t, s, eight, restore, "local")
		expectRevision(t, s, restore, ten, "restore")
	})
}

func TestRestoreRaces(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		first, second := open(), open()
		_, secret := issueKey(t, second, 3600)
		for _, race := range []string{"save", "edit", "restore"} {
			t.Run(race, func(t *testing.T) {
				ctx := t.Context()
				base, err := first.Create(ctx, race)
				check(t, err)
				changed := base
				changed.Spending = 100
				two, err := first.Save(ctx, changed)
				check(t, err)
				changed = two
				changed.Spending = 200
				three, err := first.Save(ctx, changed)
				check(t, err)
				left, right := base, three
				left.Revision = three.Revision
				right.Spending = 300
				var source int64
				store, op := second, SavePlan
				switch race {
				case "edit":
					store, op = admit(t, second, secret), UpdateSpending
				case "restore":
					right.Spending, source = two.Spending, two.Revision
				}
				start := make(chan struct{})
				type result struct {
					p   finance.Plan
					err error
				}
				results := make(chan result, 2)
				save := func(s *Store, p finance.Plan, op Operation, from int64) {
					<-start
					saved, err := s.SaveRevision(ctx, p, op, from)
					results <- result{saved, err}
				}
				go save(first, left, SavePlan, 1)
				go save(store, right, op, source)
				close(start)
				winner, stale := <-results, <-results
				if winner.err != nil {
					winner, stale = stale, winner
				}
				check(t, winner.err)
				expect(t, stale.err, ErrConflict)
				page, err := first.RevisionPage(ctx, base.ID, 0)
				check(t, err)
				if len(page.Items) != 4 || winner.p.Revision != 4 {
					t.Fatal("expected exactly one winner and one new revision")
				}
				from := "restore"
				if winner.p.Spending == 300 {
					from = "local"
					if race == "edit" {
						from = "apiKey"
					}
				}
				expectRevision(t, first, winner.p, winner.p, from)
				expectRevision(t, first, three, winner.p, "local")
			})
		}
	})
}

func TestPlanPair(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		s := open()
		a := load(t, s, prefs(t, s).Selected)
		b, err := s.Create(ctx, "Second")
		check(t, err)
		b, err = s.Save(ctx, household(b))
		check(t, err)
		s.db.SetMaxOpenConns(1)
		left, right, err := s.GetPair(ctx, a.ID, b.ID)
		check(t, err)
		if !reflect.DeepEqual(left, a) || !reflect.DeepEqual(right, b) {
			t.Fatal("pair does not match")
		}
		left, right, err = s.GetPair(ctx, b.ID, b.ID)
		check(t, err)
		left.Assets[0].Amount++
		left.People[0].Income++
		left.Liabilities[0].Rate++
		if !reflect.DeepEqual(right, b) {
			t.Fatal("aliased pair")
		}
		other, err := s.ForIdentity(ctx, "test", "issuer", "alice")
		check(t, err)
		foreign := prefs(t, other).Selected
		for _, pair := range [][2]string{{"missing", a.ID}, {a.ID, "missing"}, {foreign, a.ID}, {a.ID, foreign}} {
			left, right, err = s.GetPair(ctx, pair[0], pair[1])
			expect(t, err, ErrNotFound)
			if left.ID != "" || right.ID != "" {
				t.Fatal("partial pair on error")
			}
		}
		// Race saves from a second pool against two reads of the same plan.
		// Both copies must observe the same revision and ordered collections.
		writer := open()
		done := make(chan error, 1)
		go func() {
			p, err := writer.Get(ctx, b.ID)
			for range 16 {
				if err != nil {
					break
				}
				p.Assets[0].Amount++
				p.People[0].Income++
				p.Liabilities[0].Rate++
				p, err = writer.Save(ctx, p)
			}
			done <- err
		}()
		for range 16 {
			left, right, err = s.GetPair(ctx, b.ID, b.ID)
			check(t, err)
			if !reflect.DeepEqual(left, right) {
				t.Fatal("pair spans different commits")
			}
		}
		check(t, <-done)
	})
}
