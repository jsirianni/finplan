package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"finplan/internal/finance"
	"finplan/internal/storage"
	"finplan/internal/testutil"
)

func TestActivityAccess(t *testing.T) {
	h := testServer(t)
	anon := client{t: t, handler: boundary(h.serve)}
	a, b := anon.login("alice"), anon.login("bob")
	const path = base + "api-key-activity"
	anon.request("GET", path, nil, 401)
	wrong := a
	wrong.view = b.view
	wrong.request("GET", path, nil, 401)
	for _, q := range []string{"?owner=bob", "?cursor", "?cursor=foo&cursor=bar", "?cursor=bad%", "?cursor=x", "?cursor=foo&extra=x"} {
		a.request("GET", path+q, nil, 400)
	}
	k := issueWith(t, a, "PRIVATE", []string{"plans:read"})
	for range 10 {
		checkBearer(t, a.handler, bearerRequest(t.Context(), "GET", path, "bad", nil), 401, nil)
	}
	for _, tc := range []struct {
		target string
		status int
	}{
		{path, 403}, {base + "plans/PRIVATE?token=PRIVATE", 404}, {base + "plans?offset=x", 400}, {base + "plans", 200},
	} {
		checkBearer(t, a.handler, bearerRequest(t.Context(), "GET", tc.target, k.Secret, nil), tc.status, nil)
	}
	a.api("DELETE", "api-keys/"+k.ID, nil, 204, nil)
	w := a.request("GET", path, nil, 200)
	var page struct {
		Items      []map[string]any
		NextCursor *string
	}
	if json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Items) != 6 || page.NextCursor != nil || strings.Contains(w.Body.String(), "PRIVATE") || strings.Contains(w.Body.String(), k.Secret) || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("unsafe owner activity")
	}
	for _, item := range page.Items {
		if len(item) != 7 || item["KeyID"] != k.ID {
			t.Fatal("wrong activity fields")
		}
		switch item["Status"] {
		case float64(403):
			if item["OperationID"] != nil || item["Route"] != nil || item["Outcome"] != "denied" {
				t.Fatal("fallback")
			}
		case float64(404):
			if item["Route"] != "GET "+base+"plans/{id}" || item["Outcome"] != "failed" {
				t.Fatal("template")
			}
		}
	}
	if strings.TrimSpace(b.request("GET", path, nil, 200).Body.String()) != `{"Items":[],"NextCursor":null}` {
		t.Fatal("other owner")
	}
}

func TestActivityUnavailable(t *testing.T) {
	h := testServer(t)
	file := filepath.Join(t.TempDir(), "missing.db")
	db, err := storage.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, db)
	h.store = db
	var warnings []string
	h.maintenance.report = func(name string, _ ...any) { warnings = append(warnings, name) }
	c := client{t: t, handler: boundary(h.serve)}.login("alice")
	key := issue(t, c, "name")
	owner := h.sessions[c.cookie.Value].owner
	before := snapshotOwner(t, owner)
	raw, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, raw)
	if _, err = raw.ExecContext(t.Context(), "DROP TABLE api_key_activity"); err != nil {
		t.Fatal(err)
	}
	h.maintenance.next = time.Time{}
	checkBearer(t, c.handler, bearerRequest(t.Context(), "POST", base+"plans", key.Secret, map[string]string{"Name": "lost"}), 500, nil)
	checkBearer(t, c.handler, bearerRequest(t.Context(), "GET", base+"plans", key.Secret, nil), 200, nil)
	checkBearer(t, c.handler, bearerRequest(t.Context(), "DELETE", base+"api-keys/"+key.ID, key.Secret, nil), 403, nil)
	c.request("GET", base+"api-key-activity", nil, 500)
	if !reflect.DeepEqual(before, snapshotOwner(t, owner)) || !reflect.DeepEqual(warnings, []string{"activity_unavailable", "cleanup_failed"}) {
		t.Fatal("failure policy", warnings)
	}
	c.api("DELETE", "api-keys/"+key.ID, nil, 204, nil)
}

func TestActivityDelivery(t *testing.T) {
	h := testServer(t)
	c := client{t: t, handler: boundary(h.serve)}.login("alice")
	key := issue(t, c, "name")
	scoped, _, err := h.store.ForAPIKey(t.Context(), key.Secret)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	r := httptest.NewRequestWithContext(ctx, "POST", base+"plans", nil)
	w := httptest.NewRecorder()
	h.maintenance.sweep.Lock()
	h.dispatch(w, r, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a := w.(*activityWriter)
		a.op, a.matched = storage.CreatePlan, true
		endpoint(func(r *http.Request) (any, error) {
			p, err := scoped.Create(r.Context(), "committed")
			cancel()
			return p, err
		})(w, r)
	}), scoped, time.Now())
	h.maintenance.sweep.Unlock()
	events, _, err := scoped.APIKeyActivityPage(t.Context(), "")
	if err != nil || w.Code != 408 || len(events) != 2 || *events[0].Status != 200 {
		t.Fatal("commit obscured by cancellation")
	}
	ctx2, stop := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer stop()
	h.dispatch(httptest.NewRecorder(), r.WithContext(ctx2), http.NotFoundHandler(), nil, time.Now())
	h.maintenance.failure(storage.ErrCommitUnknown)
	h.maintenance.failure(storage.ErrActivityInvariant)
}

func TestBearerStalledResponse(t *testing.T) {
	h := testServer(t)
	c := client{t: t, handler: boundary(h.serve)}.login("alice")
	key := issue(t, c, "test")
	started, release := make(chan struct{}, 1), make(chan struct{})
	done := make(chan struct{})
	defer func() { close(release); <-done }()
	go func() {
		defer close(done)
		w := heldResponse{httptest.NewRecorder(), started, release}
		c.handler.ServeHTTP(w, bearerRequest(t.Context(), "POST", base+"project", key.Secret, finance.Default(2026)))
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("projection blocked")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := h.store.List(ctx); err != nil {
		t.Fatal("held connection during response", err)
	}
}

func TestActivityCursorHTTP(t *testing.T) {
	h := testServer(t)
	c := client{t: t, handler: boundary(h.serve)}.login("alice")
	key := issue(t, c, "test")
	for range 100 {
		checkBearer(t, c.handler, bearerRequest(t.Context(), "GET", base+"preferences", key.Secret, nil), 200, nil)
	}
	var first, last struct {
		Items      []activityItem
		NextCursor *string
	}
	c.api("GET", "api-key-activity", nil, 200, &first)
	if len(first.Items) != 100 || first.NextCursor == nil {
		t.Fatal("activity cursor missing")
	}
	c.api("GET", "api-key-activity?cursor="+*first.NextCursor, nil, 200, &last)
	if len(last.Items) != 1 || last.NextCursor != nil || last.Items[0].Type != "issued" {
		t.Fatal("lost issuance")
	}
}

func TestExpiredVerifierWriteFailure(t *testing.T) {
	h := testServer(t)
	file := filepath.Join(t.TempDir(), "expired.db")
	db, err := storage.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, db)
	now := time.Now().UTC()
	h.store = db.WithKeyClock(func() time.Time { return now })
	var warnings []string
	h.maintenance.report = func(category string, _ ...any) { warnings = append(warnings, category) }
	c := client{t: t, handler: boundary(h.serve)}.login("alice")
	key := issue(t, c, "trial")
	raw, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, raw)
	if _, err = raw.ExecContext(t.Context(), `CREATE TRIGGER stop BEFORE UPDATE OF verifier ON api_keys
 BEGIN SELECT RAISE(ABORT,'PRIVATE'); END`); err != nil {
		t.Fatal(err)
	}
	now = key.ExpiresAt
	deny := func(secret string) {
		t.Helper()
		w := checkBearer(t, c.handler, bearerRequest(t.Context(), "GET", base+"plans", secret, nil), 401, nil)
		if w.Body.String() != "invalid API key\n" {
			t.Fatal("credential details exposed")
		}
	}
	deny("unknown")
	if len(warnings) != 0 {
		t.Fatal("unknown credential attempted maintenance")
	}
	deny(key.Secret)
	if !reflect.DeepEqual(warnings, []string{"cleanup_failed"}) {
		t.Fatal("missing retirement warning")
	}
	if _, err = raw.ExecContext(t.Context(), "DROP TRIGGER stop"); err != nil {
		t.Fatal(err)
	}
	deny(key.Secret)
	now = now.Add(-time.Millisecond)
	deny(key.Secret)
	var page struct{ Items []activityItem }
	c.api("GET", "api-key-activity", nil, 200, &page)
	if len(page.Items) != 2 || page.Items[0].Type != "expired" {
		t.Fatal("rejected requests changed activity")
	}
}
