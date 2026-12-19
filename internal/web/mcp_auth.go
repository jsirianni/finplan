package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"html/template"
	"maps"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"finplan/internal/config"
	"finplan/internal/storage"

	oauth "github.com/go-oauth2/oauth2/v4"
	oautherrors "github.com/go-oauth2/oauth2/v4/errors"
	"github.com/go-oauth2/oauth2/v4/models"
	"github.com/go-oauth2/oauth2/v4/server"
)

const (
	mcpPath          = "/mcp"
	resourceInfoPath = "/.well-known/oauth-protected-resource/mcp"
	issuerInfoPath   = "/.well-known/oauth-authorization-server"
	authorizePath    = "/oauth/authorize"
	consentPath      = "/oauth/consent"
	tokenPath        = "/oauth/token" // #nosec G101 -- public OAuth endpoint path.
	analysisGrants   = storage.PlansRead | storage.ProjectionsRun
)

var (
	consentPage   = template.Must(template.ParseFS(files, "static/mcp-consent.html"))
	pkceChallenge = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	pkceVerifier  = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)
)

type mcpService struct {
	issuer, resource string
	clients          map[string]config.MCPClient
	oauth            *server.Server
	transport        http.Handler
	// Like Google login, unfinished flows live only in this process, under hosted.mu.
	requests map[string]consentRequest
	codes    map[string]approval
}

type consentRequest struct {
	auth    *server.AuthorizeRequest
	grants  storage.GrantSet
	ticket  string
	expires time.Time
	source  netip.Addr
}
type approval struct {
	owner             *storage.Store
	expectedVersion   string
	client, challenge string
	grants            storage.GrantSet
	approved, expires time.Time
}

// HostedMCP enables the registered OAuth applications on a validated hosted origin.
func HostedMCP(ctx context.Context, store *storage.Store, origin url.URL, ttl time.Duration, provider Provider, proxy netip.Addr, report func(string, ...any), clients []config.MCPClient) (http.Handler, error) {
	h := newHosted(store, origin, ttl, provider, proxy, report)
	if err := h.enableMCP(ctx, clients); err != nil {
		return nil, err
	}
	return boundary(h.serve), nil
}

func (h *hosted) enableMCP(ctx context.Context, clients []config.MCPClient) error {
	if h.origin.Scheme != "https" || len(clients) == 0 {
		return errors.New("MCP requires HTTPS and registered clients")
	}
	// Use the OAuth library for validation, PKCE and response formats. Finplan
	// owns the browser session and the atomic, owner-bound credential lifecycle.
	cfg := server.NewConfig()
	cfg.ForcePKCE = true
	cfg.AllowedCodeChallengeMethods = []oauth.CodeChallengeMethod{oauth.CodeChallengeS256}
	cfg.AllowedResponseTypes = []oauth.ResponseType{oauth.Code}
	cfg.AllowedGrantTypes = []oauth.GrantType{oauth.AuthorizationCode, oauth.Refreshing}
	m := &mcpService{issuer: h.origin.String(), resource: h.origin.String() + mcpPath, clients: make(map[string]config.MCPClient),
		oauth: server.NewServer(cfg, nil), requests: make(map[string]consentRequest), codes: make(map[string]approval), transport: newMCPTransport()}
	m.oauth.ClientInfoHandler = func(r *http.Request) (string, string, error) {
		if len(r.Header.Values("Authorization")) == 0 {
			return server.ClientFormHandler(r)
		}
		return server.ClientBasicHandler(r)
	}
	for _, c := range clients {
		m.clients[c.ID] = c
	}
	if err := h.store.ReconcileMCP(ctx, slices.Sorted(maps.Keys(m.clients)), m.resource); err != nil {
		return errors.New("cannot reconcile MCP registrations")
	}
	h.mcp = m
	return nil
}

func mcpJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

// serveMCP runs before REST bearer routing. Only a browser navigation to
// /oauth/authorize may enter from another site. Consent always requires Origin.
func (h *hosted) serveMCP(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.EscapedPath()
	switch path {
	case mcpPath, resourceInfoPath, issuerInfoPath, authorizePath, consentPath, tokenPath:
	default:
		return false
	}
	if r.Host != h.origin.Host || (path != authorizePath || r.Method != "GET") && !sameOrigin(r, h.origin.String()) {
		http.Error(w, "untrusted request", 403)
		return true
	}
	if path != authorizePath && (r.URL.RawQuery != "" || r.URL.ForceQuery) || path != mcpPath && path != tokenPath && len(r.Header.Values("Authorization")) != 0 {
		http.Error(w, "unexpected credentials or query", 400)
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	m := h.mcp
	scopes := grantedNames(analysisGrants)
	switch {
	case path == mcpPath:
		h.handleMCP(w, r)
	case path == resourceInfoPath && r.Method == "GET":
		mcpJSON(w, 200, map[string]any{"resource": m.resource, "authorization_servers": []string{m.issuer}, "scopes_supported": scopes, "bearer_methods_supported": []string{"header"}})
	case path == issuerInfoPath && r.Method == "GET":
		mcpJSON(w, 200, map[string]any{"issuer": m.issuer, "authorization_endpoint": m.issuer + authorizePath, "token_endpoint": m.issuer + tokenPath,
			"scopes_supported": scopes, "response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"},
			"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"}, "code_challenge_methods_supported": []string{"S256"}, "authorization_response_iss_parameter_supported": true})
	case path == authorizePath && r.Method == "GET":
		h.authorizeClient(w, r)
	case path == consentPath && (r.Method == "POST" || r.Method == "GET"):
		h.consent(w, r)
	case path == tokenPath && r.Method == "POST":
		h.issueToken(w, r)
	default:
		allow := "GET"
		if path == tokenPath {
			allow = "POST"
		} else if path == consentPath {
			allow = "GET, POST"
		}
		w.Header().Set("Allow", allow)
		http.Error(w, "unsupported method", 405)
	}
	return true
}

func oauthForm(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == "POST" {
		kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if kind != "application/x-www-form-urlencoded" || len(r.Header.Values("Content-Type")) != 1 {
			return false
		}
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	}
	if len(r.URL.RawQuery) > 8192 || r.ParseForm() != nil {
		return false
	}
	for key, values := range r.Form {
		if len(values) != 1 || key == "access_token" || key == "api_key" {
			return false
		}
	}
	return true
}

func (m *mcpService) redirect(w http.ResponseWriter, a *server.AuthorizeRequest, name, value string) {
	// Only previously validated exact callback URLs can reach this point.
	target, _ := m.oauth.GetRedirectURI(a, map[string]any{"iss": m.issuer, name: value})
	w.Header().Set("Location", target)
	w.WriteHeader(http.StatusSeeOther)
}

func (h *hosted) authorizeClient(w http.ResponseWriter, r *http.Request) {
	m := h.mcp
	source, ok := h.loginSource(r)
	if !ok || !oauthForm(w, r) || r.Form.Has("client_secret") || r.Form.Has("refresh_token") || r.Form.Has("code_verifier") {
		http.Error(w, "invalid authorization request", 400)
		return
	}
	c, ok := m.clients[r.Form.Get("client_id")]
	if !ok || r.Form.Get("redirect_uri") != c.RedirectURI {
		http.Error(w, "unregistered client or callback", 400)
		return
	}
	a, err := m.oauth.ValidationAuthorizeRequest(r)
	if err != nil || !pkceChallenge.MatchString(a.CodeChallenge) || len(a.State) > 2048 {
		code := "invalid_request"
		// The library reports a disabled response type as unauthorized_client.
		if r.Form.Get("response_type") != "" && (errors.Is(err, oautherrors.ErrUnsupportedResponseType) || errors.Is(err, oautherrors.ErrUnauthorizedClient)) {
			code = "unsupported_response_type"
		}
		m.redirect(w, &server.AuthorizeRequest{ClientID: c.ID, ResponseType: oauth.Code, RedirectURI: c.RedirectURI, State: r.Form.Get("state")}, "error", code)
		return
	}
	if r.Form.Get("resource") != m.resource {
		m.redirect(w, a, "error", "invalid_target")
		return
	}
	grants, err := parseGrants(strings.Split(a.Scope, " "))
	if err != nil || grants&^analysisGrants != 0 {
		m.redirect(w, a, "error", "invalid_scope")
		return
	}
	a.Request = nil // Never retain headers, cookies or raw URLs.
	now := h.now()
	key := rand.Text()
	h.mu.Lock()
	delete(m.requests, h.cookie(r, "consent"))
	count := 0
	for id, f := range m.requests {
		if !now.Before(f.expires) {
			delete(m.requests, id)
		} else if f.source == source {
			count++
		}
	}
	if len(m.requests) >= maxPending || count >= maxPendingPerSource {
		h.mu.Unlock()
		http.Error(w, "too many pending authorizations", 429)
		return
	}
	m.requests[key] = consentRequest{auth: a, grants: grants, source: source, ticket: rand.Text(), expires: now.Add(loginTTL)}
	h.mu.Unlock()
	h.setCookie(w, "consent", key, loginTTL)
	http.ServeFileFS(w, r, files, "static/mcp-continue.html")
}

func (h *hosted) consent(w http.ResponseWriter, r *http.Request) {
	key, token := h.cookie(r, "consent"), h.cookie(r, "session")
	h.mu.Lock()
	f, ok := h.mcp.requests[key]
	current, signedIn := h.sessions[token]
	h.mu.Unlock()
	if !ok || !h.now().Before(f.expires) {
		http.Error(w, "authorization expired", 400)
		return
	}
	if signedIn && h.now().Before(current.expires) {
		err := h.checkSessionAccess(r, token, current)
		if err != nil && !errors.Is(err, storage.ErrAccessRevoked) {
			http.Error(w, "authentication unavailable", 503)
			return
		}
		signedIn = err == nil
	} else {
		signedIn = false
	}
	if !signedIn {
		if r.Method == "GET" {
			h.start(w, r)
		} else {
			http.Error(w, "sign in required", 401)
		}
		return
	}
	if r.Method == "GET" {
		// A form submitted under no-referrer sends a null Origin. Retain
		// same-origin checks and allow only the registered return navigation.
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Content-Security-Policy", w.Header().Get("Content-Security-Policy")+" "+f.auth.RedirectURI)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = consentPage.Execute(w, map[string]any{"Account": current.label, "Client": f.auth.ClientID, "Ticket": f.ticket, "View": current.view,
			"Read": f.grants&storage.PlansRead != 0, "Run": f.grants&storage.ProjectionsRun != 0})
		return
	}
	if r.Header.Get("Origin") != h.mcp.issuer || !oauthForm(w, r) || r.Form.Get("ticket") != f.ticket || r.Form.Get("view") != current.view {
		http.Error(w, "invalid consent", 403)
		return
	}
	// Bind the code to this version even if there is no active connection.
	expectedVersion, err := current.owner.MCPConsentVersion(r.Context(), f.auth.ClientID)
	if err != nil {
		http.Error(w, "access unavailable", 503)
		return
	}
	// Atomically consume the browser ticket and issue a one-use code. Only
	// acknowledgment of a valid code can replace a previous connection.
	now := h.now()
	h.mu.Lock()
	if h.sessions[token].view != current.view || h.mcp.requests[key].ticket != f.ticket || !now.Before(current.expires) || !now.Before(f.expires) {
		h.mu.Unlock()
		http.Error(w, "authorization expired", 400)
		return
	}
	delete(h.mcp.requests, key)
	// Let the cookie expire. A late 303 must not clear a newer tab's cookie.
	// A 303 after this form may navigate to the registered client.
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
	var grants storage.GrantSet
	if r.Form.Get("read") == "yes" {
		grants |= storage.PlansRead
	}
	if r.Form.Get("run") == "yes" {
		grants |= storage.ProjectionsRun
	}
	seconds, _ := strconv.Atoi(r.Form.Get("duration"))
	if r.Form.Get("decision") != "allow" || grants == 0 || grants&^f.grants != 0 || !storage.ValidLifetime(int64(seconds)) {
		h.mu.Unlock()
		h.mcp.redirect(w, f.auth, "error", "access_denied")
		return
	}
	maps.DeleteFunc(h.mcp.codes, func(_ string, c approval) bool {
		return !now.Before(c.approved.Add(time.Minute)) || c.client == f.auth.ClientID && current.owner.SameOwner(c.owner)
	})
	if len(h.mcp.codes) >= maxPending {
		h.mu.Unlock()
		h.mcp.redirect(w, f.auth, "error", "temporarily_unavailable")
		return
	}
	code := rand.Text()
	h.mcp.codes[code] = approval{owner: current.owner, expectedVersion: expectedVersion, client: f.auth.ClientID, grants: grants, challenge: f.auth.CodeChallenge, approved: now, expires: now.Add(time.Duration(seconds) * time.Second)}
	h.mu.Unlock()
	h.mcp.redirect(w, f.auth, "code", code)
}

// Claim a code exactly once. Never hold the browser mutex during SQL work.
func (h *hosted) consumeCode(c config.MCPClient, t *oauth.TokenGenerateRequest) (approval, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	grant, found := h.mcp.codes[t.Code]
	if !found || grant.client != c.ID || t.RedirectURI != c.RedirectURI || !h.now().Before(grant.approved.Add(time.Minute)) ||
		!pkceVerifier.MatchString(t.CodeVerifier) || !oauth.CodeChallengeS256.Validate(grant.challenge, t.CodeVerifier) {
		return approval{}, false
	}
	delete(h.mcp.codes, t.Code)
	return grant, true
}

func (h *hosted) issueToken(w http.ResponseWriter, r *http.Request) {
	m := h.mcp
	fail := func(code string) { mcpJSON(w, 400, map[string]string{"error": code}) }
	if !oauthForm(w, r) || len(r.Header.Values("Cookie")) != 0 || len(r.Header.Values("Authorization")) > 1 ||
		(len(r.Header.Values("Authorization")) > 0 && (r.Form.Has("client_id") || r.Form.Has("client_secret"))) {
		fail("invalid_request")
		return
	}
	if r.Form.Get("resource") != m.resource {
		fail("invalid_target")
		return
	}
	// Reject unsupported flows before validation specific to those flows.
	if gt := oauth.GrantType(r.Form.Get("grant_type")); gt != "" && !m.oauth.CheckGrantType(gt) {
		fail("unsupported_grant_type")
		return
	}
	// OAuth 2.1 permits omitting redirect_uri during exchange. The library
	// expects it, and there is exactly one registered URI per client.
	if r.Form.Get("grant_type") == "authorization_code" && !r.Form.Has("redirect_uri") {
		id, _, _ := m.oauth.ClientInfoHandler(r)
		r.Form.Set("redirect_uri", m.clients[id].RedirectURI)
	}
	gt, t, err := m.oauth.ValidationTokenRequest(r)
	invalidClient := func() {
		w.Header().Set("WWW-Authenticate", `Basic realm="Finplan"`)
		mcpJSON(w, 401, map[string]string{"error": "invalid_client"})
	}
	if errors.Is(err, oautherrors.ErrInvalidClient) {
		invalidClient()
		return
	}
	if err != nil {
		fail("invalid_request")
		return
	}
	c, ok := m.clients[t.ClientID]
	if !ok || subtle.ConstantTimeCompare([]byte(t.ClientSecret), []byte(c.Secret)) != 1 {
		invalidClient()
		return
	}
	var tokens storage.MCPTokens
	if gt == oauth.AuthorizationCode {
		grant, ok := h.consumeCode(c, t)
		if !ok {
			fail("invalid_grant")
			return
		}
		tokens, err = grant.owner.GrantMCP(r.Context(), c.ID, grant.grants, grant.approved, grant.expires, m.resource, grant.expectedVersion)
	} else {
		if t.Scope != "" {
			fail("invalid_scope")
			return
		}
		tokens, err = h.store.RefreshMCP(r.Context(), c.ID, t.Refresh, m.resource)
	}
	if errors.Is(err, storage.ErrAccessRevoked) || errors.Is(err, storage.ErrInvalid) {
		fail("invalid_grant")
		return
	}
	if err != nil {
		mcpJSON(w, 500, map[string]string{"error": "server_error"})
		return
	}
	w.Header().Set("Pragma", "no-cache")
	mcpJSON(w, 200, m.oauth.GetTokenData(&models.Token{Access: tokens.Access, Refresh: tokens.Refresh,
		AccessExpiresIn: max(0, tokens.Expires.Sub(h.now())), Scope: strings.Join(grantedNames(tokens.Grants), " ")}))
}
