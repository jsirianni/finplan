package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"finplan/internal/finance"
	"finplan/internal/storage"
)

const origin = "https://plans.example"

type fixture struct{ login string }

func (f fixture) LoginURL(state, _, _ string) string {
	return f.login + "?state=" + state
}

func (f fixture) Verify(_ context.Context, code, nonce, verifier string) (Identity, error) {
	if code == "bad" || nonce == "" || verifier == "" {
		return Identity{}, errors.New("private provider response")
	}
	if code == "empty" {
		return Identity{}, nil
	}
	return Identity{"fixture", "test", code, code + "@example.test"}, nil
}

type client struct {
	t       *testing.T
	handler http.Handler
	cookie  *http.Cookie
	view    string
}

func testServer(t *testing.T) *hosted {
	db, err := storage.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	u, _ := url.Parse(origin)
	return &hosted{store: db, origin: *u, provider: fixture{"https://id.example/login"}, now: time.Now, ttl: time.Hour,
		pending: make(map[string]pending), sessions: make(map[string]session)}
}

func (c client) request(method, path string, payload any, status int) *httptest.ResponseRecorder {
	c.t.Helper()
	b, _ := json.Marshal(payload)
	r := httptest.NewRequest(method, origin+path, bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", origin)
	r.Header.Set("X-Finplan-View", c.view)
	if strings.HasPrefix(path, Callback) {
		r.Header.Set("Sec-Fetch-Site", "cross-site")
		r.Header.Set("Origin", "https://id.example")
	}
	if c.cookie != nil {
		r.AddCookie(c.cookie)
	}
	w := httptest.NewRecorder()
	c.handler.ServeHTTP(w, r)
	if w.Code != status {
		c.t.Fatalf("%s %s got %d expected %d %.200s", method, path, w.Code, status, w.Body.String())
	}
	return w
}

func (c client) api(method, path string, payload any, status int, result any) {
	c.t.Helper()
	w := c.request(method, "/api/v1/"+path, payload, status)
	if result != nil {
		if err := json.Unmarshal(w.Body.Bytes(), result); err != nil {
			c.t.Fatal(err)
		}
	}
	if status == 404 && w.Body.String() != "{\"error\":\"plan not found\"}\n" {
		c.t.Fatal(w.Body.String())
	}
}

func (c client) start() (client, string) {
	w := c.request("GET", "/auth/login", nil, 302)
	u, err := url.Parse(w.Header().Get("Location"))
	if err != nil || u.Query().Get("state") == "" {
		c.t.Fatal("state")
	}
	c.cookie = w.Result().Cookies()[0]
	if !c.cookie.HttpOnly || !c.cookie.Secure || c.cookie.SameSite != http.SameSiteLaxMode || c.cookie.MaxAge != 300 || c.cookie.Path != "/" || c.cookie.Name != "__Host-finplan-flow" {
		c.t.Fatal("flow cookie")
	}
	return c, Callback + "?state=" + u.Query().Get("state") + "&code="
}

func (c client) login(name string) client {
	flow, callback := c.start()
	w := flow.request("GET", callback+name, nil, 200)
	cookies := w.Result().Cookies()
	if len(cookies) != 2 || cookies[0].MaxAge >= 0 {
		c.t.Fatal("expected flow deletion")
	}
	c.cookie = cookies[1]
	if !c.cookie.HttpOnly || !c.cookie.Secure || c.cookie.SameSite != http.SameSiteLaxMode || c.cookie.Path != "/" || c.cookie.MaxAge != 3600 || c.cookie.Name != "__Host-finplan-session" {
		c.t.Fatal("session cookie")
	}
	var info sessionInfo
	c.api("GET", "session", nil, 200, &info)
	if info.Label != name+"@example.test" || info.View == "" || info.View == c.cookie.Value {
		c.t.Fatal("wrong account")
	}
	c.view = info.View
	flow.request("GET", callback+name, nil, 400)
	return c
}

func TestLogin(t *testing.T) {
	h := testServer(t)
	c := client{t: t, handler: boundary(h.serve)}
	w := c.request("GET", "/", nil, 200)
	if strings.Contains(w.Body.String(), "workspace") || !strings.Contains(w.Body.String(), "Sign in with Google") {
		t.Fatal("anonymous UI")
	}
	c.request("GET", "/style.css", nil, 200)
	for _, path := range []string{"/app.js", "/api/v1/session", "/api/v1/plans", "/api/v1/preferences", "/api/v1/benefit"} {
		c.request("GET", path, nil, 401)
	}
	for _, path := range []string{"plans", "project", "logout"} {
		c.api("POST", path, nil, 401, nil)
	}
	c.request("POST", Callback, nil, 403)
	c.request("GET", Callback+"/extra", nil, 403)
	c.request("GET", Callback+"?code=alice&state=invalid", nil, 400)
	for _, suffix := range []string{"", "alice&state=extra", "alice&code=bob", "alice&error=denied", "%XX"} {
		flow, cb := c.start()
		flow.request("GET", cb+suffix, nil, 400)
	}
	flow, cb := c.start()
	c.request("GET", cb+"alice", nil, 400)
	flow.request("GET", Callback+"?state=wrong&code=alice", nil, 400)
	flow, cb = c.start()
	if strings.Contains(flow.request("GET", cb+"bad", nil, 401).Body.String(), "private") {
		t.Fatal("provider error leaked")
	}
	flow, cb = c.start()
	flow.request("GET", cb+"empty", nil, 500)
	flow, cb = c.start()
	h.now = func() time.Time { return time.Now().Add(6 * time.Minute) }
	flow.request("GET", cb+"alice", nil, 400)
	h.now = time.Now
	a := c.login("alice")
	a.request("GET", "/", nil, 200)
	for _, tc := range []struct{ host, origin, site string }{
		{"plans.example", "", "same-origin"}, {"plans.example", "https://other.example", "same-site"}, {"plans.example", origin, "cross-site"}, {"wrong.example", origin, "same-origin"},
	} {
		req := httptest.NewRequest("POST", origin+"/api/v1/logout", nil)
		req.Host = tc.host
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("Sec-Fetch-Site", tc.site)
		req.Header.Set("X-Finplan-View", a.view)
		req.AddCookie(a.cookie)
		w := httptest.NewRecorder()
		c.handler.ServeHTTP(w, req)
		if w.Code != 403 {
			t.Fatal(tc, w.Code)
		}
	}
	stale := a
	stale.view = "another-tab"
	stale.api("POST", "plans", map[string]string{"Name": "Stale"}, 401, nil)
	stale.api("POST", "logout", nil, 401, nil)
	w = a.request("POST", "/api/v1/logout", nil, 204)
	if w.Result().Cookies()[0].MaxAge >= 0 {
		t.Fatal("logout cookie")
	}
	a.api("GET", "plans", nil, 401, nil)
	a = c.login("alice")
	h.now = func() time.Time { return time.Now().Add(time.Hour) }
	a.api("GET", "plans", nil, 401, nil)
	for i := range 4096 {
		h.pending[string(rune(i+1))] = pending{expires: h.now().Add(loginTTL)}
	}
	c.request("GET", "/auth/login", nil, 429)
}

func TestOwnership(t *testing.T) {
	h := testServer(t)
	anonymous := client{t: t, handler: boundary(h.serve)}
	a, b := anonymous.login("alice"), anonymous.login("bob")
	var private finance.Plan
	a.api("POST", "plans", map[string]string{"Name": "Private plan"}, 200, &private)
	settings := storage.Preferences{Selected: private.ID, Theme: "dark", Real: true}
	a.api("PUT", "preferences", settings, 200, nil)
	var before, after storage.Preferences
	b.api("GET", "preferences", nil, 200, &before)
	var plans []storage.Summary
	b.api("GET", "plans", nil, 200, &plans)
	if len(plans) != 1 || plans[0].Name != "Baseline" || plans[0].ID != before.Selected || before.Theme != "light" || before.Real {
		t.Fatal(plans, before)
	}
	path := "plans/" + private.ID
	b.api("GET", path, nil, 404, nil)
	b.api("GET", "plans/unknown", nil, 404, nil)
	b.api("POST", path+"/duplicate", map[string]string{"Name": "Copy"}, 404, nil)
	changed := private
	changed.Name = "Renamed"
	changed.Spending++
	b.api("PUT", path, changed, 404, nil)
	changed.Revision++
	b.api("PUT", path, changed, 404, nil)
	b.api("PUT", "preferences", settings, 404, nil)
	b.api("DELETE", path, nil, 404, nil)
	for _, key := range []string{"Owner", "owner_id", "OwnerID"} {
		forged := map[string]string{"Name": "mine", key: "alice"}
		b.api("POST", "plans", forged, 400, nil)
		b.api("PUT", "plans/"+before.Selected, forged, 400, nil)
		b.api("PUT", "preferences", forged, 400, nil)
		b.api("POST", "plans/"+before.Selected+"/duplicate", forged, 400, nil)
	}
	b.api("GET", "preferences", nil, 200, &after)
	if after != before {
		t.Fatal("rejected request changed preferences")
	}
	b.api("GET", "plans", nil, 200, &plans)
	if len(plans) != 1 {
		t.Fatal(plans)
	}
	var mine, duplicate finance.Plan
	b.api("POST", "plans", map[string]string{"Name": "Mine"}, 200, &mine)
	b.api("POST", "plans/"+mine.ID+"/duplicate", map[string]string{"Name": "Copy"}, 200, &duplicate)
	duplicate.Name = "Updated"
	b.api("PUT", "plans/"+duplicate.ID, duplicate, 200, nil)
	b.api("DELETE", "plans/"+duplicate.ID, nil, 204, nil)
	b.api("PUT", "preferences", before, 200, nil)
	again := anonymous.login("alice")
	var got finance.Plan
	again.api("GET", path, nil, 200, &got)
	again.api("GET", "preferences", nil, 200, &after)
	again.api("GET", "plans", nil, 200, &plans)
	if !reflect.DeepEqual(got, private) || after != settings || len(plans) != 2 {
		t.Fatal("owner's data changed")
	}
}

func TestLoopbackProvider(t *testing.T) {
	h := testServer(t)
	u, _ := url.Parse("http://127.0.0.1:9345")
	local := Hosted(h.store, *u, time.Hour, h.provider)
	w := httptest.NewRecorder()
	local.ServeHTTP(w, httptest.NewRequest("GET", u.String()+"/auth/login", nil))
	c := w.Result().Cookies()[0]
	if c.Secure || c.Name != "finplan-flow" || !c.HttpOnly {
		t.Fatal("loopback cookie")
	}
}
