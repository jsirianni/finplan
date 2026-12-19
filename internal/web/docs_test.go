package web

import (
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
				r := httptest.NewRequestWithContext(t.Context(), method, origin+path, nil)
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
