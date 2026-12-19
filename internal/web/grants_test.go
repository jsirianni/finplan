package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"finplan/internal/finance"
	"finplan/internal/storage"
)

// Keep the HTTP oracle independent of the policy, its parser and OpenAPI.
type grantCase struct {
	pattern, id, required string
}

var grantCases = []grantCase{
	{"GET /api/v1/plans", "listPlans", "plans:read"},
	{"GET /api/v1/plans/{id}", "getPlan", "plans:read"},
	{"GET /api/v1/preferences", "getPreferences", "preferences:read"},
	{"GET /api/v1/benefit", "estimateBenefit", "projections:run"},
	{"POST /api/v1/project", "projectPlan", "projections:run"},
	{"PUT /api/v1/plans/{id}", "savePlan", "plans:write"},
	{"POST /api/v1/plans", "createPlan", "plans:write preferences:write"},
	{"POST /api/v1/plans/{id}/duplicate", "duplicatePlan", "plans:read plans:write preferences:write"},
	{"PUT /api/v1/preferences", "savePreferences", "preferences:write"},
	{"DELETE /api/v1/plans/{id}", "deletePlan", "plans:delete preferences:write"},
}

func (c grantCase) methods() []string {
	method, _, _ := strings.Cut(c.pattern, " ")
	if method == "GET" {
		return []string{"GET", "HEAD"}
	}
	return []string{method}
}

func (c grantCase) allowed(grants []string) bool {
	for _, name := range strings.Fields(c.required) {
		if !slices.Contains(grants, name) {
			return false
		}
	}
	return true
}

type registrations []string

func (r *registrations) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	*r = append(*r, pattern)
}

func TestBearerPolicyInventory(t *testing.T) {
	var routes registrations
	dataRoutes(&routes, nil)
	var source map[string]operation
	readSource(t, "openapi/operations.json", &source)
	var doc struct {
		Paths map[string]map[string]operation
	}
	raw, err := files.ReadFile("static/openapi.json")
	if err != nil || json.Unmarshal(raw, &doc) != nil {
		t.Fatal("invalid generated document")
	}
	documented := map[string]string{}
	ids := map[string]bool{}
	for path, item := range doc.Paths {
		for method, op := range item {
			pattern := strings.ToUpper(method) + " " + path
			if op.ID == "" || ids[op.ID] || source[pattern].ID != op.ID {
				t.Fatalf("invalid operation ID for %s", pattern)
			}
			ids[op.ID] = true
			for _, security := range op.Security {
				if _, ok := security["BearerAuth"]; ok {
					documented[pattern] = op.ID
				}
			}
		}
	}
	registered := map[string]bool{}
	for _, pattern := range routes {
		method, path, ok := strings.Cut(pattern, " ")
		if !ok || !strings.HasPrefix(path, base) || !slices.Contains([]string{"GET", "POST", "PUT", "DELETE"}, method) || registered[pattern] {
			t.Fatalf("unexpected or duplicate data registration %q", pattern)
		}
		registered[pattern] = true
		if policy, ok := bearerPolicy[pattern]; !ok || !policy.need.Valid() || string(policy.op) != documented[pattern] {
			t.Fatalf("missing or invalid bearer policy for %s", pattern)
		}
	}
	tested := map[string]bool{}
	for _, c := range grantCases {
		if !registered[c.pattern] || c.id == "" || documented[c.pattern] != c.id || len(strings.Fields(c.required)) == 0 {
			t.Fatalf("unregistered or undocumented case %s", c.pattern)
		}
		_, path, _ := strings.Cut(c.pattern, " ")
		for _, method := range c.methods() {
			key := method + " " + path
			if tested[key] {
				t.Fatalf("duplicate method or alias %s", key)
			}
			tested[key] = true
		}
		for _, name := range strings.Fields(c.required) {
			if !slices.Contains(allGrantNames, name) {
				t.Fatalf("unknown test grant %q", name)
			}
		}
	}
	if len(routes) != len(grantCases) || len(routes) != len(bearerPolicy) || len(routes) != len(documented) {
		t.Fatalf("registrations %d, cases %d, policies %d, documented bearer operations %d must agree", len(routes), len(grantCases), len(bearerPolicy), len(documented))
	}
	if len(grantNames) != 6 || len(allGrantNames) != 6 {
		t.Fatal("review the grant matrix")
	}
	for i, name := range allGrantNames {
		if grantNames[i].name != name || grantNames[i].bit != 1<<i {
			t.Fatalf("grant %q changed order or meaning", name)
		}
	}
}

func TestBearerPolicyDefaultDeny(t *testing.T) {
	calls := 0
	next := func(w http.ResponseWriter, _ *http.Request) { calls++; w.WriteHeader(204) }
	mux := http.NewServeMux()
	routes := bearerRoutes{mux, 63}
	routes.HandleFunc("GET "+base+"future", next)
	routes.HandleFunc("GET "+base+"plans", next)
	for _, handler := range []http.Handler{mux, authorizeKey(63, 0, next), authorizeKey(255, 1, next), authorizeKey(63, 64, next)} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", base+"future", nil))
		if w.Code != 403 || w.Body.String() != deniedMessage || calls != 0 {
			t.Fatal("unmapped or invalid policy passed")
		}
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", base+"plans", nil))
	if w.Code != 204 || calls != 1 {
		t.Fatal("mapped operation did not run")
	}
}

const deniedMessage = "insufficient API key permissions\n"

type ownerState struct {
	list  []storage.Summary
	plans map[string]finance.Plan
	prefs storage.Preferences
}

func snapshotOwner(t *testing.T, owner *storage.Store) ownerState {
	t.Helper()
	ctx := t.Context()
	list, err := owner.ListPage(ctx, 0)
	if err != nil || len(list) >= storage.PageSize {
		t.Fatal("incomplete fixture list", err)
	}
	prefs, err := owner.Preferences(ctx)
	if err != nil {
		t.Fatal(err)
	}
	plans := make(map[string]finance.Plan, len(list))
	for _, s := range list {
		p, err := owner.Get(ctx, s.ID)
		if err != nil || p.Revision != s.Revision || p.Name != s.Name {
			t.Fatal("invalid fixture", err)
		}
		plans[s.ID] = p
	}
	return ownerState{list, plans, prefs}
}

func (c grantCase) request(method, secret string, p finance.Plan) *http.Request {
	_, path, _ := strings.Cut(c.pattern, " ")
	path = strings.ReplaceAll(path, "{id}", p.ID)
	var body any
	switch c.id {
	case "createPlan", "duplicatePlan":
		body = map[string]string{"Name": c.id}
	case "savePlan", "projectPlan":
		p.Spending++
		body = p
		if c.id == "projectPlan" {
			path += "?real=true"
		}
	case "savePreferences":
		body = storage.Preferences{Selected: p.ID, Theme: "dark", Real: true}
	case "estimateBenefit":
		path += "?age=67&years=30&earnings=5000000"
	case "listPlans", "getPlan", "getPreferences", "deletePlan":
	default:
		panic("missing request for " + c.id)
	}
	return bearerRequest(method, path, secret, body)
}

func (c grantCase) success(t *testing.T, w *httptest.ResponseRecorder, before, after ownerState, p finance.Plan) {
	t.Helper()
	var want any
	// Apply only the expected changes to the independent pre-request snapshot.
	switch c.id {
	case "listPlans":
		want = before.list
	case "getPlan":
		want = p
	case "getPreferences":
		want = before.prefs
	case "estimateBenefit":
		want = struct{ Amount int64 }{finance.EstimateBenefit(5000000, 30, 67)}
	case "projectPlan":
		p.Spending++
		result, err := finance.ProjectContext(t.Context(), p)
		if err != nil || result.TodayContext(t.Context(), p.Inflation) != nil {
			t.Fatal("bad preview fixture")
		}
		want = result
	case "savePlan":
		if before.prefs.Selected == p.ID {
			t.Fatal("save fixture must be inactive")
		}
		p.Spending++
		p.Revision++
		before.plans[p.ID] = p
		want = p
	case "createPlan", "duplicatePlan":
		var created finance.Plan
		if json.Unmarshal(w.Body.Bytes(), &created) != nil || created.ID == "" || before.plans[created.ID].ID != "" {
			t.Fatal("expected new identity")
		}
		if c.id == "createPlan" {
			p = finance.Default(p.Year)
		}
		p.Name, p.ID, p.Revision = c.id, created.ID, 1
		before.plans[p.ID] = p
		before.prefs.Selected = p.ID
		want = p
	case "savePreferences":
		before.prefs = storage.Preferences{Selected: p.ID, Theme: "dark", Real: true}
		want = before.prefs
	case "deletePlan":
		delete(before.plans, p.ID)
		if before.prefs.Selected == p.ID {
			for _, entry := range before.list {
				if entry.ID != p.ID {
					before.prefs.Selected = entry.ID
					break
				}
			}
		}
		if w.Body.Len() != 0 {
			t.Fatal("unexpected delete response")
		}
	default:
		t.Fatal("missing success assertion", c.id)
	}
	if want != nil {
		data, err := json.Marshal(want)
		if err != nil || !bytes.Equal(bytes.TrimSpace(w.Body.Bytes()), data) {
			t.Fatal("wrong response for", c.id)
		}
	}
	if before.prefs != after.prefs || !reflect.DeepEqual(before.plans, after.plans) {
		t.Fatal("unexpected saved state after", c.id)
	}
}

func TestBearerGrantMatrix(t *testing.T) {
	h := testServer(t)
	anon := client{t: t, handler: boundary(h.serve)}
	allowed, denied := 0, 0
	for mask := range 64 {
		grants := []string{}
		for i, name := range allGrantNames {
			if mask&(1<<i) != 0 {
				grants = append(grants, name)
			}
		}
		c := anon.login(fmt.Sprintf("owner%d", mask))
		owner := h.sessions[c.cookie.Value].owner
		handler := c.handler
		var secret string
		if mask == 0 {
			// An empty credential cannot be issued. Exercise the same route
			// wrappers directly to verify default denial on all 14 methods.
			mux := http.NewServeMux()
			dataRoutes(bearerRoutes{mux, 0}, owner)
			handler = boundary(mux.ServeHTTP)
		} else {
			key := issueWith(t, c, "Test", grants)
			secret = key.Secret
			var keys []listedKey
			c.api("GET", "api-keys", nil, 200, &keys)
			if !reflect.DeepEqual(keys, []listedKey{key.listedKey}) {
				t.Fatalf("mask %d did not round-trip", mask)
			}
		}
		initial := snapshotOwner(t, owner)
		id := initial.prefs.Selected
		source := initial.plans[id]
		source.Assets[0].Amount = 987654
		source.Liabilities = []finance.Liability{{Name: "Car", Type: "loan", Amount: 10000, Start: source.Year, Duration: 2, Rate: 300}}
		if _, err := owner.Save(t.Context(), source); err != nil {
			t.Fatal(err)
		}
		if _, err := owner.Create(t.Context(), "Fallback"); err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		var want []string
		for _, tc := range grantCases {
			for _, method := range tc.methods() {
				before := snapshotOwner(t, owner)
				p := before.plans[id]
				r := tc.request(method, secret, p)
				status := 403
				if tc.allowed(grants) {
					status = 200
					if tc.id == "deletePlan" {
						status = 204
					}
					allowed++
				} else {
					denied++
				}
				w := checkBearer(t, handler, r, status, nil)
				want = append(want, fmt.Sprintf("%s %d", tc.id, status))
				caseID := method + " " + tc.id
				if r.Pattern != tc.pattern || r.Method != method || seen[caseID] {
					t.Fatalf("unexpected or repeated route for %s", caseID)
				}
				seen[caseID] = true
				after := snapshotOwner(t, owner)
				if status == 403 {
					if w.Body.String() != deniedMessage || w.Header().Get("Retry-After") != "" || !reflect.DeepEqual(before, after) {
						t.Fatalf("unsafe denial for %s mask %d", caseID, mask)
					}
				} else {
					tc.success(t, w, before, after, p)
				}
			}
		}
		events, _, err := owner.APIKeyActivityPage(t.Context(), "")
		if err != nil || mask == 0 && len(events) != 0 || mask != 0 && len(events) != 15 {
			t.Fatalf("mask %d events %d: %v", mask, len(events), err)
		}
		if mask != 0 {
			for i, event := range events[:14] {
				if event.OperationID == nil || event.Status == nil || fmt.Sprintf("%s %d", *event.OperationID, *event.Status) != want[13-i] {
					t.Fatalf("mask %d wrong event %d", mask, i)
				}
			}
		}
		if len(seen) != 14 {
			t.Fatalf("incomplete matrix for mask %d", mask)
		}
	}
	if allowed != 392 || denied != 504 {
		t.Fatalf("got %d successes, %d denials", allowed, denied)
	}
}
