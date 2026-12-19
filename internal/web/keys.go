package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"finplan/internal/storage"
)

var errSessionExpired = errors.New("sign in required")

// keyRoutes is mounted only on an HTTPS browser session's mux.
func (h *hosted) keyRoutes(mux routeRegistrar, owner *storage.Store, token string) {
	mux.HandleFunc("GET "+base+"api-key-activity", activityPage(owner))
	const path = base + "api-keys"
	mux.HandleFunc("GET "+path, endpoint(func(r *http.Request) (any, error) {
		offset, err := pageOffset(r)
		if err != nil {
			return nil, err
		}
		keys, err := owner.APIKeysPage(r.Context(), offset)
		result := make([]keyMetadata, len(keys))
		for i, key := range keys {
			result[i] = publicKey(key)
		}
		return result, err
	}))
	mux.HandleFunc("POST "+path, body(func(r *http.Request, raw json.RawMessage) (any, error) {
		var input struct {
			Name            string
			Grants          []string
			LifetimeSeconds int64
		}
		if r.URL.RawQuery != "" || r.URL.ForceQuery || !utf8.Valid(raw) || !decodeReplacement(raw, &input) {
			return nil, storage.ErrInvalid
		}
		grants, err := parseGrants(input.Grants)
		if err != nil {
			return nil, err
		}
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
		meta, secret, err := owner.CreateAPIKey(r.Context(), input.Name, grants, input.LifetimeSeconds, func() error {
			h.mu.Lock()
			defer h.mu.Unlock()
			if _, ok := h.sessions[token]; !ok || !h.now().Before(current.expires) {
				return errSessionExpired
			}
			return nil
		})
		return struct {
			keyMetadata
			Secret string
		}{publicKey(meta), secret}, err
	}))
	mux.HandleFunc("DELETE "+path+"/{id}", endpoint(func(r *http.Request) (any, error) {
		return nil, owner.RevokeAPIKey(r.Context(), r.PathValue("id"))
	}))
}

func (h *hosted) bearer(w http.ResponseWriter, r *http.Request, auth []string) {
	start := time.Now()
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
	owner, grants, err := h.store.ForAPIKey(ctx, secret)
	if errors.Is(err, storage.ErrKeyRetirement) {
		h.maintenance.warn(&h.maintenance.cleanup, "cleanup_failed")
	}
	if errors.Is(err, storage.ErrAPIKeyNotFound) {
		http.Error(w, "invalid API key", http.StatusUnauthorized)
		return
	}
	if err != nil {
		http.Error(w, "authentication unavailable", http.StatusInternalServerError)
		return
	}
	mux := http.NewServeMux()
	dataRoutes(bearerRoutes{mux, grants}, owner)
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		w.(*activityWriter).matched = true
		http.Error(w, "API keys only authorize data endpoints", http.StatusForbidden)
	})
	h.dispatch(w, r, mux, owner, start)
}
