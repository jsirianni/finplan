package web

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"finplan/internal/config"
	"finplan/internal/storage"
)

// Seed the same synthetic connection for the HTTP and Playwright tests.
// The OAuth flow is tested separately from management of an existing grant.
func connectedAppFixture(t *testing.T, db *storage.Store, public url.URL, ttl time.Duration, login Provider, redirect string) (http.Handler, storage.MCPTokens) {
	t.Helper()
	ctx := t.Context()
	const id = "example-app"
	clients := []config.MCPClient{{ID: id, RedirectURI: redirect, Secret: rand.Text() + rand.Text()}}
	app, err := HostedMCP(ctx, db, public, ttl, login, netip.MustParseAddr("127.0.0.1"), nil, clients)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := db.ForIdentity(ctx, "fixture", "test", "alice")
	if err != nil {
		t.Fatal(err)
	}
	now, resource := time.Now().UTC(), public.String()+"/mcp"
	tokens, err := owner.GrantMCP(ctx, id, storage.PlansRead|storage.ProjectionsRun, now, now.Add(30*24*time.Hour), resource, "")
	if err != nil {
		t.Fatal(err)
	}
	caller, grant, err := db.AuthenticateMCP(ctx, tokens.Access, resource)
	if err != nil {
		t.Fatal(err)
	}
	if err := caller.RecordMCPUse(ctx, grant.ID, "list_plans", "success"); err != nil {
		t.Fatal(err)
	}
	return app, tokens
}

func TestConnectedApps(t *testing.T) {
	h := testServer(t)
	app, tokens := connectedAppFixture(t, h.store, h.origin, h.ttl, h.provider, "https://app.example.test/callback")
	anon := client{t: t, handler: app}
	alice, bob := anon.login("alice"), anon.login("bob")
	var info sessionInfo
	alice.api("GET", "session", nil, 200, &info)
	if !info.MCP {
		t.Fatal("missing management controls")
	}
	const path = base + "mcp-connections"
	const history = base + "mcp-activity"
	var apps []mcpConnection
	result := alice.request("GET", path, nil, 200)
	if json.Unmarshal(result.Body.Bytes(), &apps) != nil || len(apps) != 1 {
		t.Fatal("expected one connection")
	}
	g := apps[0]
	if g.ID == "" || g.Client != "example-app" || !slices.Equal(g.Grants, []string{"plans:read", "projections:run"}) ||
		g.LastUsedAt == nil || g.LastUsedAt.Before(g.CreatedAt) || g.ExpiresAt.Sub(g.CreatedAt) != 30*24*time.Hour {
		t.Fatal("invalid connection metadata")
	}
	events := alice.request("GET", history, nil, 200)
	var page mcpActivityPage
	if json.Unmarshal(events.Body.Bytes(), &page) != nil || len(page.Items) != 1 || page.NextCursor != nil ||
		page.Items[0] != (storage.MCPEvent{ID: g.ID, Tool: "list_plans", Outcome: "success", At: *g.LastUsedAt}) {
		t.Fatal("invalid tool history")
	}
	for _, response := range []*httptest.ResponseRecorder{result, events} {
		if strings.Contains(response.Body.String(), tokens.Access) || strings.Contains(response.Body.String(), tokens.Refresh) ||
			response.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("unsafe connection response")
		}
	}
	if bob.request("GET", path, nil, 200).Body.String() != "[]\n" ||
		bob.request("GET", history, nil, 200).Body.String() != "{\"Items\":[],\"NextCursor\":null}\n" {
		t.Fatal("another owner saw connection data or a null collection")
	}
	disconnect := path + "/" + g.ID
	foreign := bob.request("DELETE", disconnect, nil, 404)
	if foreign.Body.String() != bob.request("DELETE", path+"/missing", nil, 404).Body.String() {
		t.Fatal("disclosed a foreign connection")
	}
	stale := alice
	stale.view = bob.view
	key := issue(t, alice, "management boundary")
	for _, route := range []struct{ method, path string }{{"GET", path}, {"GET", history}, {"DELETE", disconnect}} {
		anon.request(route.method, route.path, nil, 401)
		stale.request(route.method, route.path, nil, 401)
		alice.request(route.method, route.path+"?access_token=invalid", nil, 400)
		checkBearer(t, app, bearerRequest(t.Context(), route.method, route.path, key.Secret, nil), 403, nil)
		checkBearer(t, app, bearerRequest(t.Context(), route.method, route.path, tokens.Access, nil), 401, nil)
	}
	for _, query := range []string{"cursor=", "cursor=x&cursor=y", "cursor=invalid", "cursor=%ZZ"} {
		alice.request("GET", history+"?"+query, nil, 400)
	}
	r := httptest.NewRequestWithContext(t.Context(), "DELETE", origin+disconnect, nil)
	r.AddCookie(alice.cookie)
	r.Header.Set("X-Finplan-View", alice.view)
	checkBearer(t, app, r, 403, nil) // Missing Origin.
	alice.request("DELETE", disconnect, nil, 204)
	alice.request("DELETE", disconnect, nil, 404)
	if _, _, err := h.store.AuthenticateMCP(t.Context(), tokens.Access, origin+"/mcp"); !errors.Is(err, storage.ErrAccessRevoked) {
		t.Fatal("disconnected access still valid")
	}
	if _, err := h.store.RefreshMCP(t.Context(), g.Client, tokens.Refresh, origin+"/mcp"); !errors.Is(err, storage.ErrAccessRevoked) {
		t.Fatal("disconnected renewal still valid")
	}
	if alice.request("GET", history, nil, 200).Body.String() != events.Body.String() {
		t.Fatal("disconnect altered earlier history")
	}
}

func TestConnectedAppsDisabled(t *testing.T) {
	h := testServer(t)
	alice := client{t: t, handler: boundary(h.serve)}.login("alice")
	if strings.Contains(alice.request("GET", base+"session", nil, 200).Body.String(), "MCP") {
		t.Fatal("MCP advertised while disabled")
	}
	alice.request("GET", base+"mcp-connections", nil, 404)
	alice.request("GET", base+"mcp-activity", nil, 404)
	alice.request("DELETE", base+"mcp-connections/missing", nil, 404)
}
