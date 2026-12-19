package web

import (
	"context"
	"crypto/rand"
	"errors"
	"maps"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"finplan/internal/storage"
	"golang.org/x/oauth2"
)

// Callback is the cross-site return from Google.
const Callback = "/auth/callback"

const (
	logoutRoute         = "POST " + base + "logout"
	loginTTL            = 5 * time.Minute
	maxPending          = 4096
	maxPendingPerSource = 32
	maxSessions         = 4096
)

type pending struct {
	consent                string
	source                 netip.Addr
	state, nonce, verifier string
	expires                time.Time
	verifying              bool
}

// View is a public generation marker, never a credential. It prevents a page
// left open in another tab from submitting changes after an account switch.
type sessionInfo struct {
	Label, View string
	Expires     int64
	RemainingMS int64
	APIKeys     bool
	MCP         bool `json:",omitempty"`
}

type session struct {
	label   string
	owner   *storage.Store
	issuing *sync.WaitGroup
	view    string
	expires time.Time
	app     http.Handler
}

type hosted struct {
	mcp         *mcpService
	maintenance activityMaintenance
	loginProxy  netip.Addr
	store       *storage.Store
	origin      url.URL
	provider    Provider
	ttl         time.Duration
	now         func() time.Time
	mu          sync.Mutex
	nextSweep   time.Time
	pending     map[string]pending
	sessions    map[string]session
}

// Hosted protects every route except docs, the sign-in page and provider round trip.
// Sessions and pending flows belong to this process and vanish on restart.
func Hosted(store *storage.Store, origin url.URL, ttl time.Duration, provider Provider) http.Handler {
	return HostedWithProxy(store, origin, ttl, provider, netip.MustParseAddr("127.0.0.1"), nil)
}

// HostedWithProxy accepts a single client address from the specified TLS proxy.
func HostedWithProxy(store *storage.Store, origin url.URL, ttl time.Duration, provider Provider, proxy netip.Addr, report func(string, ...any)) http.Handler {
	return boundary(newHosted(store, origin, ttl, provider, proxy, report).serve)
}

func newHosted(store *storage.Store, origin url.URL, ttl time.Duration, provider Provider, proxy netip.Addr, report func(string, ...any)) *hosted {
	h := &hosted{loginProxy: proxy, store: store, origin: origin, ttl: ttl, provider: provider, now: time.Now,
		pending: make(map[string]pending), sessions: make(map[string]session)}
	h.maintenance.report = report
	return h
}

func (h *hosted) cookieName(kind string) string {
	if h.origin.Scheme == "https" {
		return "__Host-finplan-" + kind
	}
	return "finplan-" + kind
}

func (h *hosted) cookie(r *http.Request, kind string) string {
	c, err := r.Cookie(h.cookieName(kind))
	if err != nil {
		return ""
	}
	return c.Value
}

func (h *hosted) setCookie(w http.ResponseWriter, kind, value string, ttl time.Duration) {
	// #nosec G124 -- Hosted configuration permits HTTP only on localhost and 127.0.0.1.
	http.SetCookie(w, &http.Cookie{Name: h.cookieName(kind), Value: value, Path: "/", HttpOnly: true,
		Secure: h.origin.Scheme == "https", SameSite: http.SameSiteLaxMode, MaxAge: int(ttl / time.Second)})
}

func requireSignIn(w http.ResponseWriter, r *http.Request) {
	if r.Method == "GET" && r.URL.Path == "/" {
		http.ServeFileFS(w, r, files, "static/login.html")
		return
	}
	http.Error(w, "sign in required", http.StatusUnauthorized)
}

func (h *hosted) serve(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	path := r.URL.Path
	auth := r.Header.Values("Authorization")
	if h.mcp != nil && h.serveMCP(w, r) {
		return
	}
	callback := len(auth) == 0 && r.Method == "GET" && r.URL.EscapedPath() == Callback
	browserWrite := len(auth) == 0 && r.Method != "GET" && r.Method != "HEAD"
	if r.Host != h.origin.Host || !callback && (!sameOrigin(r, h.origin.String()) ||
		(browserWrite && r.Header.Get("Origin") == "")) {
		http.Error(w, "untrusted request", http.StatusForbidden)
		return
	}
	// Never fall back to browser authentication when a credential was supplied.
	if len(auth) != 0 {
		h.bearer(w, r, auth)
		return
	}
	if serveDocs(w, r) {
		return
	}
	switch {
	case callback:
		h.finish(w, r)
		return
	case r.Method == "GET" && path == "/auth/login":
		h.start(w, r)
		return
	case r.Method == "GET" && path == "/style.css":
		http.ServeFileFS(w, r, files, "static/style.css")
		return
	}
	key := h.cookie(r, "session")
	h.mu.Lock()
	current, ok := h.sessions[key]
	if ok && !h.now().Before(current.expires) {
		delete(h.sessions, key)
		ok = false
	}
	if strings.HasPrefix(path, "/api/") && path != "/api/v1/session" && r.Header.Get("X-Finplan-View") != current.view {
		ok = false
	}
	logout := ok && r.Method+" "+path == logoutRoute
	if logout {
		delete(h.sessions, key)
		delete(h.pending, h.cookie(r, "flow"))
		if h.mcp != nil {
			delete(h.mcp.requests, h.cookie(r, "consent"))
		}
	}
	h.mu.Unlock()
	if !ok {
		requireSignIn(w, r)
		return
	}
	if logout {
		current.issuing.Wait()
		h.setCookie(w, "session", "", -time.Second)
		h.setCookie(w, "flow", "", -time.Second)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	err := h.checkSessionAccess(r, key, current)
	if errors.Is(err, storage.ErrAccessRevoked) {
		requireSignIn(w, r)
		return
	}
	if err != nil {
		http.Error(w, "authentication unavailable", http.StatusInternalServerError)
		return
	}
	h.dispatch(w, r, current.app, nil, start)
}

// Suspension is durable across processes. Do not hold the session lock
// while checking the owner's current access generation.
func (h *hosted) checkSessionAccess(r *http.Request, key string, current session) error {
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	err := current.owner.CheckAccess(ctx)
	if errors.Is(err, storage.ErrAccessRevoked) {
		h.mu.Lock()
		delete(h.sessions, key)
		h.mu.Unlock()
	}
	return err
}

// Direct connections use their peer. Only a configured TLS terminator
// may supply the dedicated, overwritten source header for plaintext upstreams.
func (h *hosted) loginSource(r *http.Request) (netip.Addr, bool) {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}, false
	}
	addr := peer.Addr().Unmap()
	if h.origin.Scheme == "https" && r.TLS == nil {
		values := r.Header.Values("X-Finplan-Client-IP")
		if addr != h.loginProxy || len(values) != 1 {
			return netip.Addr{}, false
		}
		addr, err = netip.ParseAddr(values[0])
		if err != nil || addr.Zone() != "" || addr.IsUnspecified() {
			return netip.Addr{}, false
		}
		addr = addr.Unmap()
	}
	// Keep rotating IPv6 privacy addresses on the same subnet together.
	if addr.Is6() {
		addr = netip.PrefixFrom(addr, 64).Masked().Addr()
	}
	return addr, true
}

func (h *hosted) start(w http.ResponseWriter, r *http.Request) {
	source, ok := h.loginSource(r)
	if !ok {
		http.Error(w, "trusted login source required", http.StatusForbidden)
		return
	}
	key := rand.Text()
	now := h.now()
	flow := pending{source: source, state: rand.Text(), nonce: rand.Text(), verifier: oauth2.GenerateVerifier(), expires: now.Add(loginTTL)}
	if r.URL.Path == consentPath {
		flow.consent = h.cookie(r, "consent")
	}
	h.mu.Lock()
	previous := h.cookie(r, "flow")
	// Sweep on demand at most once per minute. Both maps are capped, and
	// lookups always enforce expiry even between sweeps.
	if !now.Before(h.nextSweep) {
		h.nextSweep = now.Add(time.Minute)
		maps.DeleteFunc(h.pending, func(_ string, f pending) bool { return !now.Before(f.expires) })
		maps.DeleteFunc(h.sessions, func(_ string, s session) bool { return !now.Before(s.expires) })
	}
	// Count only live flows. The global cap bounds this scan and there is
	// no separate map of client addresses to expire or exhaust.
	count := 0
	for token, f := range h.pending {
		if token != previous && f.source == source && now.Before(f.expires) {
			count++
		}
	}
	_, replacing := h.pending[previous]
	if count >= maxPendingPerSource || (!replacing && len(h.pending) >= maxPending) {
		h.mu.Unlock()
		http.Error(w, "too many pending logins", http.StatusTooManyRequests)
		return
	}
	delete(h.pending, previous)
	h.pending[key] = flow
	h.mu.Unlock()
	h.setCookie(w, "flow", key, loginTTL)
	http.Redirect(w, r, h.provider.LoginURL(flow.state, flow.nonce, flow.verifier), http.StatusFound)
}

func (h *hosted) finish(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	key := h.cookie(r, "flow")
	h.mu.Lock()
	flow, ok := h.pending[key]
	if err != nil || !ok || flow.verifying || len(q["state"]) != 1 || q.Get("state") != flow.state {
		h.mu.Unlock()
		http.Error(w, "invalid or expired sign-in", http.StatusBadRequest)
		return
	}
	// Claim the callback once, but leave it cancellable by logout or a
	// replacement login while the provider and database are busy.
	flow.verifying = true
	h.pending[key] = flow
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.pending, key)
		h.mu.Unlock()
	}()
	// Consume only the server-side entry. A late response could otherwise
	// delete the shared cookie already set by a newer tab. The cookie
	// expires after five minutes or is replaced on the next login.
	if !h.now().Before(flow.expires) || q.Has("error") || len(q["code"]) != 1 || q.Get("code") == "" {
		http.Error(w, "invalid or expired sign-in", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	id, err := h.provider.Verify(ctx, q.Get("code"), flow.nonce, flow.verifier)
	if err != nil {
		http.Error(w, "sign-in failed", http.StatusUnauthorized)
		return
	}
	owner, err := h.store.ForIdentity(ctx, id.Provider, id.Issuer, id.Subject)
	if errors.Is(err, storage.ErrAccessRevoked) {
		http.Error(w, "sign-in failed", http.StatusUnauthorized)
		return
	}
	if err != nil {
		http.Error(w, "account unavailable", http.StatusInternalServerError)
		return
	}
	view, token := rand.Text(), rand.Text()
	expires := h.now().Add(h.ttl)
	app := application(owner, func() sessionInfo {
		return sessionInfo{Label: id.Label, View: view, Expires: expires.Unix(), APIKeys: h.origin.Scheme == "https", MCP: h.mcp != nil,
			RemainingMS: max(0, expires.Sub(h.now()).Milliseconds())}
	})
	if h.origin.Scheme == "https" {
		h.keyRoutes(app, owner, token)
		if h.mcp != nil {
			h.mcpRoutes(app, owner)
		}
	}
	h.mu.Lock()
	if _, ok := h.pending[key]; !ok || !h.now().Before(flow.expires) {
		h.mu.Unlock()
		http.Error(w, "cancelled or expired sign-in", http.StatusBadRequest)
		return
	}
	oldToken := h.cookie(r, "session")
	old := h.sessions[oldToken]
	delete(h.sessions, oldToken)
	if len(h.sessions) >= maxSessions {
		h.mu.Unlock()
		http.Error(w, "too many sessions", http.StatusTooManyRequests)
		return
	}
	h.sessions[token] = session{owner: owner, label: id.Label, view: view, expires: expires, app: app, issuing: new(sync.WaitGroup)}
	h.mu.Unlock()
	if old.issuing != nil {
		old.issuing.Wait()
	}
	h.setCookie(w, "session", token, h.ttl)
	// End the cross-site navigation chain before requesting the private UI.
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if flow.consent != "" && flow.consent == h.cookie(r, "consent") {
		http.ServeFileFS(w, r, files, "static/mcp-continue.html")
		return
	}
	http.ServeFileFS(w, r, files, "static/continue.html")
}
