package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"finplan/internal/config"
	"finplan/internal/finance"
	"finplan/internal/storage"
	"finplan/internal/testutil"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/oauth2"
)

var exampleApp = config.MCPClient{ID: "example", Secret: "synthetic_1234567890123456789012345678", RedirectURI: "https://app.example.test/cb"}

func authValues(o, verifier string) url.Values {
	return url.Values{"client_id": {exampleApp.ID}, "redirect_uri": {exampleApp.RedirectURI}, "state": {"state_canary"},
		"response_type": {"code"}, "resource": {o + mcpPath}, "code_challenge_method": {"S256"}, "code_challenge": {oauth2.S256ChallengeFromVerifier(verifier)}, "scope": {"plans:read projections:run"}}
}

func consentValues(t *testing.T, body string) url.Values {
	t.Helper()
	v := url.Values{"decision": {"allow"}, "duration": {"2592000"}, "read": {"yes"}, "run": {"yes"}}
	for _, key := range []string{"ticket", "view"} {
		matches := regexp.MustCompile(`name="` + key + `" value="([^"]+)"`).FindStringSubmatch(body)
		if len(matches) != 2 {
			t.Fatal("missing consent form field")
		}
		v.Set(key, matches[1])
	}
	return v
}

func startMCPLoopback(t *testing.T, h *hosted) (*httptest.Server, *storage.Store) {
	t.Helper()
	srv := httptest.NewUnstartedServer(boundary(h.serve))
	srv.StartTLS()
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	h.origin = *u
	if err := h.enableMCP(t.Context(), []config.MCPClient{exampleApp}); err != nil {
		t.Fatal(err)
	}
	owner, err := h.store.ForIdentity(t.Context(), "fixture", "test", "demo")
	if err != nil {
		t.Fatal(err)
	}
	return srv, owner
}

// Exercise every redirect locally. Only the external identity provider is
// simulated. The real SDK and OAuth client use the TLS loopback server.
func authorizeMCPLoopback(t *testing.T, srv *httptest.Server, choose func(url.Values)) (*oauth2.Token, []string) {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	browser := &http.Client{Jar: jar, Transport: srv.Client().Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request := func(path string, form url.Values, want int) (string, *url.URL) {
		t.Helper()
		var req *http.Request
		if form == nil {
			req, _ = http.NewRequestWithContext(t.Context(), "GET", srv.URL+path, nil)
		} else {
			req, _ = http.NewRequestWithContext(t.Context(), "POST", srv.URL+path, strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Origin", srv.URL)
		}
		resp, e := browser.Do(req)
		if e != nil {
			t.Fatal("loopback request failed")
		}
		defer func() {
			if err := resp.Body.Close(); err != nil {
				t.Error(err)
			}
		}()
		if resp.StatusCode != want {
			t.Fatalf("browser status %d, want %d", resp.StatusCode, want)
		}
		data, _ := io.ReadAll(resp.Body)
		loc, _ := resp.Location()
		return string(data), loc
	}
	info, _ := request(resourceInfoPath, nil, 200)
	if !strings.Contains(info, srv.URL+mcpPath) {
		t.Fatal("missing resource")
	}
	verifier := oauth2.GenerateVerifier()
	request(authorizePath+"?"+authValues(srv.URL, verifier).Encode(), nil, 200)
	_, login := request(consentPath, nil, 302)
	request(Callback+"?code=demo&state="+url.QueryEscape(login.Query().Get("state")), nil, 200)
	page, _ := request(consentPath, nil, 200)
	form := consentValues(t, page)
	if choose != nil {
		choose(form)
	}
	_, callback := request(consentPath, form, 303)
	if callback == nil || callback.Query().Get("iss") != srv.URL || callback.Query().Get("state") != "state_canary" || callback.Query().Get("code") == "" {
		t.Fatal("invalid OAuth redirect")
	}
	cfg := oauth2.Config{ClientID: exampleApp.ID, ClientSecret: exampleApp.Secret, RedirectURL: exampleApp.RedirectURI, Endpoint: oauth2.Endpoint{TokenURL: srv.URL + tokenPath, AuthStyle: oauth2.AuthStyleInHeader}}
	ctx := context.WithValue(t.Context(), oauth2.HTTPClient, srv.Client())
	token, err := cfg.Exchange(ctx, callback.Query().Get("code"), oauth2.VerifierOption(verifier), oauth2.SetAuthURLParam("resource", srv.URL+mcpPath))
	if err != nil || token.RefreshToken == "" || token.AccessToken == "" {
		t.Fatal("OAuth code exchange failed")
	}
	private := []string{exampleApp.Secret, verifier, "state_canary", callback.Query().Get("code"), token.AccessToken, token.RefreshToken}
	u, _ := url.Parse(srv.URL)
	for _, c := range jar.Cookies(u) {
		private = append(private, c.Value)
	}
	return token, private
}

func TestMCPSpendingWorkflow(t *testing.T) {
	var logged bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })
	h := testServer(t)
	srv, owner := startMCPLoopback(t, h)
	ctx := context.WithValue(t.Context(), oauth2.HTTPClient, srv.Client())
	original, err := owner.Preferences(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p, err := owner.Create(ctx, "Baseline")
	if err != nil {
		t.Fatal(err)
	}
	p.Spending = 4137289
	p.People[0].Income = 8399173
	p, err = owner.Save(ctx, p)
	if err != nil || owner.SetPreferences(ctx, original) != nil {
		t.Fatal("could not prepare inactive plan")
	}
	before := snapshotOwner(t, owner)
	if before.prefs != original || before.prefs.Selected == p.ID {
		t.Fatal("the other same-named plan must be selected")
	}
	saved := before.plans[p.ID]
	token, private := authorizeMCPLoopback(t, srv, nil)
	private = append(private, p.ID, original.Selected, p.Name, "4137289", "8399173", "500000", "annual_spending_delta_cents", "ending_worth_cents")
	client := oauth2.NewClient(ctx, oauth2.StaticTokenSource(token))
	for _, version := range []string{"2026-07-28", "2025-11-25"} {
		t.Run(version, func(t *testing.T) {
			ctx := t.Context()
			cl := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
			session, err := cl.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: srv.URL + mcpPath, HTTPClient: client, DisableStandaloneSSE: true, MaxRetries: -1}, &mcp.ClientSessionOptions{ProtocolVersion: version})
			if err != nil {
				t.Fatal("MCP discovery failed")
			}
			defer testutil.Close(t, session)
			if init := session.InitializeResult(); init == nil || init.ProtocolVersion != version {
				t.Fatal("MCP client did not negotiate the requested protocol")
			}
			tools, err := session.ListTools(ctx, nil)
			if err != nil || len(tools.Tools) != 5 {
				t.Fatal("wrong tool list")
			}
			for _, tool := range tools.Tools {
				if _, ok := mcpPolicy[tool.Name]; !ok {
					t.Fatal("unmapped tool")
				}
			}
			plans := callTypedTool[mcpPlanPage](t, session, "list_plans", map[string]any{})
			// The synthetic owner identifies the intended ID, never a first name match.
			i := slices.Index(plans.Plans, mcpPlanSummary{PlanID: p.ID, Name: p.Name, Revision: p.Revision})
			active := mcpPlanSummary{PlanID: original.Selected, Name: p.Name, Revision: before.plans[original.Selected].Revision}
			if len(plans.Plans) != 2 || i < 0 || !slices.Contains(plans.Plans, active) {
				t.Fatal("missing or incorrect duplicate-name entries")
			}
			target := plans.Plans[i]
			detail := callTypedTool[mcpPlanDetail](t, session, "get_plan", map[string]any{"plan_id": target.PlanID})
			if detail.PlanID != target.PlanID || detail.Revision != target.Revision || detail.Spending.Accumulation != p.Spending {
				t.Fatal("wrong plan detail")
			}
			args := map[string]any{"plan_id": detail.PlanID, "revision": detail.Revision}
			for _, delta := range []int64{0, 500000} {
				scenario := saved
				scenario.Spending += delta
				if delta != 0 {
					args["annual_spending_delta_cents"] = map[string]int64{"accumulation": delta}
				}
				result := callTypedTool[projectionSummary](t, session, "run_projection", args)
				direct, err := finance.ProjectContext(ctx, scenario)
				if err != nil || result.EndingWorth != direct.Summary.EndingWorth || result.Mode != "nominal" || result.Revision != p.Revision || result.PlanID != p.ID {
					t.Fatal("projection did not match saved revision in nominal cents")
				}
				private = append(private, strconv.FormatInt(result.EndingWorth, 10))
			}
			_, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "delete_plan", Arguments: map[string]any{"plan_id": target.PlanID}})
			if err == nil {
				t.Fatal("unsupported write")
			}
			if !reflect.DeepEqual(snapshotOwner(t, owner), before) {
				t.Fatal("saved plans or preferences changed")
			}
		})
	}
	connections, err := owner.MCPGrants(ctx)
	if err != nil || len(connections) != 1 || connections[0].ExpiresAt.Sub(connections[0].CreatedAt) != 30*24*time.Hour {
		t.Fatal("incorrect grant lifetime")
	}
	if owner.DisconnectMCP(ctx, connections[0].ID) != nil {
		t.Fatal("disconnect")
	}
	req, e := http.NewRequestWithContext(ctx, "POST", srv.URL+mcpPath, strings.NewReader("{}"))
	if e != nil {
		t.Fatal(e)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, e := client.Do(req)
	if e != nil {
		t.Fatal("loopback after disconnect")
	}
	if err := resp.Body.Close(); err != nil {
		t.Error(err)
	}
	if resp.StatusCode != 401 {
		t.Fatal("disconnected token accepted")
	}
	if _, err := h.store.RefreshMCP(ctx, exampleApp.ID, token.RefreshToken, srv.URL+mcpPath); !errors.Is(err, storage.ErrAccessRevoked) {
		t.Fatal("disconnected refresh accepted")
	}
	events, _, err := owner.MCPHistory(ctx, "")
	if err != nil || len(events) == 0 {
		t.Fatal("missing activity")
	}
	history, _ := json.Marshal(events)
	for _, canary := range private {
		if strings.Contains(logged.String(), canary) || bytes.Contains(history, []byte(canary)) {
			t.Fatal("private data in operational logs or activity")
		}
	}
}

func TestMCPNarrowedConsent(t *testing.T) {
	h := testServer(t)
	start := time.Now().UTC().Truncate(time.Second)
	var elapsed atomic.Int64
	h.now = func() time.Time { return start.Add(time.Duration(elapsed.Load())) }
	h.store = h.store.WithKeyClock(h.now)
	srv, owner := startMCPLoopback(t, h)
	token, _ := authorizeMCPLoopback(t, srv, func(form url.Values) {
		form.Del("read")
		form.Set("duration", "900")
	})
	if token.Extra("scope") != "projections:run" || token.ExpiresIn != 900 {
		t.Fatal("exchange did not honor the selected scope and lifetime")
	}
	plans, err := owner.List(t.Context())
	if err != nil || len(plans) != 1 {
		t.Fatal("expected one saved plan")
	}
	check := func(access string) {
		t.Helper()
		grants, err := owner.MCPGrants(t.Context())
		if err != nil || len(grants) != 1 || grants[0].Grants != storage.ProjectionsRun ||
			!grants[0].CreatedAt.Equal(start) || !grants[0].ExpiresAt.Equal(start.Add(15*time.Minute)) {
			t.Fatal("stored grant diverged from the original consent")
		}
		for _, tc := range []struct {
			tool string
			args any
			want int
		}{
			{"estimate_benefit", mcpBenefitInput{5_000_000, 35, 67}, 200},
			{"list_plans", mcpListInput{}, 403},
			{"get_plan", mcpGetInput{PlanID: plans[0].ID}, 403},
			{"run_projection", mcpProjectionInput{PlanID: plans[0].ID, Revision: plans[0].Revision}, 403},
		} {
			args, _ := json.Marshal(tc.args)
			req, _ := http.NewRequestWithContext(t.Context(), "POST", srv.URL+mcpPath, strings.NewReader(toolEnvelope(tc.tool, string(args))))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			req.Header.Set("Mcp-Protocol-Version", "2025-11-25")
			req.Header.Set("Authorization", "Bearer "+access)
			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Fatal("loopback tool call failed")
			}
			body, err := io.ReadAll(resp.Body)
			if err := resp.Body.Close(); err != nil {
				t.Error(err)
			}
			if err != nil || resp.StatusCode != tc.want || tc.want == 200 && !bytes.Contains(body, []byte(`"amount_cents"`)) ||
				tc.want == 403 && !strings.Contains(resp.Header.Get("WWW-Authenticate"), "insufficient_scope") {
				t.Fatalf("incorrect narrowed access for %s", tc.tool)
			}
		}
	}
	check(token.AccessToken)
	elapsed.Store(int64(5 * time.Minute))
	form := url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {token.RefreshToken}, "resource": {srv.URL + mcpPath},
		"client_id": {exampleApp.ID}, "client_secret": {exampleApp.Secret},
	}
	req, err := http.NewRequestWithContext(t.Context(), "POST", srv.URL+tokenPath, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal("loopback refresh failed")
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			t.Error(err)
		}
	}()
	var next struct {
		oauth2.Token
		Scope string
	}
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&next) != nil || next.Scope != "projections:run" || next.ExpiresIn != 600 ||
		next.AccessToken == "" || next.AccessToken == token.AccessToken || next.RefreshToken == "" || next.RefreshToken == token.RefreshToken {
		t.Fatal("refresh must preserve narrowed consent, rotate both tokens and honor the remaining lifetime")
	}
	check(next.AccessToken)
}

func TestMCPGrantTable(t *testing.T) {
	independent := map[string]int{"list_plans": 1, "get_plan": 1, "run_projection": 3, "compare_scenarios": 3, "estimate_benefit": 2}
	if len(independent) != len(mcpPolicy) {
		t.Fatal("update matrix for every registered tool")
	}
	for i := range 64 {
		for name, mask := range independent {
			if canCallMCP(storage.GrantSet(i), name) != (i&mask == mask) {
				t.Fatalf("unexpected authorization for %d, %s", i, name)
			}
		}
		if canCallMCP(storage.GrantSet(i), "delete_plan") {
			t.Fatal("unmapped grant")
		}
	}
}

func mcpWire(ctx context.Context, h *hosted, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(ctx, "POST", origin+mcpPath, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", "2025-11-25")
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	boundary(h.serve).ServeHTTP(w, req)
	return w
}

func TestMCPAuthenticatedMatrix(t *testing.T) {
	h := testServer(t)
	if h.enableMCP(t.Context(), []config.MCPClient{exampleApp}) != nil {
		t.Fatal("enable")
	}
	owner, err := h.store.ForIdentity(t.Context(), "fixture", "test", "example")
	if err != nil {
		t.Fatal(err)
	}
	plans, err := owner.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		need int
		args any
	}{
		"list_plans":        {1, map[string]any{}},
		"get_plan":          {1, map[string]any{"plan_id": plans[0].ID}},
		"compare_scenarios": {3, matrixComparison(plans[0].ID, 1)},
		"run_projection":    {3, map[string]any{"plan_id": plans[0].ID, "revision": 1}},
		"estimate_benefit":  {2, map[string]any{"annual_earnings_cents": 100000, "claim_age": 65, "years_worked": 30}},
	}
	for i := 1; i <= 3; i++ {
		now := time.Now()
		previous, err := owner.MCPConsentVersion(t.Context(), exampleApp.ID)
		if err != nil {
			t.Fatal(err)
		}
		token, err := owner.GrantMCP(t.Context(), exampleApp.ID, storage.GrantSet(i), now, now.Add(time.Hour), origin+mcpPath, previous)
		if err != nil {
			t.Fatal(err)
		}
		for name, c := range cases {
			raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": c.args}})
			w := mcpWire(t.Context(), h, token.Access, string(raw))
			if i&c.need == c.need {
				if w.Code != 200 || !strings.Contains(w.Body.String(), "structuredContent") {
					t.Fatalf("grant %d %s failed (%d)", i, name, w.Code)
				}
			} else if w.Code != 403 || !strings.Contains(w.Header().Get("WWW-Authenticate"), "insufficient_scope") {
				t.Fatalf("grant %d %s did not challenge (%d)", i, name, w.Code)
			}
		}
	}
}
