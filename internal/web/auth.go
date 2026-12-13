package web

import (
	"context"
	"crypto/rand"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"finplan/internal/storage"
	"golang.org/x/oauth2"
)

// Callback is the sole cross-site entry point.
const Callback = "/auth/callback"

const loginTTL = 5 * time.Minute

type pending struct {
	state, nonce, verifier string
	expires                time.Time
}

// View is a public generation marker, never a credential. It prevents a page
// left open in another tab from submitting changes after an account switch.
type sessionInfo struct {
	Label, View string
	Expires     int64
}

type session struct {
	info sessionInfo
	app  http.Handler
}

type hosted struct {
	store    *storage.Store
	origin   url.URL
	provider Provider
	ttl      time.Duration
	now      func() time.Time
	mu       sync.Mutex
	pending  map[string]pending
	sessions map[string]session
}

// Hosted protects every route except the sign-in page and provider round trip.
// Sessions and pending flows belong to this process and vanish on restart.
func Hosted(store *storage.Store, origin url.URL, ttl time.Duration, provider Provider) http.Handler {
	h := &hosted{store: store, origin: origin, ttl: ttl, provider: provider, now: time.Now,
		pending: make(map[string]pending), sessions: make(map[string]session)}
	return boundary(h.serve)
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
	http.SetCookie(w, &http.Cookie{Name: h.cookieName(kind), Value: value, Path: "/", HttpOnly: true,
		Secure: h.origin.Scheme == "https", SameSite: http.SameSiteLaxMode, MaxAge: int(ttl / time.Second)})
}

func (h *hosted) serve(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	callback := r.Method == "GET" && r.URL.EscapedPath() == Callback
	if r.Host != h.origin.Host || !callback && (!sameOrigin(r, h.origin.String()) ||
		(r.Method != "GET" && r.Method != "HEAD" && r.Header.Get("Origin") == "")) {
		http.Error(w, "untrusted request", http.StatusForbidden)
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
	if ok && h.now().Unix() >= current.info.Expires {
		delete(h.sessions, key)
		ok = false
	}
	h.mu.Unlock()
	if !ok && r.Method == "GET" && path == "/" {
		http.ServeFileFS(w, r, files, "static/login.html")
		return
	}
	if !ok || strings.HasPrefix(path, "/api/") && path != "/api/v1/session" && r.Header.Get("X-Finplan-View") != current.info.View {
		http.Error(w, "sign in required", http.StatusUnauthorized)
		return
	}
	if r.Method == "POST" && path == "/api/v1/logout" {
		h.mu.Lock()
		delete(h.sessions, key)
		delete(h.pending, h.cookie(r, "flow"))
		h.mu.Unlock()
		h.setCookie(w, "session", "", -time.Second)
		h.setCookie(w, "flow", "", -time.Second)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	current.app.ServeHTTP(w, r)
}

func (h *hosted) start(w http.ResponseWriter, r *http.Request) {
	key := rand.Text()
	now := h.now()
	flow := pending{rand.Text(), rand.Text(), oauth2.GenerateVerifier(), now.Add(loginTTL)}
	h.mu.Lock()
	delete(h.pending, h.cookie(r, "flow"))
	maps.DeleteFunc(h.pending, func(_ string, f pending) bool { return !now.Before(f.expires) })
	maps.DeleteFunc(h.sessions, func(_ string, s session) bool { return now.Unix() >= s.info.Expires })
	if len(h.pending) >= 4096 {
		h.mu.Unlock()
		http.Error(w, "too many pending logins", http.StatusTooManyRequests)
		return
	}
	h.pending[key] = flow
	h.mu.Unlock()
	h.setCookie(w, "flow", key, loginTTL)
	http.Redirect(w, r, h.provider.LoginURL(flow.state, flow.nonce, flow.verifier), http.StatusFound)
}

func (h *hosted) finish(w http.ResponseWriter, r *http.Request) {
	key := h.cookie(r, "flow")
	h.mu.Lock()
	flow, ok := h.pending[key]
	delete(h.pending, key)
	h.mu.Unlock()
	h.setCookie(w, "flow", "", -time.Second)
	q, err := url.ParseQuery(r.URL.RawQuery)
	if !ok || !h.now().Before(flow.expires) || err != nil || q.Has("error") || len(q["state"]) != 1 || q.Get("state") != flow.state ||
		len(q["code"]) != 1 || q.Get("code") == "" {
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
	owner, err := h.store.ForIdentity(id.Provider, id.Issuer, id.Subject)
	if err != nil {
		http.Error(w, "account unavailable", http.StatusInternalServerError)
		return
	}
	info := sessionInfo{id.Label, rand.Text(), h.now().Add(h.ttl).Unix()}
	current := session{info, application(owner, info)}
	token := rand.Text()
	h.mu.Lock()
	delete(h.sessions, h.cookie(r, "session"))
	h.sessions[token] = current
	h.mu.Unlock()
	h.setCookie(w, "session", token, h.ttl)
	// End the cross-site navigation chain before requesting the private UI.
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	http.ServeFileFS(w, r, files, "static/continue.html")
}
