package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"finplan/internal/storage"
)

func revisionNumber(raw string) (int64, error) {
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 || strconv.FormatInt(n, 10) != raw {
		return 0, fmt.Errorf("%w: expected a positive revision number", storage.ErrInvalid)
	}
	return n, nil
}

// History belongs only to the local owner or a protected browser session.
// Keep these routes separate from the mux registered for bearer credentials.
func revisionRoutes(mux routeRegistrar, store PlanStore) {
	const path = base + "plans/{id}/revisions"
	mux.HandleFunc("GET "+path, endpoint(func(r *http.Request) (any, error) {
		var before int64
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			q, err := url.ParseQuery(r.URL.RawQuery)
			if err != nil || len(q) != 1 || len(q["before"]) != 1 {
				return nil, storage.ErrInvalid
			}
			before, err = revisionNumber(q.Get("before"))
			if err != nil {
				return nil, err
			}
		}
		return store.RevisionPage(r.Context(), r.PathValue("id"), before)
	}))
	mux.HandleFunc("GET "+path+"/{revision}", endpoint(func(r *http.Request) (any, error) {
		n, err := revisionNumber(r.PathValue("revision"))
		if err != nil {
			return nil, err
		}
		return store.GetRevision(r.Context(), r.PathValue("id"), n)
	}))
	mux.HandleFunc("POST "+path+"/{revision}/restore", withProjectionSlot(body(func(r *http.Request, raw json.RawMessage) (any, error) {
		n, err := revisionNumber(r.PathValue("revision"))
		if err != nil {
			return nil, err
		}
		var expected struct{ Revision int64 }
		if r.URL.RawQuery != "" || r.URL.ForceQuery || !decodeReplacement(raw, &expected) || expected.Revision <= 0 {
			return nil, fmt.Errorf("%w: send the expected current Revision", storage.ErrInvalid)
		}
		d, err := store.GetRevision(r.Context(), r.PathValue("id"), n)
		if err != nil {
			return nil, err
		}
		if d.Current.Revision != expected.Revision {
			return nil, storage.ErrConflict
		}
		if n >= d.Current.Revision {
			return nil, fmt.Errorf("%w: choose an earlier revision to restore", storage.ErrInvalid)
		}
		p := d.Historical
		p.ID, p.Name, p.Revision = d.Current.ID, d.Current.Name, expected.Revision
		return saveCandidate(r.Context(), store, p, storage.SavePlan, n)
	})))
}
