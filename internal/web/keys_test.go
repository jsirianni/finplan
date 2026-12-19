package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"finplan/internal/finance"
	"finplan/internal/storage"
)

var allGrantNames = []string{"plans:read", "projections:run", "plans:write", "plans:delete", "preferences:read", "preferences:write"}

type listedKey struct {
	ID, Name, Masked     string
	CreatedAt, ExpiresAt time.Time
	LastUsedAt           *time.Time
	Status               string
	InvalidLastUse       bool
	Grants               []string
	InvalidPermissions   bool
}

type issuedKey struct {
	listedKey
	Secret string
}

func issue(t *testing.T, c client, name string) issuedKey {
	t.Helper()
	return issueWith(t, c, name, allGrantNames)
}

func issueWith(t *testing.T, c client, name string, grants []string) issuedKey {
	t.Helper()
	var key issuedKey
	c.api("POST", "api-keys", map[string]any{"Name": name, "LifetimeSeconds": 3600, "Grants": grants}, 200, &key)
	if key.Grants == nil || !slices.Equal(key.Grants, grants) || key.InvalidPermissions {
		t.Fatal("incorrect grants on issued key")
	}
	if key.Name != name || key.ID == "" || key.CreatedAt.IsZero() || len(key.Secret) < 43 || key.Secret == key.Masked {
		t.Fatal("invalid key creation response")
	}
	return key
}

// Simulate a trusted TLS terminator. No cookies or browser headers are sent.
func bearerRequest(ctx context.Context, method, path, secret string, payload any) *http.Request {
	b, _ := json.Marshal(payload)
	r := httptest.NewRequestWithContext(ctx, method, path, bytes.NewReader(b))
	r.Host = "plans.example"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+secret)
	return r
}

func checkBearer(t *testing.T, handler http.Handler, r *http.Request, status int, result any) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != status || w.Header().Get("Set-Cookie") != "" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%s %s got %d expected %d without a cookie and with no-store", r.Method, r.URL.Path, w.Code, status)
	}
	if secret := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "); len(secret) > 20 && strings.Contains(w.Body.String(), secret) {
		t.Fatal("credential in response")
	}
	if result != nil {
		if err := json.Unmarshal(w.Body.Bytes(), result); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

func TestAPIKeyAccess(t *testing.T) {
	h := testServer(t)
	anon := client{t: t, handler: boundary(h.serve)}
	alice, bob := anon.login("alice"), anon.login("bob")
	first := issue(t, alice, "Import")
	second := issue(t, alice, "Agent")
	other := issue(t, bob, "Other")
	list := alice.request("GET", base+"api-keys", nil, 200)
	var metadata []listedKey
	if json.Unmarshal(list.Body.Bytes(), &metadata) != nil || len(metadata) != 2 ||
		strings.Contains(list.Body.String(), "Secret") || strings.Contains(list.Body.String(), first.Secret) ||
		strings.Contains(list.Body.String(), second.Secret) || strings.Contains(list.Body.String(), other.ID) {
		t.Fatal("key listing exposed private data or hid a key")
	}
	if !slices.ContainsFunc(metadata, func(m listedKey) bool { return reflect.DeepEqual(m, first.listedKey) }) ||
		!slices.ContainsFunc(metadata, func(m listedKey) bool { return reflect.DeepEqual(m, second.listedKey) }) {
		t.Fatal("wrong metadata")
	}
	foreign := bob.request("DELETE", base+"api-keys/"+first.ID, nil, 404)
	unknown := bob.request("DELETE", base+"api-keys/unknown", nil, 404)
	if foreign.Body.String() != unknown.Body.String() {
		t.Fatal("foreign key disclosed")
	}

	var private finance.Plan
	bob.api("POST", "plans", map[string]string{"Name": "Private"}, 200, &private)
	alice.api("POST", "logout", nil, 204, nil)
	call := func(method, path string, payload any, status int, result any) {
		t.Helper()
		checkBearer(t, anon.handler, bearerRequest(t.Context(), method, base+path, first.Secret, payload), status, result)
	}
	var plans []storage.Summary
	call("GET", "plans", nil, 200, &plans)
	if len(plans) != 1 || plans[0].Name != "Baseline" {
		t.Fatal("wrong owner's plans")
	}
	path := "plans/" + private.ID
	call("GET", path, nil, 404, nil)
	call("PUT", path, private, 404, nil)
	call("DELETE", path, nil, 404, nil)
	call("POST", path+"/duplicate", map[string]string{"Name": "Copied"}, 404, nil)
	call("PUT", "preferences", storage.Preferences{Selected: private.ID, Theme: "light"}, 404, nil)
	var mine finance.Plan
	call("POST", "plans", map[string]string{"Name": "Mine"}, 200, &mine)
	path = "plans/" + mine.ID
	call("GET", path, nil, 200, &mine)
	mine.Spending++
	call("PUT", path, mine, 200, nil)
	call("PUT", path, mine, 409, nil)
	call("POST", "project?real=true", mine, 200, nil)
	call("GET", "benefit?age=67&years=30&earnings=5000000", nil, 200, nil)
	var settings storage.Preferences
	call("GET", "preferences", nil, 200, &settings)
	if settings.Selected != mine.ID {
		t.Fatal("wrong owner's preferences")
	}
	settings.Theme = "dark"
	call("PUT", "preferences", settings, 200, nil)
	alice = anon.login("alice")
	var seen storage.Preferences
	alice.api("GET", "preferences", nil, 200, &seen)
	if seen != settings {
		t.Fatal("browser cannot see API edit")
	}
	call("DELETE", path, nil, 204, nil)
	alice.api("DELETE", "api-keys/"+first.ID, nil, 204, nil)
	call("GET", "plans", nil, 401, nil)
	checkBearer(t, anon.handler, bearerRequest(t.Context(), "GET", base+"plans", second.Secret, nil), 200, nil)
	checkBearer(t, anon.handler, bearerRequest(t.Context(), "GET", base+"plans", other.Secret, nil), 200, nil)
}

func TestAPIKeyBoundaries(t *testing.T) {
	h := testServer(t)
	anon := client{t: t, handler: boundary(h.serve)}
	alice := anon.login("alice")
	const path = base + "api-keys"
	anon.request("GET", path, nil, 401)
	anon.request("POST", path, nil, 401)
	for _, name := range []string{" ", strings.Repeat("x", 81), "bad\nname"} {
		alice.api("POST", "api-keys", map[string]any{"Name": name, "LifetimeSeconds": 3600, "Grants": allGrantNames}, 400, nil)
	}
	key := issue(t, alice, "Trusted")
	stale := alice
	stale.view = ""
	stale.request("GET", path, nil, 401)
	stale.request("POST", path, nil, 401)
	stale.request("DELETE", path+"/"+key.ID, nil, 401)
	r := httptest.NewRequestWithContext(t.Context(), "POST", origin+path, nil)
	r.AddCookie(alice.cookie)
	r.Header.Set("X-Finplan-View", alice.view)
	checkBearer(t, anon.handler, r, 403, nil)
	for _, tc := range []struct{ method, path string }{
		{"GET", "/"}, {"GET", "/auth/login"}, {"GET", Callback}, {"GET", base + "session"},
		{"POST", base + "logout"}, {"GET", path}, {"POST", path}, {"DELETE", path + "/" + key.ID},
	} {
		checkBearer(t, anon.handler, bearerRequest(t.Context(), tc.method, tc.path, key.Secret, nil), 403, nil)
	}
	for _, authorization := range []string{"", "Basic " + key.Secret, "Bearer", "Bearer " + key.Secret + "extra", "Bearer " + key.Secret + ", Bearer " + key.Secret} {
		r := bearerRequest(t.Context(), "GET", base+"plans", key.Secret, nil)
		r.Header.Set("Authorization", authorization)
		checkBearer(t, anon.handler, r, 401, nil)
	}
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.AddCookie(alice.cookie) },
		func(r *http.Request) { r.Header.Set("X-Finplan-View", alice.view) },
		func(r *http.Request) { r.AddCookie(alice.cookie); r.Header.Set("X-Finplan-View", alice.view) },
		func(r *http.Request) { r.Header.Add("Authorization", "Bearer "+key.Secret) },
	} {
		r := bearerRequest(t.Context(), "GET", base+"plans", key.Secret, nil)
		change(r)
		checkBearer(t, anon.handler, r, 401, nil)
	}
	alice.api("GET", "plans", nil, 200, nil)
	r = bearerRequest(t.Context(), "GET", base+"plans", key.Secret, nil)
	r.Header.Set("Origin", "https://untrusted.example")
	checkBearer(t, anon.handler, r, 403, nil)
	r = bearerRequest(t.Context(), "GET", base+"plans", key.Secret, nil)
	checkBearer(t, NewWithOrigin(h.store, 8080, origin), r, 401, nil)
	h.origin.Scheme = "http"
	r.Header.Set("X-Forwarded-Proto", "https")
	checkBearer(t, anon.handler, r, 401, nil)
	h.origin.Scheme = "https"
	if err := h.store.Close(); err != nil {
		t.Fatal(err)
	}
	checkBearer(t, anon.handler, r, 500, nil)
}

type pendingKeyBody struct {
	*strings.Reader
	interrupt func()
}

func (b pendingKeyBody) Read(p []byte) (int, error) {
	b.interrupt()
	return b.Reader.Read(p)
}

func TestPendingKeyCreation(t *testing.T) {
	for _, action := range []string{"logout", "replace", "expire"} {
		t.Run(action, func(t *testing.T) {
			h := testServer(t)
			now := time.Now()
			h.now = func() time.Time { return now }
			anon := client{t: t, handler: boundary(h.serve)}
			alice := anon.login("alice")
			existing := issue(t, alice, "Existing")
			now = now.Add(time.Minute)
			other := anon.login("alice")
			interrupt := sync.OnceFunc(func() {
				switch action {
				case "logout":
					alice.api("POST", "logout", nil, 204, nil)
				case "replace":
					flow, cb := alice.start()
					r := httptest.NewRequestWithContext(t.Context(), "GET", origin+cb+"bob", nil)
					r.AddCookie(alice.cookie)
					r.AddCookie(flow.cookie)
					w := httptest.NewRecorder()
					anon.handler.ServeHTTP(w, r)
					if w.Code != 200 {
						t.Fatal(w.Code)
					}
				case "expire":
					now = now.Add(h.ttl - time.Minute)
				}
			})
			r := httptest.NewRequestWithContext(t.Context(), "POST", origin+base+"api-keys", pendingKeyBody{strings.NewReader(`{"LifetimeSeconds":3600,"Name":"Pending","Grants":["plans:read"]}`), interrupt})
			r.AddCookie(alice.cookie)
			r.Header.Set("Origin", origin)
			r.Header.Set("X-Finplan-View", alice.view)
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			anon.handler.ServeHTTP(w, r)
			if w.Code != 401 || strings.Contains(w.Body.String(), "Secret") {
				t.Fatal("expected rejection without a secret", w.Code)
			}
			alice.api("GET", "session", nil, 401, nil)
			var keys []listedKey
			other.api("GET", "api-keys", nil, 200, &keys)
			if len(keys) != 1 || !reflect.DeepEqual(keys[0], existing.listedKey) {
				t.Fatal(keys)
			}
			checkBearer(t, anon.handler, bearerRequest(t.Context(), "GET", base+"plans", existing.Secret, nil), 200, nil)
		})
	}
}
