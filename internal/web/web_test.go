package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"finplan/internal/finance"
	"finplan/internal/pgtest"
	"finplan/internal/storage"
	"finplan/internal/testutil"
)

func TestPlans(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		db, err := storage.Open(":memory:")
		testPlans(t, db, err)
	})
	t.Run("postgres", func(t *testing.T) {
		db, err := storage.OpenPostgres(pgtest.URL(t))
		testPlans(t, db, err)
	})
}

func testPlans(t *testing.T, db *storage.Store, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, db)
	app := New(db, 8080)
	call := func(method, path string, payload any, status int, output any) {
		t.Helper()
		b, _ := json.Marshal(payload)
		if s, ok := payload.(string); ok {
			b = []byte(s)
		}
		req := httptest.NewRequestWithContext(t.Context(), method, "http://127.0.0.1:8080/api/v1/"+path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://127.0.0.1:8080")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s: got %d, wanted %d: %.300s", method, path, w.Code, status, w.Body.String())
		}
		if output != nil {
			if err := json.Unmarshal(w.Body.Bytes(), output); err != nil {
				t.Fatal(err)
			}
		}
	}
	call("GET", "session", nil, 200, nil)
	var plans []storage.Summary
	call("GET", "plans", nil, 200, &plans)
	if len(plans) != 1 {
		t.Fatal(plans)
	}
	var p finance.Plan
	call("POST", "plans", map[string]string{"Name": "Test"}, 200, &p)
	path := "plans/" + p.ID
	p.People[0].Income = 10_000_000
	p.Spending = 5_000_000
	p.LifeAge = 35
	var updated finance.Plan
	call("PUT", path, p, 200, &updated)
	call("PUT", path, p, 409, nil)
	call("PUT", "plans/bad", p, 400, nil)
	call("GET", path, nil, 200, &p)
	if p.Revision != updated.Revision || p.Spending != 5_000_000 {
		t.Fatal(p)
	}
	var x finance.Projection
	call("POST", "project", p, 200, &x)
	if len(x.Rows) != 4 || x.Rows[1].Assets != 5_000_000 {
		t.Fatal(x)
	}
	call("POST", "project?real=true", p, 200, &x)
	if x.Rows[1].Assets != 4_854_369 {
		t.Fatal(x)
	}
	var duplicate finance.Plan
	call("POST", path+"/duplicate", map[string]string{"Name": "What if"}, 200, &duplicate)
	if duplicate.ID == p.ID || duplicate.Spending != p.Spending {
		t.Fatal(duplicate)
	}
	var prefs storage.Preferences
	call("GET", "preferences", nil, 200, &prefs)
	if prefs.Selected != duplicate.ID {
		t.Fatal(prefs)
	}
	prefs.Theme = "dark"
	prefs.Real = true
	prefs.Selected = p.ID
	call("PUT", "preferences", prefs, 200, nil)
	call("DELETE", "plans/"+duplicate.ID, nil, 204, nil)
	call("GET", "plans/"+duplicate.ID, nil, 404, nil)
	call("POST", "plans", "{}{}", 400, nil)
	call("POST", "plans", "{", 400, nil)
	call("POST", "plans", map[string]int{"Unknown": 0}, 400, nil)
	call("POST", "plans", strings.Repeat(" ", 1<<20)+"{}", 400, nil)
	p.People = nil
	call("PUT", path, p, 400, nil)
	call("POST", "project", p, 400, nil)
	var ssa struct{ Amount int64 }
	call("GET", "benefit?earnings=1000000&years=35&age=67", nil, 200, &ssa)
	if ssa.Amount != 900000 {
		t.Fatal(ssa)
	}
	call("GET", "benefit?age=60", nil, 400, nil)
	testutil.Close(t, db)
	call("GET", "plans", nil, 500, nil)
}

func TestBrowserBoundary(t *testing.T) {
	app := New(nil, 8080)
	for _, path := range []string{"/", "/app.js", "/style.css"} {
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "http://localhost:8080"+path, nil))
		if w.Code != 200 || w.Body.Len() == 0 || w.Header().Get("Content-Security-Policy") == "" {
			t.Fatal(path, w.Code)
		}
	}
	for _, test := range []struct{ host, origin, site string }{
		{"evil.invalid:8080", "", ""}, {"localhost:8080", "http://untrusted.invalid", ""}, {"127.0.0.1:8080", "", "cross-site"},
	} {
		req := httptest.NewRequestWithContext(t.Context(), "POST", "http://"+test.host+"/api/v1/plans", nil)
		req.Header.Set("Origin", test.origin)
		req.Header.Set("Sec-Fetch-Site", test.site)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != 403 {
			t.Fatal(w.Code)
		}
	}
}

func TestExpiredRequestCannotCreatePlan(t *testing.T) {
	db, err := storage.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, db)
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, "POST", "http://localhost:8080/api/v1/plans", strings.NewReader(`{"Name":"Abandoned"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	New(db, 8080).ServeHTTP(w, req)
	if w.Code != 504 || strings.TrimSpace(w.Body.String()) != `{"error":"Request timed out. Check saved state before retrying a write."}` {
		t.Fatalf("expired request returned %d %s", w.Code, w.Body)
	}
	plans, err := db.List(t.Context())
	if err != nil || len(plans) != 1 || plans[0].Name != "Baseline" {
		t.Fatal(plans, err)
	}
}

// Simulate the storage layer losing commit acknowledgement after it has
// persisted both the plan and its success event.
type unconfirmedCreate struct{ PlanStore }

func (s unconfirmedCreate) Create(ctx context.Context, name string) (finance.Plan, error) {
	if _, err := s.PlanStore.Create(ctx, name); err != nil {
		return finance.Plan{}, err
	}
	return finance.Plan{}, storage.ErrCommitUnknown
}

func TestLostCreateAcknowledgement(t *testing.T) {
	h := testServer(t)
	c := client{t: t, handler: boundary(h.serve)}.login("alice")
	key := issue(t, c, "integration")
	scoped, grants, err := h.store.ForAPIKey(t.Context(), key.Secret)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	dataRoutes(bearerRoutes{mux, grants}, unconfirmedCreate{scoped})
	r := bearerRequest(t.Context(), "POST", base+"plans", key.Secret, map[string]string{"Name": "committed"})
	w := httptest.NewRecorder()
	h.dispatch(w, r, mux, scoped, time.Now())
	if w.Code != 500 || strings.TrimSpace(w.Body.String()) != `{"error":"The change could not be confirmed. Check saved state before retrying."}` {
		t.Fatalf("unconfirmed create returned %d %s", w.Code, w.Body)
	}

	var plans []storage.Summary
	c.api("GET", "plans", nil, 200, &plans)
	if len(plans) != 2 || plans[1].Name != "committed" {
		t.Fatal("expected one new plan alongside Baseline")
	}
	var page struct{ Items []activityItem }
	c.api("GET", "api-key-activity", nil, 200, &page)
	if len(page.Items) != 2 || page.Items[1].Type != "issued" {
		t.Fatal("expected only issuance and one operation")
	}
	event := page.Items[0]
	if event.KeyID != key.ID || event.Type != "operation" || event.OperationID == nil || *event.OperationID != "createPlan" ||
		event.Outcome != "success" || event.Status == nil || *event.Status != 200 {
		t.Fatal("lost acknowledgement obscured the committed create")
	}
}
