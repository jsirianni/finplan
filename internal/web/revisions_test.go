package web

import (
	"context"
	"encoding/json"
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
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, db)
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
	checkBearer(t, guest.handler, bearerRequest("PUT", base+path, key.Secret, plan), 200, nil)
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
			checkBearer(t, guest.handler, bearerRequest(route.method, base+route.path, secret, body), status, nil)
		}
	}
	for _, untrusted := range []string{"", "https://example.invalid"} {
		r := httptest.NewRequest("POST", origin+base+list+"/1/restore", strings.NewReader(`{"Revision":2}`))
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
