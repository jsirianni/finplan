package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"finplan/internal/finance"
	"finplan/internal/storage"
	"finplan/internal/testutil"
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
	t.Helper()
	db, err := storage.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testutil.Close(t, db) })
	u, _ := url.Parse(origin)
	return &hosted{store: db, origin: *u, provider: fixture{"https://id.example/login"}, now: time.Now, ttl: time.Hour,
		pending: make(map[string]pending), sessions: make(map[string]session)}
}

func (c client) request(method, path string, payload any, status int) *httptest.ResponseRecorder {
	c.t.Helper()
	b, _ := json.Marshal(payload)
	r := httptest.NewRequestWithContext(c.t.Context(), method, origin+path, bytes.NewReader(b))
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
		c.t.Fatalf("%s %s got %d expected %d", method, path, w.Code, status)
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
	if len(cookies) != 1 {
		c.t.Fatal("expected only a session cookie")
	}
	c.cookie = cookies[0]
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

func TestMalformedLoginPeer(t *testing.T) {
	h := testServer(t)
	r := httptest.NewRequestWithContext(t.Context(), "GET", origin+"/auth/login", nil)
	r.RemoteAddr = "invalid-peer"
	if addr, ok := h.loginSource(r); ok || addr.IsValid() {
		t.Fatal("accepted invalid login peer")
	}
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
		req := httptest.NewRequestWithContext(t.Context(), "POST", origin+"/api/v1/logout", nil)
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
	for i := range maxPending {
		h.pending[string(rune(i+1))] = pending{expires: h.now().Add(loginTTL)}
	}
	c.request("GET", "/auth/login", nil, 429)
}

type pausedProvider struct {
	fixture
	started, resume chan struct{}
}

func (p pausedProvider) Verify(ctx context.Context, code, nonce, verifier string) (Identity, error) {
	close(p.started)
	<-p.resume
	return p.fixture.Verify(ctx, code, nonce, verifier)
}

func TestLogoutDuringVerification(t *testing.T) {
	h := testServer(t)
	c := client{t: t, handler: boundary(h.serve)}.login("alice")
	p := pausedProvider{fixture{"https://id.example/login"}, make(chan struct{}), make(chan struct{})}
	h.provider = p
	flow, cb := c.start()
	req := httptest.NewRequestWithContext(t.Context(), "GET", origin+cb+"bob", nil)
	req.AddCookie(c.cookie)
	req.AddCookie(flow.cookie)
	result := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.handler.ServeHTTP(result, req)
	}()
	resume := sync.OnceFunc(func() { close(p.resume) })
	defer func() { resume(); <-done }()
	select {
	case <-p.started:
	case <-done:
		t.Fatal("callback returned before verification")
	}
	// A duplicate callback must neither verify twice nor clear the cookie
	// that lets the other tab cancel the original callback.
	if w := flow.request("GET", cb+"bob", nil, 400); len(w.Result().Cookies()) != 0 {
		t.Fatal("duplicate callback changed cookies")
	}
	logout := httptest.NewRequestWithContext(t.Context(), "POST", origin+"/api/v1/logout", nil)
	logout.AddCookie(c.cookie)
	logout.AddCookie(flow.cookie)
	logout.Header.Set("Origin", origin)
	logout.Header.Set("X-Finplan-View", c.view)
	w := httptest.NewRecorder()
	c.handler.ServeHTTP(w, logout)
	if w.Code != 204 {
		t.Fatal("logout", w.Code)
	}
	resume()
	<-done
	if result.Code != 400 || len(h.sessions) != 0 || len(h.pending) != 0 {
		t.Fatal("cancelled callback", result.Code, len(h.sessions), len(h.pending))
	}
	for _, cookie := range result.Result().Cookies() {
		if cookie.Name == c.cookie.Name && cookie.MaxAge >= 0 {
			t.Fatal("issued session after logout")
		}
	}
	c.api("GET", "session", nil, 401, nil)
}

func TestSessionLifetime(t *testing.T) {
	h := testServer(t)
	now := time.Now()
	h.now = func() time.Time { return now }
	c := client{t: t, handler: boundary(h.serve)}.login("alice")
	now = now.Add(h.ttl - 1500*time.Millisecond)
	var info sessionInfo
	c.api("GET", "session", nil, 200, &info)
	if info.RemainingMS != 1500 {
		t.Fatal(info)
	}
	now = now.Add(1500 * time.Millisecond)
	c.api("GET", "session", nil, 401, nil)
}

func TestSignInAdmissionBySource(t *testing.T) {
	for _, tc := range []struct {
		name, source, same, neighbor string
	}{
		{"mapped IPv4", "192.0.2.10", "::ffff:192.0.2.10", "192.0.2.11"},
		// Flip the first host bit within the /64 and the last network bit
		// across it to catch a mask that's too wide or too narrow.
		{"native IPv6", "2001:db8:1234:4::1", "2001:db8:1234:4:8000::2", "2001:db8:1234:5::1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testSignInQuota(t, tc.source, tc.same, tc.neighbor)
		})
	}
}

func testSignInQuota(t *testing.T, a, same, neighbor string) {
	t.Helper()
	h := testServer(t)
	now := time.Now()
	h.now = func() time.Time { return now }
	h.loginProxy = netip.MustParseAddr("127.0.0.1")
	c := client{t: t, handler: boundary(h.serve)}
	session := c.login("alice")
	start := func(peer string, status int, values ...string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "GET", origin+"/auth/login", nil)
		r.TLS = nil
		r.RemoteAddr = peer + ":4321"
		r.Header.Set("X-Forwarded-For", "198.51.100.42")
		for _, v := range values {
			r.Header.Add("X-Finplan-Client-IP", v)
		}
		w := httptest.NewRecorder()
		c.handler.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatal(w.Code, status)
		}
		return w
	}
	const proxy = "127.0.0.1"
	start("192.0.2.9", 403, a)
	start(proxy, 403)
	start(proxy, 403, a, a)
	for _, invalid := range []string{"bad", "::", "fe80::1%eth0", "[2001:db8::1]:1234", a + ", " + neighbor} {
		start(proxy, 403, invalid)
	}
	first := start(proxy, 302, a)
	for i := 1; i < maxPendingPerSource; i++ {
		start(proxy, 302, a)
	}
	rejected := start(proxy, 429, same)
	if rejected.Body.String() != "too many pending logins\n" || len(rejected.Result().Cookies()) != 0 {
		t.Fatal("unexpected sign-in quota response")
	}
	start(proxy, 302, neighbor)
	session.api("GET", "session", nil, 200, nil)
	redirect, err := first.Result().Location()
	if err != nil {
		t.Fatal(err)
	}
	flow := c
	flow.cookie = first.Result().Cookies()[0]
	flow.request("GET", Callback+"?state="+redirect.Query().Get("state")+"&code=bob", nil, 200)
	start(proxy, 302, same)
	start(proxy, 429, a)
	now = now.Add(loginTTL)
	start(proxy, 302, same)
	session.api("GET", "session", nil, 200, nil)
	if len(h.pending) != 1 {
		t.Fatal("expired sign-ins retained")
	}
}

func TestBoundedSignIns(t *testing.T) {
	h := testServer(t)
	now := time.Now()
	h.now = func() time.Time { return now }
	anon := client{t: t, handler: boundary(h.serve)}
	c := anon.login("alice")
	for i := 1; i < maxSessions; i++ {
		h.sessions[strconv.Itoa(i)] = session{expires: now.Add(time.Hour)}
	}
	h.sessions["1"] = session{expires: now}
	h.pending["expired"] = pending{expires: now}
	// Requests between sweeps should leave unrelated expired entries alone.
	var wg sync.WaitGroup
	for _, path := range []string{"/auth/login", "/api/v1/session"} {
		wg.Go(func() {
			for i := range 100 {
				r := httptest.NewRequestWithContext(t.Context(), "GET", origin+path, nil)
				r.RemoteAddr = "192.0.2." + strconv.Itoa(i+1) + ":1234"
				r.AddCookie(c.cookie)
				w := httptest.NewRecorder()
				c.handler.ServeHTTP(w, r)
				if (path == "/auth/login" && w.Code != 302) || (path == "/api/v1/session" && w.Code != 200) {
					t.Errorf("%s returned %d", path, w.Code)
					return
				}
			}
		})
	}
	wg.Wait()
	flow, cb := anon.start()
	flow.request("GET", cb+"bob", nil, 429)
	if _, ok := h.pending["expired"]; !ok || len(h.sessions) != maxSessions {
		t.Fatal("unexpected sweep or session count")
	}
	c.api("GET", "session", nil, 200, nil)
	now = now.Add(time.Minute)
	anon.login("bob")
	if _, ok := h.pending["expired"]; ok || len(h.sessions) != maxSessions {
		t.Fatal("expired records were not reclaimed")
	}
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
	local.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", u.String()+"/auth/login", nil))
	c := w.Result().Cookies()[0]
	if c.Secure || c.Name != "finplan-flow" || !c.HttpOnly {
		t.Fatal("loopback cookie")
	}
}

func TestStaleCallbackKeepsCurrentLogin(t *testing.T) {
	h := testServer(t)
	anon := client{t: t, handler: boundary(h.serve)}
	first, old := anon.start()
	current, callback := first.start()
	// Both tabs now send the second cookie, even when returning with the first state.
	for _, path := range []string{old + "alice", callback + "bob&state=duplicate", Callback + "?code=alice", callback + "bob&state=%ZZ"} {
		w := current.request("GET", path, nil, 400)
		if len(w.Result().Cookies()) != 0 || len(h.pending) != 1 || len(h.sessions) != 0 {
			t.Fatal("unrelated response changed browser or login state")
		}
	}
	w := current.request("GET", callback+"bob", nil, 200)
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != h.cookieName("session") {
		t.Fatal("expected only a session cookie")
	}
	bob := anon
	bob.cookie = cookies[0]
	var info sessionInfo
	bob.api("GET", "session", nil, 200, &info)
	if info.Label != "bob@example.test" {
		t.Fatal("wrong account")
	}
	current.request("GET", callback+"bob", nil, 400)
	if len(h.sessions) != 1 || len(h.pending) != 0 {
		t.Fatal("callback replay")
	}

	denied, cb := anon.start()
	denied.request("GET", cb+"&error=access_denied", nil, 400)
	denied.request("GET", cb+"alice", nil, 400)
}

func TestSupersededCallbackCannotClearNewFlow(t *testing.T) {
	h := testServer(t)
	p := pausedProvider{fixture{"https://id.example/login"}, make(chan struct{}), make(chan struct{})}
	h.provider = p
	anon := client{t: t, handler: boundary(h.serve)}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	first, old := anon.start()
	jar.SetCookies(&h.origin, []*http.Cookie{first.cookie})
	req := httptest.NewRequestWithContext(t.Context(), "GET", origin+old+"alice", nil)
	for _, cookie := range jar.Cookies(&h.origin) {
		req.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		anon.handler.ServeHTTP(w, req)
	}()
	resume := sync.OnceFunc(func() { close(p.resume) })
	defer func() { resume(); <-done }()
	select {
	case <-p.started:
	case <-done:
		t.Fatal("first callback did not reach verification")
	}
	// Apply the newer tab's login response before the older callback arrives.
	current, callback := first.start()
	jar.SetCookies(&h.origin, []*http.Cookie{current.cookie})
	resume()
	<-done
	if w.Code != 400 {
		t.Fatal("superseded callback", w.Code)
	}
	jar.SetCookies(&h.origin, w.Result().Cookies())
	cookies := jar.Cookies(&h.origin)
	if len(cookies) != 1 || cookies[0].Value != current.cookie.Value {
		t.Fatal("late response lost the current flow cookie")
	}
	h.provider = p.fixture
	current.cookie = cookies[0]
	current.request("GET", callback+"bob", nil, 200)
	current.request("GET", callback+"bob", nil, 400)
	if len(h.pending) != 0 || len(h.sessions) != 1 {
		t.Fatal("expected one completed sign-in")
	}
}
