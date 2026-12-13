package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPublicDocs(t *testing.T) {
	for name, handler := range map[string]http.Handler{
		"hosted": boundary(testServer(t).serve),
		"local":  NewWithOrigin(nil, 8080, origin),
	} {
		t.Run(name, func(t *testing.T) {
			get := func(method, path, from string, status int) *httptest.ResponseRecorder {
				t.Helper()
				r := httptest.NewRequest(method, origin+path, nil)
				if from != "" {
					r.Header.Set("Origin", from)
				}
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, r)
				if w.Code != status {
					t.Fatalf("%s %s returned %d, want %d", method, path, w.Code, status)
				}
				return w
			}
			for _, path := range []string{"/docs/", "/docs/init.js", "/docs/swagger-ui-bundle.js", "/docs/swagger-ui.css", "/openapi.json"} {
				w := get("GET", path, "", 200)
				if w.Body.Len() == 0 || !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'self'") {
					t.Errorf("missing content or policy at %s", path)
				}
				get("GET", path, "https://other.example", 403)
			}
			get("HEAD", "/openapi.json", "", 200)
		})
	}
	c := client{t: t, handler: boundary(testServer(t).serve)}
	for _, path := range []string{"/docs/app.js", "/docs/oauth2-redirect.html", "/docs/../api/v1/plans", "/api/v1/session"} {
		c.request("GET", path, nil, 401)
	}
	c.request("POST", "/openapi.json", nil, 401)
}

// Capture the same patterns the server gives to http.ServeMux. Standard
// ServeMux has no route enumeration API.
type routeSet map[string]bool

func (routes routeSet) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	if _, path, ok := strings.Cut(pattern, " "); ok && strings.HasPrefix(path, base) {
		routes[pattern] = true
	}
}

func TestOpenAPIRoutes(t *testing.T) {
	raw, err := files.ReadFile("static/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]struct {
			Security []map[string][]string
		}
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	// The hosted middleware handles logout before dispatch to the session mux.
	browser := routeSet{logoutRoute: true}
	browserRoutes(browser, nil, nil)
	keyRoutes(browser, nil)
	bearer := routeSet{}
	dataRoutes(bearer, nil)
	for path, item := range spec.Paths {
		for method, op := range item {
			pattern := strings.ToUpper(method) + " " + path
			if !browser[pattern] {
				t.Errorf("%s documented but not registered", pattern)
			}
			var hasSession, hasKey bool
			for _, rule := range op.Security {
				_, session := rule["BrowserSession"]
				_, key := rule["BearerAuth"]
				_, view := rule["View"]
				hasSession = hasSession || session
				hasKey = hasKey || key
				if (!session && !key) || (key && (session || view)) || (session && view != (path != base+"session")) {
					t.Errorf("%s has invalid security requirement %v", pattern, rule)
				}
			}
			if !hasSession || hasKey != bearer[pattern] {
				t.Errorf("%s has incorrect session or bearer access", pattern)
			}
			delete(browser, pattern)
			delete(bearer, pattern)
		}
	}
	for pattern := range browser {
		t.Errorf("undocumented browser route %s", pattern)
	}
	for pattern := range bearer {
		t.Errorf("undocumented bearer route %s", pattern)
	}
}
