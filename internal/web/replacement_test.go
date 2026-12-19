package web

import (
	"net/url"
	"reflect"
	"testing"
	"time"

	"finplan/internal/finance"
	"finplan/internal/pgtest"
	"finplan/internal/storage"
	"finplan/internal/testutil"
)

func TestPlanReplacement(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		db, err := storage.Open(":memory:")
		testReplacement(t, db, err)
	})
	t.Run("postgres", func(t *testing.T) {
		db, err := storage.OpenPostgres(pgtest.URL(t))
		testReplacement(t, db, err)
	})
}

func testReplacement(t *testing.T, db *storage.Store, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, db)
	u, _ := url.Parse(origin)
	handler := Hosted(db, *u, time.Hour, fixture{"https://id.example/login"})
	for _, mode := range []string{"browser", "bearer"} {
		t.Run(mode, func(t *testing.T) {
			c := client{t: t, handler: handler}.login(mode)
			var prefs storage.Preferences
			c.api("GET", "preferences", nil, 200, &prefs)
			path := "plans/" + prefs.Selected
			var p finance.Plan
			c.api("GET", path, nil, 200, &p)
			p.Spending, p.People[0].Income = 10_000, 50_000
			p.Assets = append(p.Assets, finance.Asset{Name: "Reserve", Type: "cash", Start: p.Year, Amount: 5000})
			p.Liabilities = []finance.Liability{{Name: "Loan", Type: "loan", Start: p.Year, Amount: 1000, Duration: 2}}
			var saved finance.Plan
			c.api("PUT", path, p, 200, &saved)
			// Editing the baseline must leave a different selected plan alone.
			c.api("POST", "plans", map[string]string{"Name": "Selected"}, 200, nil)
			c.api("GET", "preferences", nil, 200, &prefs)
			put := func(body any, status int) { c.api("PUT", path, body, status, nil) }
			if mode == "bearer" {
				key := issue(t, c, "Editor")
				put = func(body any, status int) {
					checkBearer(t, handler, bearerRequest(t.Context(), "PUT", base+path, key.Secret, body), status, nil)
				}
			}

			var snapshot map[string]any
			c.api("GET", path, nil, 200, &snapshot)
			rejectIncomplete := func(group string, fields map[string]any) {
				for name, value := range fields {
					t.Logf("omitted and null %s.%s", group, name)
					delete(fields, name)
					put(snapshot, 400)
					fields[name] = nil
					put(snapshot, 400)
					fields[name] = value
				}
			}
			rejectIncomplete("Plan", snapshot)
			for _, group := range []string{"People", "Assets", "Liabilities"} {
				for _, item := range snapshot[group].([]any) {
					rejectIncomplete(group, item.(map[string]any))
				}
			}
			verify := func(want finance.Plan) {
				t.Helper()
				var got finance.Plan
				var selection storage.Preferences
				c.api("GET", path, nil, 200, &got)
				c.api("GET", "preferences", nil, 200, &selection)
				if !reflect.DeepEqual(got, want) || selection != prefs {
					t.Fatal("unexpected plan contents, revision or selection")
				}
			}
			verify(saved)
			saved.Spending, saved.People[0].Income, saved.FIEnabled = 0, 0, false
			saved.Assets, saved.Liabilities = []finance.Asset{}, []finance.Liability{}
			put(saved, 200)
			put(snapshot, 409)
			saved.Revision++
			verify(saved)
		})
	}
}
