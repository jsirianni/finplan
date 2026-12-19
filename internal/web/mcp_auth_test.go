package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"finplan/internal/config"
	"finplan/internal/pgtest"
	"finplan/internal/storage"
	"finplan/internal/testutil"

	oauth "github.com/go-oauth2/oauth2/v4"
	"golang.org/x/oauth2"
)

func mcpHost(t *testing.T) *hosted {
	t.Helper()
	h := testServer(t)
	if err := h.enableMCP(t.Context(), []config.MCPClient{exampleApp}); err != nil {
		t.Fatal(err)
	}
	return h
}

func oauthRequest(ctx context.Context, h *hosted, method, path string, values url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	body := ""
	if method == "GET" && values != nil {
		path += "?" + values.Encode()
	} else if values != nil {
		body = values.Encode()
	}
	r := httptest.NewRequestWithContext(ctx, method, origin+path, strings.NewReader(body))
	r.Header.Set("Origin", origin)
	if values != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for _, cookie := range cookies {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	boundary(h.serve).ServeHTTP(w, r)
	return w
}
func requireOAuthStatus(t *testing.T, w *httptest.ResponseRecorder, status int, field string) {
	t.Helper()
	if w.Code != status || !strings.Contains(w.Body.String(), field) {
		t.Fatalf("expected %d and %q, got %d", status, field, w.Code)
	}
}

func TestMCPDiscoveryAndDisabled(t *testing.T) {
	h := testServer(t)
	if h.enableMCP(t.Context(), nil) == nil {
		t.Fatal("empty clients enabled")
	}
	for _, path := range []string{mcpPath, tokenPath, issuerInfoPath, resourceInfoPath, authorizePath, consentPath} {
		w := oauthRequest(t.Context(), h, "GET", path, nil)
		if w.Code < 400 || w.Header().Get("WWW-Authenticate") != "" {
			t.Fatal("disabled endpoint available")
		}
	}
	if h.enableMCP(t.Context(), []config.MCPClient{exampleApp}) != nil {
		t.Fatal("enable")
	}
	requireOAuthStatus(t, oauthRequest(t.Context(), h, "GET", issuerInfoPath, nil), 200, "S256")
	for _, path := range []string{resourceInfoPath, issuerInfoPath} {
		w := oauthRequest(t.Context(), h, "GET", path, nil)
		requireOAuthStatus(t, w, 200, "projections:run")
		for _, bad := range []string{`"` + exampleApp.ID + `"`, exampleApp.Secret, "plans:write", "preferences", "registration_endpoint", "Baseline"} {
			if strings.Contains(w.Body.String(), bad) {
				t.Fatal("excess discovery fields")
			}
		}
		requireOAuthStatus(t, oauthRequest(t.Context(), h, "POST", path, nil), 405, "")
	}
	for _, path := range []string{mcpPath, issuerInfoPath, tokenPath} {
		requireOAuthStatus(t, oauthRequest(t.Context(), h, "GET", path+"?access_token=canary", nil), 400, "")
	}
	requireOAuthStatus(t, oauthRequest(t.Context(), h, "DELETE", consentPath, nil), 405, "")
	requireOAuthStatus(t, oauthRequest(t.Context(), h, "GET", tokenPath, nil), 405, "")
	requireOAuthStatus(t, oauthRequest(t.Context(), h, "POST", tokenPath, nil), 400, "invalid_request")
	for _, host := range []string{"malicious.example", "plans.example"} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", origin+issuerInfoPath, nil)
		r.Host = host
		if host == "plans.example" {
			r.Header.Set("Origin", "https://malicious.example")
		}
		w := httptest.NewRecorder()
		h.serve(w, r)
		requireOAuthStatus(t, w, 403, "")
	}
	testutil.Close(t, h.store)
	if h.enableMCP(t.Context(), []config.MCPClient{exampleApp}) == nil {
		t.Fatal("opened inaccessible grants")
	}
}

func TestMCPRegistrationAndConsent(t *testing.T) {
	h := mcpHost(t)
	verifier := oauth2.GenerateVerifier()
	authorize := func(v url.Values) *httptest.ResponseRecorder {
		return oauthRequest(t.Context(), h, "GET", authorizePath, v)
	}
	for _, tc := range []struct{ key, value, fail string }{
		{"redirect_uri", exampleApp.RedirectURI + "/other", ""}, {"client_id", "unregistered", ""}, {"client_secret", "canary", ""}, {"access_token", "canary", ""},
		{"resource", origin, "invalid_target"}, {"scope", "plans:write", "invalid_scope"}, {"scope", "plans:read plans:read", "invalid_scope"},
		{"response_type", "token", "unsupported_response_type"}, {"response_type", "", "invalid_request"},
		{"code_challenge_method", "plain", "invalid_request"}, {"code_challenge", strings.Repeat("!", 43), "invalid_request"},
	} {
		v := authValues(origin, verifier)
		v.Set(tc.key, tc.value)
		w := authorize(v)
		if tc.fail == "" {
			if w.Code != 400 || w.Header().Get("Location") != "" {
				t.Fatal("untrusted redirect or authorization request")
			}
		} else {
			loc, e := w.Result().Location()
			if e != nil || w.Code != 303 || loc.Query().Get("error") != tc.fail || loc.Query().Get("iss") != origin || loc.Query().Get("state") != v.Get("state") || loc.Query().Has("code") {
				t.Fatal("incorrect authorization error", tc.key)
			}
		}
	}
	v := authValues(origin, verifier)
	v.Add("client_id", exampleApp.ID)
	requireOAuthStatus(t, authorize(v), 400, "")
	requireOAuthStatus(t, oauthRequest(t.Context(), h, "GET", consentPath, nil), 400, "")
	v = authValues(origin, verifier)
	v.Set("scope", "plans:read")
	c := client{t: t, handler: boundary(h.serve)}.login("carol")
	start := func() (*http.Cookie, url.Values) {
		t.Helper()
		w := authorize(v)
		requireOAuthStatus(t, w, 200, "/oauth/consent")
		cookie := w.Result().Cookies()[0]
		page := oauthRequest(t.Context(), h, "GET", consentPath, nil, cookie, c.cookie)
		requireOAuthStatus(t, page, 200, "carol")
		if strings.Contains(page.Body.String(), "state_canary") || strings.Contains(page.Body.String(), exampleApp.Secret) || strings.Contains(page.Body.String(), `name="run"`) {
			t.Fatal("excess consent fields")
		}
		form := consentValues(t, page.Body.String())
		form.Del("run")
		return cookie, form
	}
	cookie, form := start()
	requireOAuthStatus(t, oauthRequest(t.Context(), h, "POST", consentPath, form, cookie), 401, "")
	form.Set("view", "stale")
	requireOAuthStatus(t, oauthRequest(t.Context(), h, "POST", consentPath, form, cookie, c.cookie), 403, "")
	form.Set("view", c.view)
	form.Set("run", "yes")
	deny := oauthRequest(t.Context(), h, "POST", consentPath, form, cookie, c.cookie)
	if !strings.Contains(deny.Header().Get("Location"), "error=access_denied") {
		t.Fatal("scope escalation")
	}
	requireOAuthStatus(t, oauthRequest(t.Context(), h, "POST", consentPath, form, cookie, c.cookie), 400, "")
	cookie, form = start()
	form.Set("decision", "deny")
	requireOAuthStatus(t, oauthRequest(t.Context(), h, "POST", consentPath, form, cookie, c.cookie), 303, "")
	if len(h.mcp.codes) > 0 {
		t.Fatal("issued a denied code")
	}
	cookie, form = start()
	now := time.Now()
	for i := range maxPending {
		h.mcp.codes[strconv.Itoa(i)] = approval{approved: now}
	}
	w := oauthRequest(t.Context(), h, "POST", consentPath, form, cookie, c.cookie)
	if !strings.Contains(w.Header().Get("Location"), "temporarily_unavailable") {
		t.Fatal("pending code limit")
	}
	clear(h.mcp.codes)
	for range 2 {
		cookie, form = start()
		requireOAuthStatus(t, oauthRequest(t.Context(), h, "POST", consentPath, form, cookie, c.cookie), 303, "")
	}
	if len(h.mcp.codes) != 1 {
		t.Fatal("second approval left a superseded authorization code")
	}
	cookie, _ = start()
	logout := httptest.NewRequestWithContext(t.Context(), "POST", origin+base+"logout", nil)
	logout.AddCookie(c.cookie)
	logout.AddCookie(cookie)
	logout.Header.Set("Origin", origin)
	logout.Header.Set("X-Finplan-View", c.view)
	w = httptest.NewRecorder()
	h.serve(w, logout)
	requireOAuthStatus(t, w, 204, "")
	requireOAuthStatus(t, oauthRequest(t.Context(), h, "GET", consentPath, nil, cookie), 400, "")
	c = client{t: t, handler: boundary(h.serve)}.login("carol")
	cookie, form = start()
	ticks := 0
	h.now = func() time.Time {
		ticks++
		if ticks > 2 {
			return now.Add(24 * time.Hour)
		}
		return now
	}
	requireOAuthStatus(t, oauthRequest(t.Context(), h, "POST", consentPath, form, cookie, c.cookie), 400, "")
	h.now = time.Now
	if err := h.store.SetSuspended(t.Context(), "fixture", "test", "carol", true); err != nil {
		t.Fatal(err)
	}
	requireOAuthStatus(t, oauthRequest(t.Context(), h, "GET", consentPath, nil, cookie, c.cookie), 302, "")
	requireOAuthStatus(t, oauthRequest(t.Context(), h, "POST", consentPath, form, cookie, c.cookie), 401, "")
	c = client{t: t, handler: boundary(h.serve)}.login("another")
	testutil.Close(t, h.store)
	requireOAuthStatus(t, oauthRequest(t.Context(), h, "GET", consentPath, nil, cookie, c.cookie), 503, "")
	clear(h.mcp.requests)
	h.mcp.requests["expired"] = consentRequest{expires: now.Add(-time.Minute)}
	for range maxPendingPerSource {
		requireOAuthStatus(t, authorize(v), 200, "")
	}
	requireOAuthStatus(t, authorize(v), 429, "")
}

func TestMCPDelayedConsentResponse(t *testing.T) {
	h := mcpHost(t)
	c := client{t: t, handler: boundary(h.serve)}.login("sam")
	u, _ := url.Parse(origin + consentPath)
	jar, _ := cookiejar.New(nil)
	start := func() *http.Cookie {
		t.Helper()
		w := oauthRequest(t.Context(), h, "GET", authorizePath, authValues(origin, oauth2.GenerateVerifier()), jar.Cookies(u)...)
		requireOAuthStatus(t, w, 200, "")
		jar.SetCookies(u, w.Result().Cookies())
		return jar.Cookies(u)[0]
	}
	first := start()
	page := oauthRequest(t.Context(), h, "GET", consentPath, nil, first, c.cookie)
	form := consentValues(t, page.Body.String())
	delayed := oauthRequest(t.Context(), h, "POST", consentPath, form, first, c.cookie)
	requireOAuthStatus(t, delayed, 303, "")
	second := start()
	jar.SetCookies(u, delayed.Result().Cookies())
	if cookies := jar.Cookies(u); len(cookies) != 1 || cookies[0].Value != second.Value {
		t.Fatal("late response cleared the newer consent cookie")
	}
	requireOAuthStatus(t, oauthRequest(t.Context(), h, "POST", consentPath, form, first, c.cookie), 400, "")
	page = oauthRequest(t.Context(), h, "GET", consentPath, nil, second, c.cookie)
	response := oauthRequest(t.Context(), h, "POST", consentPath, consentValues(t, page.Body.String()), second, c.cookie)
	if loc, err := response.Result().Location(); err != nil || loc.Query().Get("code") == "" {
		t.Fatal("newer consent failed")
	}
}

func TestMCPOverlappingConsent(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			h := testServer(t)
			if backend == "postgres" {
				db, err := storage.OpenPostgres(pgtest.URL(t))
				if err != nil {
					t.Fatal(err)
				}
				defer testutil.Close(t, db)
				h.store = db
			}
			ctx := t.Context()
			if err := h.enableMCP(ctx, []config.MCPClient{exampleApp}); err != nil {
				t.Fatal(err)
			}
			c := client{t: t, handler: boundary(h.serve)}.login("sam")
			approve := func(verifier string) string {
				t.Helper()
				w := oauthRequest(t.Context(), h, "GET", authorizePath, authValues(origin, verifier))
				cookie := w.Result().Cookies()[0]
				page := oauthRequest(t.Context(), h, "GET", consentPath, nil, cookie, c.cookie)
				w = oauthRequest(t.Context(), h, "POST", consentPath, consentValues(t, page.Body.String()), cookie, c.cookie)
				loc, err := w.Result().Location()
				if err != nil || loc.Query().Get("code") == "" {
					t.Fatal("expected authorization code")
				}
				return loc.Query().Get("code")
			}
			// Pause exchange A exactly after consuming the code. Approve B
			// while the first transaction has yet to create its connection.
			va, vb := oauth2.GenerateVerifier(), oauth2.GenerateVerifier()
			a, ok := h.consumeCode(exampleApp, &oauth.TokenGenerateRequest{
				Code: approve(va), CodeVerifier: va, RedirectURI: exampleApp.RedirectURI,
			})
			if !ok {
				t.Fatal("could not claim the first code")
			}
			b := approve(vb)
			_, err := a.owner.GrantMCP(ctx, a.client, a.grants, a.approved, a.expires, h.mcp.resource, a.expectedVersion)
			if err != nil {
				t.Fatal("first exchange failed")
			}
			grants, err := a.owner.MCPGrants(ctx)
			if err != nil || len(grants) != 1 {
				t.Fatal("first connection missing")
			}
			c.request("DELETE", base+"mcp-connections/"+grants[0].ID, nil, 204)
			w := oauthRequest(t.Context(), h, "POST", tokenPath, url.Values{
				"client_id": {exampleApp.ID}, "client_secret": {exampleApp.Secret}, "grant_type": {"authorization_code"},
				"code": {b}, "code_verifier": {vb}, "resource": {h.mcp.resource},
			})
			requireOAuthStatus(t, w, 400, "invalid_grant")
			if grants, err = a.owner.MCPGrants(ctx); err != nil || len(grants) != 0 {
				t.Fatal("stale consent restored access after disconnect")
			}
		})
	}
}

func TestMCPCodeExchange(t *testing.T) {
	h := mcpHost(t)
	owner, err := h.store.ForIdentity(t.Context(), "fixture", "test", "sam")
	if err != nil {
		t.Fatal(err)
	}
	verifier := oauth2.GenerateVerifier()
	now := time.Now()
	grant := approval{owner: owner, client: exampleApp.ID, challenge: oauth2.S256ChallengeFromVerifier(verifier), grants: analysisGrants, approved: now, expires: now.Add(time.Hour)}
	values := func() url.Values {
		return url.Values{"client_id": {exampleApp.ID}, "client_secret": {exampleApp.Secret}, "grant_type": {"authorization_code"},
			"code": {"synthetic_code"}, "redirect_uri": {exampleApp.RedirectURI}, "code_verifier": {verifier}, "resource": {origin + mcpPath}}
	}
	post := func(v url.Values) *httptest.ResponseRecorder {
		return oauthRequest(t.Context(), h, "POST", tokenPath, v)
	}
	for _, tc := range []struct {
		key, value, fail string
		status           int
	}{
		{"code", "missing", "invalid_grant", 400}, {"code_verifier", oauth2.GenerateVerifier(), "invalid_grant", 400},
		{"code_verifier", "", "invalid_request", 400}, {"client_secret", "wrong", "invalid_client", 401},
		{"resource", origin + "/api/v1", "invalid_target", 400}, {"redirect_uri", "https://example.invalid", "invalid_grant", 400},
		{"grant_type", "client_credentials", "unsupported_grant_type", 400}, {"grant_type", "unknown", "unsupported_grant_type", 400},
		{"grant_type", "", "invalid_request", 400},
	} {
		h.mcp.codes["synthetic_code"] = grant
		v := values()
		v.Set(tc.key, tc.value)
		w := post(v)
		requireOAuthStatus(t, w, tc.status, tc.fail)
		for _, secret := range []string{exampleApp.Secret, verifier, "synthetic_code"} {
			if strings.Contains(w.Body.String(), secret) {
				t.Fatal("sensitive error")
			}
		}
	}
	basic := values()
	basic.Del("client_id")
	basic.Del("client_secret")
	req := httptest.NewRequestWithContext(t.Context(), "POST", origin+tokenPath, strings.NewReader(basic.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Basic malformed_canary")
	w := httptest.NewRecorder()
	boundary(h.serve).ServeHTTP(w, req)
	requireOAuthStatus(t, w, 401, "invalid_client")
	if w.Header().Get("WWW-Authenticate") != `Basic realm="Finplan"` || strings.Contains(w.Body.String(), "malformed_canary") {
		t.Fatal("missing or unsafe client challenge")
	}
	old := grant
	old.approved = now.Add(-time.Minute)
	h.mcp.codes["synthetic_code"] = old
	requireOAuthStatus(t, post(values()), 400, "invalid_grant")
	h.mcp.codes["synthetic_code"] = grant
	decode := func(w *httptest.ResponseRecorder) oauth2.Token {
		t.Helper()
		requireOAuthStatus(t, w, 200, "Bearer")
		var tok oauth2.Token
		if json.Unmarshal(w.Body.Bytes(), &tok) != nil || tok.AccessToken == "" || tok.RefreshToken == "" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("invalid token response")
		}
		return tok
	}
	wrong := values()
	wrong.Set("code_verifier", oauth2.GenerateVerifier())
	requireOAuthStatus(t, post(wrong), 400, "invalid_grant")
	codeOnly := values()
	codeOnly.Del("redirect_uri")
	first := decode(post(codeOnly))
	requireOAuthStatus(t, post(values()), 400, "invalid_grant")
	refresh := values()
	for _, k := range []string{"code", "code_verifier", "redirect_uri"} {
		refresh.Del(k)
	}
	refresh.Set("grant_type", "refresh_token")
	refresh.Set("refresh_token", first.RefreshToken)
	refresh.Set("scope", "plans:write")
	requireOAuthStatus(t, post(refresh), 400, "invalid_scope")
	refresh.Del("scope")
	next := decode(post(refresh))
	if next.RefreshToken == first.RefreshToken || next.AccessToken == first.AccessToken {
		t.Fatal("tokens not rotated")
	}
	requireOAuthStatus(t, post(refresh), 400, "invalid_grant")
	requireOAuthStatus(t, mcpWire(t.Context(), h, next.AccessToken, "{}"), 401, "")
	h.mcp.codes["synthetic_code"] = grant
	if h.store.SetSuspended(t.Context(), "fixture", "test", "sam", true) != nil || h.store.SetSuspended(t.Context(), "fixture", "test", "sam", false) != nil {
		t.Fatal("suspension")
	}
	requireOAuthStatus(t, post(values()), 400, "invalid_grant")
	testutil.Close(t, h.store)
	requireOAuthStatus(t, post(refresh), 500, "server_error")
}
