package web

import (
	"context"
	"encoding/json"
	"math"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"finplan/internal/finance"
	"finplan/internal/pgtest"
	"finplan/internal/storage"
	"finplan/internal/testutil"
)

func TestRevisionRoutes(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		db, err := storage.Open(":memory:")
		testRevisionRoutes(t, db, err)
	})
	t.Run("postgres", func(t *testing.T) {
		db, err := storage.OpenPostgres(pgtest.URL(t))
		testRevisionRoutes(t, db, err)
	})
}

func testRevisionRoutes(t *testing.T, db *storage.Store, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, db)
	t.Run("saved inputs", func(t *testing.T) { testSavedInputs(t, db) })
	c := client{t: t, handler: NewWithOrigin(db, 8080, origin)}
	var one finance.Plan
	c.api("POST", "plans", map[string]string{"Name": "Original"}, 200, &one)
	path := "plans/" + one.ID
	list := path + "/revisions"
	restore := list + "/1/restore"
	input := one
	input.Name = "Current"
	input.RetirementSpending = 500000
	var two finance.Plan
	c.api("PUT", path, input, 200, &two)
	var detail storage.RevisionDetail
	c.api("GET", list+"/1", nil, 200, &detail)
	if !reflect.DeepEqual(detail.Historical, one) || !reflect.DeepEqual(detail.Current, two) {
		t.Fatal("preview did not return complete saved inputs")
	}
	var page storage.RevisionPage
	c.api("GET", list+"?before=2", nil, 200, &page)
	if len(page.Items) != 1 || page.Items[0].Revision != 1 || page.NextBefore != nil {
		t.Fatal("wrong exclusive cursor")
	}
	for _, suffix := range []string{"?before=", "?after=2", "?before=1&before=2", "?before=%zz", "?before=-1", "/0", "/01", "/1.0", "/9223372036854775808"} {
		c.api("GET", list+suffix, nil, 400, nil)
	}
	c.api("GET", list+"/3", nil, 404, nil)
	for _, raw := range []string{`null`, `{}`, `{"Revision":null}`, `{"revision":2}`, `{"Revision":-1}`, `{"Revision":0}`, `{"Revision":"2"}`, `{"Revision":2,"Revision":2}`, `{"Revision":2,"Name":"New"}`} {
		c.api("POST", restore, json.RawMessage(raw), 400, nil)
	}
	request := map[string]int{"Revision": 2}
	c.api("POST", list+"/bad/restore", request, 400, nil)
	c.api("POST", restore+"?Revision=1", request, 400, nil)
	c.api("POST", list+"/2/restore", request, 400, nil)
	c.api("POST", list+"/3/restore", request, 404, nil)
	c.api("POST", restore, map[string]int{"Revision": 1}, 409, nil)
	var three finance.Plan
	c.api("POST", restore, request, 200, &three)
	want := one
	want.Name, want.Revision = two.Name, 3
	if !reflect.DeepEqual(three, want) {
		t.Fatal("restore changed current name or historical inputs")
	}
	c.api("POST", restore, request, 409, nil)
	c.api("PUT", path, two, 409, nil)
	c.api("GET", list+"/2", nil, 200, &detail)
	if !reflect.DeepEqual(detail.Historical, two) || !reflect.DeepEqual(detail.Current, want) {
		t.Fatal("stale request modified the restored inputs")
	}
}

// Simulate an intact historical snapshot with inputs that fail validation.
type inactiveRevision struct {
	PlanStore
	spending, income int64
}

func (s inactiveRevision) SaveRevision(context.Context, finance.Plan, storage.Operation, int64) (finance.Plan, error) {
	// A mismatched snapshot would also produce 400 in storage. The handler
	// must reject the invalid amounts before it attempts the write.
	panic("invalid restore reached storage")
}

func (s inactiveRevision) GetRevision(ctx context.Context, id string, revision int64) (storage.RevisionDetail, error) {
	d, err := s.PlanStore.GetRevision(ctx, id, revision)
	if err == nil {
		d.Historical.FISpending = s.spending
		d.Historical.People[0].FIIncome = s.income
	}
	return d, err
}

func testSavedInputs(t *testing.T, db *storage.Store) {
	t.Helper()
	c := client{t: t, handler: NewWithOrigin(db, 8080, origin)}
	type fields = map[string]any
	var p finance.Plan
	c.api("POST", "plans", fields{"Name": "Inactive"}, 200, &p)
	path := "plans/" + p.ID
	p.FIEnabled = false
	p.Liabilities = []finance.Liability{matrixLiability(p.Year)}
	c.api("PUT", path, p, 200, &p)
	c.api("PATCH", path+"/spending", fields{"Revision": 2, "FISpending": 123}, 200, nil)
	c.api("PATCH", path+"/people/0/income", fields{"Revision": 3, "FIIncome": 456}, 200, nil)
	c.api("GET", path, nil, 200, &p)
	if p.FISpending != 123 || p.People[0].FIIncome != 456 || p.Revision != 4 {
		t.Fatal("inactive FI edits lost")
	}
	var before, after storage.RevisionPage
	c.api("GET", path+"/revisions", nil, 200, &before)
	if len(before.Items) != 4 || before.Items[0].Source != "local" || before.Items[0].KeyID != nil {
		t.Fatal("local edit incorrectly attributed")
	}
	const name = "Cash\x00Reserve"
	a, l := matrixAsset(p.Year), matrixLiability(p.Year)
	a.Name, l.Name = name, name
	c.api("POST", path+"/assets", fields{"Revision": 4, "Asset": a}, 400, nil)
	c.api("POST", path+"/liabilities", fields{"Revision": 4, "Liability": l}, 400, nil)
	c.api("PATCH", path+"/assets/0", fields{"Revision": 4, "Asset": fields{"Name": name}}, 400, nil)
	c.api("PATCH", path+"/liabilities/0", fields{"Revision": 4, "Liability": fields{"Name": name}}, 400, nil)
	invalid := p
	invalid.Name = name
	c.api("PUT", path, invalid, 400, nil)
	invalid.Name, invalid.State = p.Name, name
	c.api("PUT", path, invalid, 400, nil)
	restore := path + "/revisions/2/restore"
	for _, amount := range []int64{-1, finance.MaxMoney + 1, math.MaxInt64} {
		for _, spending := range []bool{false, true} {
			bad := p
			bad.People = []finance.Person{p.People[0]}
			if spending {
				bad.FISpending = amount
				c.api("PATCH", path+"/spending", fields{"Revision": 4, "FISpending": amount}, 400, nil)
			} else {
				bad.People[0].FIIncome = amount
				c.api("PATCH", path+"/people/0/income", fields{"Revision": 4, "FIIncome": amount}, 400, nil)
			}
			c.api("PUT", path, bad, 400, nil)
			source := inactiveRevision{db, bad.FISpending, bad.People[0].FIIncome}
			damaged := client{t: t, handler: NewWithOrigin(source, 8080, origin)}
			damaged.api("POST", restore, fields{"Revision": 4}, 400, nil)
		}
	}
	c.api("GET", path+"/revisions", nil, 200, &after)
	detail, err := db.GetRevision(t.Context(), p.ID, 4)
	if err != nil || !reflect.DeepEqual(before, after) || !reflect.DeepEqual(detail.Current, p) || !reflect.DeepEqual(detail.Historical, p) {
		t.Fatal("invalid input changed saved data or history", err)
	}
	c.api("POST", restore, fields{"Revision": 4}, 200, &p)
	if p.FISpending != 0 || p.People[0].FIIncome != 0 || p.FIEnabled {
		t.Fatal("did not restore zero inactive amounts")
	}
	c.api("POST", path+"/revisions/4/restore", fields{"Revision": 5}, 200, &p)
	c.api("PATCH", path+"/spending", fields{"Revision": 6, "FISpending": 0}, 200, nil)
	c.api("PATCH", path+"/people/0/income", fields{"Revision": 7, "FIIncome": 0}, 200, nil)
	detail, err = db.GetRevision(t.Context(), p.ID, 6)
	if err != nil || p.FISpending != 123 || p.People[0].FIIncome != 456 || !reflect.DeepEqual(detail.Historical, p) ||
		detail.Current.FISpending != 0 || detail.Current.People[0].FIIncome != 0 {
		t.Fatal("valid inactive amounts did not round trip", err)
	}
}

func TestRevisionAuthorization(t *testing.T) {
	h := mcpHost(t)
	guest := client{t: t, handler: boundary(h.serve)}
	alice, bob := guest.login("alice"), guest.login("bob")
	owner, token := mcpToken(t, h, "alice", analysisGrants)
	key := issue(t, alice, "Private label")
	var plan finance.Plan
	alice.api("POST", "plans", map[string]string{"Name": "Personal"}, 200, &plan)
	path := "plans/" + plan.ID
	list := path + "/revisions"
	plan.Spending = 234567
	checkBearer(t, guest.handler, bearerRequest(t.Context(), "PUT", base+path, key.Secret, plan), 200, nil)
	before := snapshotOwner(t, owner)
	stale := alice
	stale.view = bob.view
	for _, route := range []struct{ method, path string }{
		{"GET", list}, {"GET", list + "/1"}, {"POST", list + "/1/restore"},
	} {
		body := map[string]int{"Revision": 2}
		guest.api(route.method, route.path, body, 401, nil)
		stale.api(route.method, route.path, body, 401, nil)
		bob.api(route.method, route.path, body, 404, nil)
		for _, secret := range []string{key.Secret, token} {
			status := 403
			if secret == token {
				status = 401
			}
			checkBearer(t, guest.handler, bearerRequest(t.Context(), route.method, base+route.path, secret, body), status, nil)
		}
	}
	for _, untrusted := range []string{"", "https://example.invalid"} {
		r := httptest.NewRequestWithContext(t.Context(), "POST", origin+base+list+"/1/restore", strings.NewReader(`{"Revision":2}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", untrusted)
		r.Header.Set("X-Finplan-View", alice.view)
		r.AddCookie(alice.cookie)
		w := httptest.NewRecorder()
		guest.handler.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal("restore accepted missing or foreign Origin")
		}
	}
	page := alice.request("GET", base+list, nil, 200)
	for _, private := range []string{key.Name, key.Secret, alice.cookie.Value, alice.view, token, plan.Name, `"Spending":`} {
		if strings.Contains(page.Body.String(), private) {
			t.Fatal("private fields leaked into metadata")
		}
	}
	if !strings.Contains(page.Body.String(), key.ID) || !reflect.DeepEqual(before, snapshotOwner(t, owner)) {
		t.Fatal("missing public ID or unauthorized changes")
	}
}

func TestRestoreValidationAndCapacity(t *testing.T) {
	db, err := storage.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, db)
	ctx := t.Context()
	p, err := db.Create(ctx, "Restore")
	if err != nil {
		t.Fatal(err)
	}
	// A historical input can be syntactically intact yet fail today's projection.
	p.Assets[0].Return = -10000
	p, err = db.Save(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	p.Assets[0].Return = 0
	p, err = db.Save(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	app := New(db, 8080)
	before := snapshotOwner(t, db)
	call := func(ctx context.Context, path string, status int) {
		t.Helper()
		req := projectionRequest(ctx, "POST", "plans/"+p.ID+"/revisions/"+path+"/restore", []byte(`{"Revision":3}`))
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status || status == 503 && w.Header().Get("Retry-After") != "1" {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	call(ctx, "2", 400)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	call(canceled, "1", 408)
	for range cap(projectionSlots) {
		projectionSlots <- struct{}{}
		defer func() { <-projectionSlots }()
	}
	call(ctx, "1", 503)
	page, err := db.RevisionPage(ctx, p.ID, 0)
	if err != nil || len(page.Items) != 3 || !reflect.DeepEqual(before, snapshotOwner(t, db)) {
		t.Fatal("failed restore changed saved inputs or history", err)
	}
}
