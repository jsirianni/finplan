package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"finplan/internal/storage"
)

var errSessionExpired = errors.New("sign in required")

// keyRoutes is mounted only on an HTTPS browser session's mux.
func (h *hosted) keyRoutes(mux routeRegistrar, owner *storage.Store, token string) {
	const path = base + "api-keys"
	mux.HandleFunc("GET "+path, endpoint(func(r *http.Request) (any, error) {
		offset, err := pageOffset(r)
		if err != nil {
			return nil, err
		}
		return owner.APIKeysPage(r.Context(), offset)
	}))
	mux.HandleFunc("POST "+path, body(func(r *http.Request, input struct{ Name string }) (any, error) {
		// Register after decoding. Removal prevents further registrations,
		// and logout/replacement wait only on this session, outside h.mu.
		h.mu.Lock()
		current, ok := h.sessions[token]
		if !ok || !h.now().Before(current.expires) {
			h.mu.Unlock()
			return nil, errSessionExpired
		}
		current.issuing.Add(1)
		h.mu.Unlock()
		defer current.issuing.Done()
		meta, secret, err := owner.CreateAPIKey(r.Context(), input.Name, func() error {
			h.mu.Lock()
			defer h.mu.Unlock()
			if _, ok := h.sessions[token]; !ok || !h.now().Before(current.expires) {
				return errSessionExpired
			}
			return nil
		})
		return struct {
			storage.APIKey
			Secret string
		}{meta, secret}, err
	}))
	mux.HandleFunc("DELETE "+path+"/{id}", endpoint(func(r *http.Request) (any, error) {
		return nil, owner.RevokeAPIKey(r.Context(), r.PathValue("id"))
	}))
}

func (h *hosted) bearer(w http.ResponseWriter, r *http.Request, auth []string) {
	// The public origin describes the TLS proxy. Never trust forwarded headers.
	scheme, secret, _ := strings.Cut(auth[0], " ")
	if h.origin.Scheme != "https" || len(auth) != 1 || !strings.EqualFold(scheme, "Bearer") ||
		secret == "" || len(r.Header.Values("Cookie")) != 0 || len(r.Header.Values("X-Finplan-View")) != 0 {
		http.Error(w, "expected one bearer credential over HTTPS", http.StatusUnauthorized)
		return
	}
	// Leave the data endpoint its own 25s budget within the 30s server deadline.
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	owner, err := h.store.ForAPIKey(ctx, secret)
	if errors.Is(err, storage.ErrAPIKeyNotFound) {
		http.Error(w, "invalid API key", http.StatusUnauthorized)
		return
	}
	if err != nil {
		http.Error(w, "authentication unavailable", http.StatusInternalServerError)
		return
	}
	mux := http.NewServeMux()
	dataRoutes(mux, owner)
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "API keys only authorize data endpoints", http.StatusForbidden)
	})
	mux.ServeHTTP(w, r)
}
