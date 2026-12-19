package web

import (
	"cmp"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"finplan/internal/storage"
)

func TestHostedPaginationOverHTTP(t *testing.T) {
	const page = 100
	const count = 2*page + 1
	h := testServer(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	h.store = h.store.WithKeyClock(func() time.Time { return now }).WithLimits(storage.Limits{Plans: count, Keys: count})
	anon := client{t: t, handler: boundary(h.serve)}
	alice, bob := anon.login("alice"), anon.login("bob")
	// A second owner has records with the same names in both collections.
	bob.api("POST", "plans", map[string]string{"Name": "Same"}, 200, nil)
	issue(t, bob, "Same")

	ctx := t.Context()
	owner := h.sessions[alice.cookie.Value].owner
	prefs, err := owner.Preferences(ctx)
	if err != nil {
		t.Fatal(err)
	}
	plans := []storage.Summary{{ID: prefs.Selected, Name: "Baseline", Revision: 1}}
	// Keep the wire contract independent of storage.APIKey. A new exported
	// field on the production type must not silently enter the expected JSON.
	type publicKey struct {
		ID, Name, Masked     string
		CreatedAt, ExpiresAt time.Time
		LastUsedAt           *time.Time
		Status               string
		Grants               []string
	}
	keys := make([]publicKey, 0, count)
	var bearer string
	for i := range count {
		if i > 0 {
			p, err := owner.Create(ctx, "Same")
			if err != nil {
				t.Fatal(err)
			}
			plans = append(plans, storage.Summary{ID: p.ID, Name: p.Name, Revision: p.Revision})
		}
		meta, secret, err := owner.CreateAPIKey(ctx, "Same", storage.PlansRead|storage.PlansDelete|storage.PreferencesWrite, 3600, func() error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, publicKey{
			ID: meta.ID, Name: "Same", CreatedAt: meta.CreatedAt, ExpiresAt: now.Add(time.Hour), Status: "active",
			Grants: []string{"plans:read", "plans:delete", "preferences:write"},
			Masked: "fp_" + meta.ID[:min(8, len(meta.ID))] + "…",
		})
		if i == count-1 {
			keys[i].LastUsedAt = &now
		}
		bearer = secret
	}
	// Derive expected order from creation results, independently of list queries.
	slices.SortFunc(plans, func(a, b storage.Summary) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	slices.SortFunc(keys, func(a, b publicKey) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), cmp.Compare(a.ID, b.ID))
	})

	server := httptest.NewTLSServer(anon.handler)
	defer server.Close()
	for _, collection := range []string{"plans", "api-keys"} {
		t.Run(collection, func(t *testing.T) {
			httpClient := &http.Client{Timeout: 5 * time.Second, Transport: server.Client().Transport.(*http.Transport).Clone()}
			defer httpClient.CloseIdleConnections()
			call := func(method, suffix string, status int) []byte {
				t.Helper()
				req, err := http.NewRequestWithContext(ctx, method, server.URL+base+collection+suffix, nil)
				if err != nil {
					t.Fatal(err)
				}
				req.Host = h.origin.Host
				if collection == "plans" {
					req.Header.Set("Authorization", "Bearer "+bearer)
				} else {
					req.AddCookie(alice.cookie)
					req.Header.Set("X-Finplan-View", alice.view)
					req.Header.Set("Origin", origin)
				}
				resp, err := httpClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := resp.Body.Close(); err != nil {
						t.Error(err)
					}
				}()
				if resp.StatusCode != status {
					t.Fatalf("%s %s%s returned %d, want %d", method, collection, suffix, resp.StatusCode, status)
				}
				data, err := io.ReadAll(resp.Body)
				if err != nil {
					t.Fatal(err)
				}
				return data
			}

			check := func(total int) {
				t.Helper()
				for offset := 0; offset <= total; offset += page {
					end := min(offset+page, total)
					var expected any
					if collection == "api-keys" {
						expected = keys[offset:end]
					} else {
						expected = plans[offset:end]
					}
					suffix := "?offset=" + strconv.Itoa(offset)
					if offset == 0 {
						suffix = ""
					}
					// Compare complete JSON objects so extra private key fields
					// cannot be silently dropped by decoding into a public struct.
					raw, err := json.Marshal(expected)
					if err != nil {
						t.Fatal(err)
					}
					var got, want any
					if json.Unmarshal(raw, &want) != nil || json.Unmarshal(call("GET", suffix, 200), &got) != nil || !reflect.DeepEqual(got, want) {
						t.Fatalf("unexpected order, membership or fields at offset %d of %d", offset, total)
					}
				}
			}
			check(count)
			check(count)
			for _, query := range []string{"?offset=-1", "?offset=", "?offset=1&offset=1", "?offset=%ZZ", "?offset=2147483648"} {
				call("GET", query, 400)
			}
			// Deleting from the first page shifts both boundaries. Start over
			// and require an empty array after the two remaining full pages.
			const remove = page / 2
			if collection == "plans" {
				call("DELETE", "/"+plans[remove].ID, 204)
				plans = slices.Delete(plans, remove, remove+1)
			} else {
				call("DELETE", "/"+keys[remove].ID, 204)
				keys = slices.Delete(keys, remove, remove+1)
			}
			check(count - 1)
		})
	}
}
