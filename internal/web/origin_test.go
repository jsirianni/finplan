package web

import (
	"net/http/httptest"
	"testing"
)

func TestPublicOrigin(t *testing.T) {
	const host = "app.example:9443"
	const origin = "https://" + host
	app := NewWithOrigin(nil, 8080, origin)
	for _, tc := range []struct {
		host, origin, site string
		status             int
	}{
		{host, origin, "same-origin", 200}, {host, "", "", 200}, {"localhost:8080", "", "", 403}, {"attacker.example", origin, "", 403}, {host, "http://" + host, "", 403}, {host, origin, "cross-site", 403}, {host, "null", "", 403},
	} {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "http://"+tc.host+"/", nil)
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		req.Header.Set("Sec-Fetch-Site", tc.site)
		req.Header.Set("X-Forwarded-Host", host)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Errorf("%+v: %d", tc, w.Code)
		}
	}
	w := httptest.NewRecorder()
	New(nil, 80).ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "http://localhost/", nil))
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
}
