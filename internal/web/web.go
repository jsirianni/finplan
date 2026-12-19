// Package web serves Finplan to local or authenticated same-origin browsers.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"finplan/internal/finance"
	"finplan/internal/storage"
)

//go:embed static/*
var files embed.FS

// PlanStore keeps request handling independent of the database driver and migrations.
type PlanStore interface {
	ListPage(context.Context, int) ([]storage.Summary, error)
	Get(context.Context, string) (finance.Plan, error)
	Create(context.Context, string) (finance.Plan, error)
	Duplicate(context.Context, string, string) (finance.Plan, error)
	SaveRevision(context.Context, finance.Plan, storage.Operation, int64) (finance.Plan, error)
	GetPair(context.Context, string, string) (finance.Plan, finance.Plan, error)
	RevisionPage(context.Context, string, int64) (storage.RevisionPage, error)
	GetRevision(context.Context, string, int64) (storage.RevisionDetail, error)
	Delete(context.Context, string) error
	Preferences(context.Context) (storage.Preferences, error)
	SetPreferences(context.Context, storage.Preferences) error
}

// New serves the embedded application and API for the given loopback port.
func New(store PlanStore, port int) http.Handler {
	return NewWithOrigin(store, port, "")
}

// NewWithOrigin restricts requests to the configured browser origin or local defaults.
func NewWithOrigin(store PlanStore, port int, publicURL string) http.Handler {
	suffix := ":" + strconv.Itoa(port)
	if port == 80 {
		suffix = ""
	}
	allowed := map[string]string{"localhost" + suffix: "http://localhost" + suffix, "127.0.0.1" + suffix: "http://127.0.0.1" + suffix}
	if publicURL != "" {
		_, host, _ := strings.Cut(publicURL, "://")
		allowed = map[string]string{host: publicURL}
	}
	app := application(store, func() sessionInfo { return sessionInfo{} })
	return boundary(func(w http.ResponseWriter, r *http.Request) {
		expected, ok := allowed[strings.ToLower(r.Host)]
		if !ok || !sameOrigin(r, expected) {
			http.Error(w, "untrusted host or origin", http.StatusForbidden)
			return
		}
		if len(r.Header.Values("Authorization")) != 0 {
			http.Error(w, "API keys require HTTPS and Google sign-in", http.StatusUnauthorized)
			return
		}
		if serveDocs(w, r) {
			return
		}
		app.ServeHTTP(w, r)
	})
}

func sameOrigin(r *http.Request, origin string) bool {
	values := r.Header.Values("Origin")
	return (len(values) == 0 || len(values) == 1 && values[0] == origin) && r.Header.Get("Sec-Fetch-Site") != "cross-site"
}

func boundary(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next(w, r)
	})
}

func application(store PlanStore, info func() sessionInfo) *http.ServeMux {
	mux := http.NewServeMux()
	browserRoutes(mux, store, info)
	return mux
}

type routeRegistrar interface {
	HandleFunc(string, func(http.ResponseWriter, *http.Request))
}

func browserRoutes(mux routeRegistrar, store PlanStore, info func() sessionInfo) {
	for path, file := range map[string]string{"/{$}": "index.html", "/style.css": "style.css", "/app.js": "app.js"} {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, files, "static/"+file) })
	}
	mux.HandleFunc("GET "+base+"session", endpoint(func(*http.Request) (any, error) { return info(), nil }))
	revisionRoutes(mux, store)
	dataRoutes(mux, store)
}

const base = "/api/v1/"

func pageOffset(r *http.Request) (int, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return 0, fmt.Errorf("%w: malformed list query", storage.ErrInvalid)
	}
	values, ok := query["offset"]
	if !ok {
		return 0, nil
	}
	n, err := strconv.ParseUint(values[0], 10, 31)
	if err != nil || len(values) != 1 {
		return 0, fmt.Errorf("%w: offset must be a single nonnegative integer", storage.ErrInvalid)
	}
	return int(n), nil
}

func saveCandidate(ctx context.Context, store PlanStore, p finance.Plan, op storage.Operation, restoreRevision int64) (finance.Plan, error) {
	if _, err := finance.ProjectContext(ctx, p); err != nil {
		return finance.Plan{}, fmt.Errorf("%w: %s", storage.ErrInvalid, err.Error())
	}
	return store.SaveRevision(ctx, p, op, restoreRevision)
}

func dataRoutes(mux routeRegistrar, store PlanStore) {
	mux.HandleFunc("POST "+base+"plans/{id}/assets", editHandler(store, storage.AddAsset))
	mux.HandleFunc("PATCH "+base+"plans/{id}/assets/{position}", editHandler(store, storage.UpdateAsset))
	mux.HandleFunc("POST "+base+"plans/{id}/assets/{position}/remove", editHandler(store, storage.RemoveAsset))
	mux.HandleFunc("POST "+base+"plans/{id}/liabilities", editHandler(store, storage.AddLiability))
	mux.HandleFunc("PATCH "+base+"plans/{id}/liabilities/{position}", editHandler(store, storage.UpdateLiability))
	mux.HandleFunc("POST "+base+"plans/{id}/liabilities/{position}/remove", editHandler(store, storage.RemoveLiability))
	mux.HandleFunc("PATCH "+base+"plans/{id}/people/{position}/income", editHandler(store, storage.UpdateIncome))
	mux.HandleFunc("PATCH "+base+"plans/{id}/spending", editHandler(store, storage.UpdateSpending))
	mux.HandleFunc("POST "+base+"compare", compareHandler(store))

	mux.HandleFunc("GET "+base+"plans", endpoint(func(r *http.Request) (any, error) {
		offset, err := pageOffset(r)
		if err != nil {
			return nil, err
		}
		return store.ListPage(r.Context(), offset)
	}))
	mux.HandleFunc("GET "+base+"plans/{id}", endpoint(func(r *http.Request) (any, error) { return store.Get(r.Context(), r.PathValue("id")) }))
	mux.HandleFunc("DELETE "+base+"plans/{id}", endpoint(func(r *http.Request) (any, error) { return nil, store.Delete(r.Context(), r.PathValue("id")) }))
	type named struct{ Name string }
	mux.HandleFunc("POST "+base+"plans", body(func(r *http.Request, n named) (any, error) { return store.Create(r.Context(), n.Name) }))
	mux.HandleFunc("POST "+base+"plans/{id}/duplicate", body(func(r *http.Request, n named) (any, error) {
		return store.Duplicate(r.Context(), r.PathValue("id"), n.Name)
	}))
	mux.HandleFunc("PUT "+base+"plans/{id}", withProjectionSlot(body(func(r *http.Request, raw json.RawMessage) (any, error) {
		p, err := replacementPlan(raw)
		if err != nil {
			return nil, err
		}
		if p.ID != r.PathValue("id") {
			return nil, fmt.Errorf("%w: plan ID mismatch", storage.ErrInvalid)
		}
		return saveCandidate(r.Context(), store, p, storage.SavePlan, 0)
	})))
	mux.HandleFunc("GET "+base+"preferences", endpoint(func(r *http.Request) (any, error) { return store.Preferences(r.Context()) }))
	mux.HandleFunc("PUT "+base+"preferences", body(func(r *http.Request, raw json.RawMessage) (any, error) {
		var p storage.Preferences
		if !decodeReplacement(raw, &p) || p.Selected == "" || p.Theme == "" {
			return nil, fmt.Errorf("%w: send Selected, Theme and a boolean Real exactly once each", storage.ErrInvalid)
		}
		return p, store.SetPreferences(r.Context(), p)
	}))
	mux.HandleFunc("POST "+base+"project", withProjectionSlot(body(project)))
	mux.HandleFunc("GET "+base+"benefit", endpoint(benefit))
}

// All session, bearer and local muxes share the same process budget.
// Keep the slot through response encoding and the write, including failures.
var projectionSlots = make(chan struct{}, 4)

func withProjectionSlot(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		select {
		case projectionSlots <- struct{}{}:
			defer func() { <-projectionSlots }()
			next(w, r)
		default:
			w.Header().Set("Retry-After", "1")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "Projections are busy. Please retry in one second."})
		}
	}
}

func endpoint(fn func(*http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		// Bound pool waits and database work within the server's 30s write timeout.
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		var v any
		err := ctx.Err()
		if err == nil {
			v, err = fn(r.WithContext(ctx))
			if a, ok := w.(*activityWriter); ok {
				a.result(err)
			}
		}
		// Cancellation overrides any partial result or validation wrapper.
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if errors.Is(err, context.Canceled) {
			w.WriteHeader(http.StatusRequestTimeout)
			return
		}
		if err != nil {
			code, msg := http.StatusInternalServerError, "Database error. Check saved state before retrying a write."
			switch {
			case errors.Is(err, storage.ErrCommitUnknown):
				msg = "The change could not be confirmed. Check saved state before retrying."
			case errors.Is(err, context.DeadlineExceeded):
				code, msg = http.StatusGatewayTimeout, "Request timed out. Check saved state before retrying a write."
			case errors.Is(err, errSessionExpired), errors.Is(err, storage.ErrAccessRevoked):
				code, msg = http.StatusUnauthorized, err.Error()
			case errors.Is(err, storage.ErrInvalid):
				code, msg = http.StatusBadRequest, err.Error()
			case errors.Is(err, storage.ErrNotFound), errors.Is(err, storage.ErrAPIKeyNotFound), errors.Is(err, errMCPConnectionNotFound):
				code, msg = http.StatusNotFound, err.Error()
			case errors.Is(err, storage.ErrKeyExpired), errors.Is(err, storage.ErrConflict), errors.Is(err, storage.ErrPlanLimit), errors.Is(err, storage.ErrKeyLimit):
				code, msg = http.StatusConflict, err.Error()
			}
			w.WriteHeader(code)
			v = map[string]string{"error": msg}
		} else if v == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_ = json.NewEncoder(w).Encode(v)
	}
}

func body[T any](fn func(*http.Request, T) (any, error)) http.HandlerFunc {
	return endpoint(func(r *http.Request) (any, error) {
		typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		var v T
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if typ != "application/json" || dec.Decode(&v) != nil || dec.Decode(new(any)) != io.EOF {
			return nil, fmt.Errorf("%w: expected a single JSON object", storage.ErrInvalid)
		}
		return fn(r, v)
	})
}

func project(r *http.Request, p finance.Plan) (any, error) {
	out, err := calculateProjection(r.Context(), p, r.URL.Query().Get("real") == "true")
	if err != nil {
		return nil, fmt.Errorf("%w: %s", storage.ErrInvalid, err.Error())
	}
	return out, nil
}

func calculateProjection(ctx context.Context, p finance.Plan, realTerms bool) (finance.Projection, error) {
	out, err := finance.ProjectContext(ctx, p)
	if err == nil && realTerms {
		err = out.TodayContext(ctx, p.Inflation)
	}
	return out, err
}

func validBenefitInputs(earnings int64, years, age int) bool {
	return earnings >= 0 && earnings <= finance.MaxMoney && years >= 0 && years <= 80 && age >= 62 && age <= 70
}

func benefit(r *http.Request) (any, error) {
	q := r.URL.Query()
	earnings, e1 := strconv.ParseInt(q.Get("earnings"), 10, 64)
	years, e2 := strconv.Atoi(q.Get("years"))
	age, e3 := strconv.Atoi(q.Get("age"))
	if e1 != nil || e2 != nil || e3 != nil || !validBenefitInputs(earnings, years, age) {
		return nil, fmt.Errorf("%w: enter nonnegative earnings, 0–80 working years and claim age 62–70", storage.ErrInvalid)
	}
	return struct{ Amount int64 }{finance.EstimateBenefit(earnings, years, age)}, nil
}
