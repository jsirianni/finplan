package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"finplan/internal/pgtest"
	"finplan/internal/storage"
	"finplan/internal/testutil"
)

func BenchmarkBearerActivity(b *testing.B) {
	db, err := storage.Open(filepath.Join(b.TempDir(), "keys.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer testutil.Close(b, db)
	owner, err := db.ForIdentity(b.Context(), "fixture", "test", "alice")
	if err != nil {
		b.Fatal(err)
	}
	_, secret, err := owner.CreateAPIKey(b.Context(), "benchmark", 63, 3600, allowBenchmark)
	if err != nil {
		b.Fatal(err)
	}
	other, err := db.ForIdentity(b.Context(), "fixture", "test", "bob")
	if err != nil {
		b.Fatal(err)
	}
	pref, err := owner.Preferences(b.Context())
	if err != nil {
		b.Fatal(err)
	}
	u, _ := url.Parse(origin)
	h := Hosted(db, *u, time.Hour, fixture{})
	for _, tc := range []struct {
		method, path string
		body         any
		status       int
	}{
		{"GET", "plans", nil, 200},
		{"HEAD", "preferences", nil, 200},
		{"GET", "benefit?age=67&years=30&earnings=100", nil, 200},
		{"POST", "project", fullPreviewPlan(), 200},
		{"PUT", "preferences", pref, 200},
		{"GET", "api-keys", nil, 403},
		{"POST", "plans", map[string]string{"Name": "bench"}, http.StatusConflict},
	} {
		if tc.method == "POST" && tc.path == "plans" {
			dbLimits := db.WithLimits(storage.Limits{Plans: 1, Keys: 1})
			h = Hosted(dbLimits, *u, time.Hour, fixture{})
		}
		b.Run(tc.method+tc.path, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				w := httptest.NewRecorder()
				h.ServeHTTP(w, bearerRequest(b.Context(), tc.method, base+tc.path, secret, tc.body))
				if w.Code != tc.status {
					b.Fatal(w.Code)
				}
			}
		})
	}

	for _, owners := range []int{1, 2} {
		second := owner
		if owners == 2 {
			second = other
		}
		_, token, err := second.CreateAPIKey(b.Context(), "second", 63, 3600, allowBenchmark)
		if err != nil {
			b.Fatal(err)
		}
		b.Run(fmt.Sprintf("Mixed%dOwners", owners), func(b *testing.B) {
			var count atomic.Uint64
			b.ReportAllocs()
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					i := count.Add(1)
					if i%4 == 0 {
						if _, err := db.List(b.Context()); err != nil {
							b.Error(err)
						}
						continue
					}
					w := httptest.NewRecorder()
					h.ServeHTTP(w, bearerRequest(b.Context(), "GET", base+"plans", []string{secret, token}[i%2], nil))
					if w.Code != 200 {
						b.Error(w.Code)
					}
				}
			})
		})
	}
}

func allowBenchmark() error { return nil }

func TestParallelBearerActivity(t *testing.T) {
	for _, engine := range []string{"sqlite", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			var db *storage.Store
			var err error
			if engine == "postgres" {
				db, err = storage.OpenPostgres(pgtest.URL(t))
			} else {
				db, err = storage.Open(filepath.Join(t.TempDir(), "mixed.db"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer testutil.Close(t, db)
			u, _ := url.Parse(origin)
			h := Hosted(db, *u, time.Hour, fixture{})
			var owners []*storage.Store
			var keys []string
			for _, name := range []string{"alice", "bob"} {
				owner, err := db.ForIdentity(t.Context(), "fixture", "test", name)
				if err != nil {
					t.Fatal(err)
				}
				owners = append(owners, owner)
				for range 2 {
					_, secret, err := owner.CreateAPIKey(t.Context(), "test", 63, 3600, allowBenchmark)
					if err != nil {
						t.Fatal(err)
					}
					keys = append(keys, secret)
				}
			}
			var wg sync.WaitGroup
			for i, secret := range keys {
				pref, err := owners[i/2].Preferences(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				wg.Go(func() {
					for range 3 {
						for _, r := range []*http.Request{
							bearerRequest(t.Context(), "GET", base+"plans", secret, nil),
							bearerRequest(t.Context(), "HEAD", base+"preferences", secret, nil),
							bearerRequest(t.Context(), "GET", base+"benefit?age=67&years=30&earnings=100", secret, nil),
							bearerRequest(t.Context(), "POST", base+"project", secret, fullPreviewPlan()),
							bearerRequest(t.Context(), "GET", base+"api-keys", secret, nil),
							bearerRequest(t.Context(), "PUT", base+"preferences", secret, pref),
						} {
							w := httptest.NewRecorder()
							h.ServeHTTP(w, r)
							if w.Code != 200 && !(r.URL.Path == base+"api-keys" && w.Code == 403) {
								t.Errorf("status %d", w.Code)
							}
						}
					}
				})
			}
			var samples []time.Duration
			for range 30 {
				start := time.Now()
				if _, err := db.List(t.Context()); err != nil {
					t.Error(err)
				}
				samples = append(samples, time.Since(start))
			}
			wg.Wait()
			slices.Sort(samples)
			t.Logf("unrelated list p50 %s p95 %s", samples[15], samples[28])
			for _, owner := range owners {
				events, _, err := owner.APIKeyActivityPage(t.Context(), "")
				if err != nil || len(events) != 38 {
					t.Fatalf("activity gap: %d, %v", len(events), err)
				}
			}
		})
	}
}
