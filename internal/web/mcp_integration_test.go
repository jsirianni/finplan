package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"finplan/internal/config"
	"finplan/internal/finance"
	"finplan/internal/storage"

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

// Exercise every redirect locally. Only the external identity provider is
// simulated. The real SDK and OAuth client use the TLS loopback server.
func TestMCPSpendingWorkflow(t *testing.T) {
	var logged bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logged, nil)))
	defer slog.SetDefault(previousLogger)
	h := testServer(t)
	srv := httptest.NewUnstartedServer(boundary(h.serve))
	srv.StartTLS()
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	h.origin = *u
	if err := h.enableMCP(t.Context(), []config.MCPClient{exampleApp}); err != nil {
		t.Fatal(err)
	}
	owner, err := h.store.ForIdentity(t.Context(), "fixture", "test", "demo")
	if err != nil {
		t.Fatal(err)
	}
	const planName = "Baseline"
	p, err := owner.Create(t.Context(), planName)
	if err != nil {
		t.Fatal(err)
	}
	p.Spending = 4137289
	p.People[0].Income = 8399173
	p, err = owner.Save(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := owner.Get(t.Context(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	before, err := owner.Preferences(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	browser := &http.Client{Jar: jar, Transport: srv.Client().Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request := func(path string, form url.Values, want int) (string, *url.URL) {
		t.Helper()
		var req *http.Request
		if form == nil {
			req, _ = http.NewRequest("GET", srv.URL+path, nil)
		} else {
			req, _ = http.NewRequest("POST", srv.URL+path, strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Origin", srv.URL)
		}
		resp, e := browser.Do(req)
		if e != nil {
			t.Fatal("loopback request failed")
		}
		defer resp.Body.Close()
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
	_, callback := request(consentPath, consentValues(t, page), 303)
	if callback == nil || callback.Query().Get("iss") != srv.URL || callback.Query().Get("state") != "state_canary" || callback.Query().Get("code") == "" {
		t.Fatal("invalid OAuth redirect")
	}
	cfg := oauth2.Config{ClientID: exampleApp.ID, ClientSecret: exampleApp.Secret, RedirectURL: exampleApp.RedirectURI, Endpoint: oauth2.Endpoint{TokenURL: srv.URL + tokenPath, AuthStyle: oauth2.AuthStyleInHeader}}
	ctx := context.WithValue(t.Context(), oauth2.HTTPClient, srv.Client())
	token, err := cfg.Exchange(ctx, callback.Query().Get("code"), oauth2.VerifierOption(verifier), oauth2.SetAuthURLParam("resource", srv.URL+mcpPath))
	if err != nil || token.RefreshToken == "" || token.AccessToken == "" {
		t.Fatal("OAuth code exchange failed")
	}
	private := []string{exampleApp.Secret, verifier, "state_canary", callback.Query().Get("code"), token.AccessToken, token.RefreshToken,
		p.ID, planName, "4137289", "8399173", "500000", "annual_spending_delta_cents", "ending_worth_cents"}
	for _, c := range jar.Cookies(u) {
		private = append(private, c.Value)
	}
	for _, version := range []string{"2026-07-28", "2025-11-25"} {
		t.Run(version, func(t *testing.T) {
			cl := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
			session, err := cl.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: srv.URL + mcpPath, HTTPClient: cfg.Client(ctx, token), DisableStandaloneSSE: true, MaxRetries: -1}, &mcp.ClientSessionOptions{ProtocolVersion: version})
			if err != nil {
				t.Fatal("MCP discovery failed")
			}
			defer session.Close()
			tools, err := session.ListTools(ctx, nil)
			if err != nil || len(tools.Tools) != 4 {
				t.Fatal("wrong tool list")
			}
			for _, tool := range tools.Tools {
				if _, ok := mcpPolicy[tool.Name]; !ok {
					t.Fatal("unmapped tool")
				}
			}
			plans := callTypedTool[mcpPlanPage](t, session, "list_plans", map[string]any{})
			if len(plans.Plans) != 2 || plans.Plans[0].Name != plans.Plans[1].Name || plans.Plans[0].PlanID == plans.Plans[1].PlanID {
				t.Fatal("ambiguous names need distinct IDs")
			}
			// The synthetic owner identifies the intended ID, never a first name match.
			detail := callTypedTool[mcpPlanDetail](t, session, "get_plan", map[string]any{"plan_id": p.ID})
			if detail.Revision != p.Revision || detail.Spending.Accumulation != p.Spending {
				t.Fatal("wrong plan detail")
			}
			args := map[string]any{"plan_id": p.ID, "revision": detail.Revision}
			for _, delta := range []int64{0, 500000} {
				scenario := saved
				scenario.Spending += delta
				if delta != 0 {
					args["annual_spending_delta_cents"] = map[string]int64{"accumulation": delta}
				}
				result := callTypedTool[mcpProjectionResult](t, session, "run_projection", args)
				direct, err := finance.ProjectContext(ctx, scenario)
				if err != nil || result.EndingWorth != direct.Summary.EndingWorth || result.Mode != "nominal" || result.Revision != p.Revision || result.PlanID != p.ID {
					t.Fatal("projection did not match saved revision in nominal cents")
				}
				private = append(private, strconv.FormatInt(result.EndingWorth, 10))
			}
			_, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "delete_plan", Arguments: map[string]any{"plan_id": p.ID}})
			if err == nil {
				t.Fatal("unsupported write")
			}
		})
	}
	after, err := owner.Get(ctx, p.ID)
	if err != nil || !reflect.DeepEqual(saved, after) {
		t.Fatal("saved plan changed")
	}
	prefs, err := owner.Preferences(ctx)
	if err != nil || before != prefs {
		t.Fatal("preferences changed")
	}
	connections, err := owner.MCPGrants(ctx)
	if err != nil || len(connections) != 1 || connections[0].ExpiresAt.Sub(connections[0].CreatedAt) != 30*24*time.Hour {
		t.Fatal("incorrect grant lifetime")
	}
	if owner.DisconnectMCP(ctx, connections[0].ID) != nil {
		t.Fatal("disconnect")
	}
	resp, e := cfg.Client(ctx, token).Post(srv.URL+mcpPath, "application/json", strings.NewReader("{}"))
	if e != nil {
		t.Fatal("loopback after disconnect")
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatal("disconnected token accepted")
	}
	if _, err := h.store.RefreshMCP(ctx, exampleApp.ID, token.RefreshToken, srv.URL+mcpPath); err != storage.ErrAccessRevoked {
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

func TestMCPGrantTable(t *testing.T) {
	independent := map[string]int{"list_plans": 1, "get_plan": 1, "run_projection": 3, "estimate_benefit": 2}
	if len(independent) != len(mcpPolicy) {
		t.Fatal("update matrix for every registered tool")
	}
	for i := 0; i < 64; i++ {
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

func mcpWire(h *hosted, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", origin+mcpPath, strings.NewReader(body))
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
		"list_plans":       {1, map[string]any{}},
		"get_plan":         {1, map[string]any{"plan_id": plans[0].ID}},
		"run_projection":   {3, map[string]any{"plan_id": plans[0].ID, "revision": 1}},
		"estimate_benefit": {2, map[string]any{"annual_earnings_cents": 100000, "claim_age": 65, "years_worked": 30}},
	}
	for i := 1; i <= 3; i++ {
		now := time.Now()
		previous, err := owner.MCPConnectionID(t.Context(), exampleApp.ID)
		if err != nil {
			t.Fatal(err)
		}
		token, err := owner.GrantMCP(t.Context(), exampleApp.ID, storage.GrantSet(i), now, now.Add(time.Hour), origin+mcpPath, previous)
		if err != nil {
			t.Fatal(err)
		}
		for name, c := range cases {
			raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": c.args}})
			w := mcpWire(h, token.Access, string(raw))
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
