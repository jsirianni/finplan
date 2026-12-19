package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"finplan/internal/finance"
	"finplan/internal/storage"
)

func TestBearerTargets(t *testing.T) {
	h := testServer(t)
	h.store = h.store.WithLimits(storage.Limits{Plans: 5, Keys: 32})
	anon := client{t: t, handler: boundary(h.serve)}
	alice, bob := anon.login("alice"), anon.login("bob")
	a, b := h.sessions[alice.cookie.Value].owner, h.sessions[bob.cookie.Value].owner
	own, foreign := snapshotOwner(t, a), snapshotOwner(t, b)
	mine := own.plans[own.prefs.Selected]
	theirs := foreign.plans[foreign.prefs.Selected]
	absent := theirs
	absent.ID = "missing"
	for _, tc := range grantCases {
		if !strings.Contains(tc.pattern, "{id}") && tc.id != "savePreferences" {
			continue
		}
		required := strings.Fields(tc.required)
		for omitted := -1; omitted < len(required); omitted++ {
			grants := slices.Clone(required)
			if omitted >= 0 {
				grants = slices.Delete(grants, omitted, omitted+1)
				if len(grants) == 0 {
					// Keep the credential valid while omitting the only prerequisite.
					grants = []string{"projections:run"}
				}
			}
			key := issueWith(t, alice, tc.id, grants)
			for _, method := range tc.methods() {
				targets := []finance.Plan{theirs, absent}
				code, message := 404, "{\"error\":\"plan not found\"}\n"
				if omitted >= 0 {
					targets = append(targets, mine)
					code, message = 403, deniedMessage
				}
				for _, p := range targets {
					w := checkBearer(t, anon.handler, tc.request(t, method, key.Secret, p), code, nil)
					if w.Body.String() != message || !reflect.DeepEqual(own, snapshotOwner(t, a)) || !reflect.DeepEqual(foreign, snapshotOwner(t, b)) {
						t.Fatal("target leaked or state changed", tc.id)
					}
				}
			}
		}
	}
	// The projection must use submitted values even when the ID is foreign.
	analyze := issueWith(t, alice, "Analyze", []string{"plans:read", "projections:run"})
	theirs.Assets[0].Amount = 1234567
	var result finance.Projection
	checkBearer(t, anon.handler, bearerRequest(t.Context(), "POST", base+"project", analyze.Secret, theirs), 200, &result)
	if len(result.Rows) == 0 || result.Rows[0].Assets != 1234567 {
		t.Fatal("preview ignored submitted inputs")
	}
	del := issueWith(t, alice, "Remove", []string{"plans:delete", "preferences:write"})
	checkBearer(t, anon.handler, bearerRequest(t.Context(), "DELETE", base+"plans/"+mine.ID, del.Secret, nil), 400, nil)
	if !reflect.DeepEqual(own, snapshotOwner(t, a)) {
		t.Fatal("last plan deletion changed state")
	}
	active, err := a.Create(t.Context(), "Active")
	if err != nil {
		t.Fatal(err)
	}
	// Even an inactive target requires preference write. Plan write never
	// implies deletion, with or without permission to change selection.
	before := snapshotOwner(t, a)
	for _, grants := range [][]string{{"plans:write"}, {"plans:delete"}, {"plans:write", "preferences:write"}} {
		key := issueWith(t, alice, "Limited", grants)
		w := checkBearer(t, anon.handler, bearerRequest(t.Context(), "DELETE", base+"plans/"+mine.ID, key.Secret, nil), 403, nil)
		if w.Body.String() != deniedMessage || !reflect.DeepEqual(before, snapshotOwner(t, a)) {
			t.Fatal("inactive plan deletion bypassed", grants)
		}
	}
	checkBearer(t, anon.handler, bearerRequest(t.Context(), "DELETE", base+"plans/"+mine.ID, del.Secret, nil), 204, nil)
	if snapshotOwner(t, a).prefs.Selected != active.ID {
		t.Fatal("inactive deletion changed selection")
	}
}

type unreadBody struct{}

func (unreadBody) Read([]byte) (int, error) { panic("read before authorization") }
func (unreadBody) Close() error             { return nil }

func TestBearerBeforeHandler(t *testing.T) {
	mux := http.NewServeMux()
	dataRoutes(bearerRoutes{mux, 0}, nil) // Any store access panics.
	for _, tc := range grantCases {
		for _, method := range tc.methods() {
			r := tc.request(t, method, "", finance.Plan{ID: "missing"})
			r.Body = unreadBody{}
			r.URL.RawQuery = "offset=-1&age=bad"
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			if w.Code != 403 || w.Body.String() != deniedMessage {
				t.Fatal("entered handler", tc.id)
			}
		}
	}
}

func TestBearerBeforeCapacity(t *testing.T) {
	h := testServer(t)
	c := client{t: t, handler: boundary(h.serve)}.login("alice")
	denied := issueWith(t, c, "Read", []string{"plans:read"})
	allowed := issueWith(t, c, "Save and preview", []string{"projections:run", "plans:write"})
	state := snapshotOwner(t, h.sessions[c.cookie.Value].owner)
	p := state.plans[state.prefs.Selected]
	started, release := make(chan struct{}, cap(projectionSlots)), make(chan struct{})
	var wg sync.WaitGroup
	finish := sync.OnceFunc(func() { close(release); wg.Wait() })
	defer finish()
	for range cap(projectionSlots) {
		wg.Go(func() {
			w := heldResponse{httptest.NewRecorder(), started, release}
			c.handler.ServeHTTP(w, bearerRequest(t.Context(), "POST", base+"project", allowed.Secret, p))
			if w.Code != 200 {
				t.Error("held preview failed")
			}
		})
	}
	for range cap(projectionSlots) {
		<-started
	}
	paths := map[string]string{"POST": base + "project", "PUT": base + "plans/" + p.ID}
	for method, path := range paths {
		r := bearerRequest(t.Context(), method, path, denied.Secret, nil)
		r.Body = unreadBody{}
		w := checkBearer(t, c.handler, r, 403, nil)
		if w.Header().Get("Retry-After") != "" || w.Body.String() != deniedMessage {
			t.Fatal("disclosed capacity")
		}
		w = checkBearer(t, c.handler, bearerRequest(t.Context(), method, path, allowed.Secret, p), 503, nil)
		if w.Header().Get("Retry-After") != "1" {
			t.Fatal("missing busy hint")
		}
	}
	finish()
	for method, path := range paths {
		checkBearer(t, c.handler, bearerRequest(t.Context(), method, path, allowed.Secret, nil), 400, nil)
		checkBearer(t, c.handler, bearerRequest(t.Context(), method, path, allowed.Secret, p), 200, nil)
	}
	checkBearer(t, c.handler, bearerRequest(t.Context(), "PUT", paths["PUT"], allowed.Secret, p), 409, nil)
}

func TestBearerRoutingBoundaries(t *testing.T) {
	h := testServer(t)
	c := client{t: t, handler: boundary(h.serve)}.login("alice")
	limited, full := issueWith(t, c, "Delete only", []string{"plans:delete"}), issue(t, c, "All")
	var before, after []listedKey
	c.api("GET", "api-keys", nil, 200, &before)
	server := httptest.NewTLSServer(c.handler)
	defer server.Close()
	for _, key := range []issuedKey{limited, full} {
		for _, route := range []string{
			"GET /", "GET /app.js", "GET /style.css", "GET /openapi.json", "GET /docs/",
			"GET /auth/login", "GET " + Callback, "GET " + base + "session", "POST " + base + "logout",
			"GET " + base + "api-key-activity", "HEAD " + base + "api-key-activity", "GET " + base + "future", "PATCH " + base + "plans", "GET " + base + "api-keys", "HEAD " + base + "api-keys",
			"POST " + base + "api-keys", "DELETE " + base + "api-keys/" + full.ID,
		} {
			method, path, _ := strings.Cut(route, " ")
			checkBearer(t, c.handler, bearerRequest(t.Context(), method, path, key.Secret, nil), 403, nil)
		}
		checkBearer(t, c.handler, bearerRequest(t.Context(), "GET", base+"x/../plans", key.Secret, nil), http.StatusTemporaryRedirect, nil)
		status := 403
		if key.ID == full.ID {
			status = 200
		}
		checkBearer(t, c.handler, bearerRequest(t.Context(), "GET", base+"%70lans", key.Secret, nil), status, nil)
		r := bearerRequest(t.Context(), "GET", base+"plans", key.Secret, nil)
		r.Header.Set("Sec-Fetch-Site", "cross-site")
		checkBearer(t, c.handler, r, 403, nil)
		state := snapshotOwner(t, h.sessions[c.cookie.Value].owner)
		for _, path := range []string{"plans", "plans/" + state.prefs.Selected, "preferences", "benefit?age=67&years=30&earnings=100"} {
			req, err := http.NewRequestWithContext(t.Context(), "HEAD", server.URL+base+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Host = h.origin.Host
			req.Header.Set("Authorization", "Bearer "+key.Secret)
			resp, err := server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(resp.Body)
			if err := resp.Body.Close(); err != nil {
				t.Error(err)
			}
			if resp.StatusCode != status || err != nil || len(data) != 0 || resp.Header.Get("Cache-Control") != "no-store" || len(resp.Cookies()) != 0 {
				t.Fatal("incorrect HEAD", path)
			}
		}
	}
	c.api("GET", "api-keys", nil, 200, &after)
	for i, key := range after {
		if key.LastUsedAt == nil {
			t.Fatal("missing last use")
		}
		after[i].LastUsedAt = nil
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatal("key management via bearer")
	}
}
