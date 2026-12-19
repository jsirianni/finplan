package web

import (
	"errors"
	"net/http"
	"time"

	"finplan/internal/storage"
)

var errMCPConnectionNotFound = errors.New("connection not found")

type mcpConnection struct {
	ID, Client           string
	Grants               []string
	CreatedAt, ExpiresAt time.Time
	LastUsedAt           *time.Time
}

type mcpActivityPage struct {
	Items      []storage.MCPEvent
	NextCursor *string
}

// Only the signed-in owner's HTTPS browser mux gets these routes. Neither
// REST keys nor the app's own access tokens can inspect or revoke grants.
func (h *hosted) mcpRoutes(mux routeRegistrar, owner *storage.Store) {
	const path = base + "mcp-connections"
	mux.HandleFunc("GET "+path, endpoint(func(r *http.Request) (any, error) {
		if r.URL.RawQuery != "" {
			return nil, storage.ErrInvalid
		}
		grants, err := owner.MCPGrants(r.Context())
		out := make([]mcpConnection, len(grants))
		for i, g := range grants {
			out[i] = mcpConnection{
				ID: g.ID, Client: g.Client, Grants: grantedNames(g.Grants),
				CreatedAt: g.CreatedAt, ExpiresAt: g.ExpiresAt, LastUsedAt: g.LastUsedAt,
			}
		}
		return out, err
	}))
	mux.HandleFunc("DELETE "+path+"/{id}", endpoint(func(r *http.Request) (any, error) {
		if r.URL.RawQuery != "" {
			return nil, storage.ErrInvalid
		}
		err := owner.DisconnectMCP(r.Context(), r.PathValue("id"))
		if errors.Is(err, storage.ErrNotFound) {
			return nil, errMCPConnectionNotFound
		}
		return nil, err
	}))
	mux.HandleFunc("GET "+base+"mcp-activity", endpoint(func(r *http.Request) (any, error) {
		cursor, err := activityCursor(r)
		if err != nil {
			return nil, err
		}
		events, next, err := owner.MCPHistory(r.Context(), cursor)
		return mcpActivityPage{events, next}, err
	}))
}
