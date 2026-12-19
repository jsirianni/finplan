package web

import (
	"encoding/json"
	"mime"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"finplan/internal/storage"
	"finplan/internal/testutil"
)

func TestKeyCreationErrorContract(t *testing.T) {
	const path = base + "api-keys"
	type schema struct {
		Ref         string `json:"$ref"`
		Type, Const string
		Required    []string
		Properties  map[string]schema
	}
	type media struct{ Schema schema }
	type response struct{ Content, Headers map[string]media }
	var doc struct {
		Paths      map[string]map[string]struct{ Responses map[string]schema }
		Components struct {
			Responses map[string]response
			Schemas   struct{ Error schema }
		}
	}
	anon := client{t: t, handler: boundary(testServer(t).serve)}
	if err := json.Unmarshal(anon.request("GET", "/openapi.json", nil, 200).Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name               string
		status             int
		mediaType, message string
	}{
		{"expired before dispatch", 401, "text/plain", "sign in required\n"},
		{"expired during input", 401, "application/json", "sign in required"},
		{"expired before commit", 401, "application/json", "sign in required"},
		{"foreign origin", 403, "text/plain", "untrusted request\n"},
		{"access check failed", 500, "text/plain", "authentication unavailable\n"},
		{"storage failed after dispatch", 500, "application/json", "Database error. Check saved state before retrying a write."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := testServer(t)
			file := filepath.Join(t.TempDir(), "key-check.db")
			db, err := storage.Open(file)
			if err != nil {
				t.Fatal(err)
			}
			defer testutil.Close(t, db)
			h.store = db
			now := time.Now()
			h.now = func() time.Time { return now }
			c := client{t: t, handler: boundary(h.serve)}.login("alice")
			existing := issue(t, c, "Existing")
			closeDB := func() {
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
			}

			checks := 0
			onRead := sync.OnceFunc(func() {
				switch tc.name {
				case "expired during input":
					now = now.Add(h.ttl)
				case "expired before commit":
					// Pass registration after decoding. Expire at the next
					// clock read, inside the transaction after INSERT.
					h.now = func() time.Time {
						checks++
						if checks == 1 {
							return now
						}
						return now.Add(h.ttl)
					}
				case "storage failed after dispatch":
					closeDB()
				}
			})
			r := httptest.NewRequestWithContext(t.Context(), "POST", origin+path, pendingKeyBody{strings.NewReader(`{"LifetimeSeconds":3600,"Name":"Pending","Grants":["plans:read"]}`), onRead})
			r.AddCookie(c.cookie)
			r.Header.Set("Origin", origin)
			r.Header.Set("X-Finplan-View", c.view)
			r.Header.Set("Content-Type", "application/json")
			switch tc.name {
			case "expired before dispatch":
				now = now.Add(h.ttl)
			case "foreign origin":
				r.Header.Set("Origin", "https://other.example")
			case "access check failed":
				closeDB()
			}
			w := httptest.NewRecorder()
			c.handler.ServeHTTP(w, r)
			if tc.name == "expired before commit" && checks != 2 {
				t.Fatal("did not reach final authorization check")
			}
			typ, _, err := mime.ParseMediaType(w.Header().Get("Content-Type"))
			if err != nil || w.Code != tc.status || typ != tc.mediaType {
				t.Fatalf("got %d %q, want %d %q", w.Code, typ, tc.status, tc.mediaType)
			}
			ref := doc.Paths[path]["post"].Responses[strconv.Itoa(w.Code)].Ref
			spec := doc.Components.Responses[strings.TrimPrefix(ref, "#/components/responses/")]
			cache := spec.Headers["Cache-Control"].Schema.Const
			if cache != "no-store" || w.Header().Get("Cache-Control") != cache {
				t.Fatal("missing no-store policy in contract or response")
			}
			body := spec.Content[typ].Schema
			if typ == "text/plain" {
				if body.Type != "string" || w.Body.String() != tc.message {
					t.Fatal("expected only the documented plain text error")
				}
			} else {
				s := doc.Components.Schemas.Error
				var got map[string]string
				if body.Ref != "#/components/schemas/Error" || s.Type != "object" ||
					!slices.Equal(s.Required, []string{"error"}) || s.Properties["error"].Type != "string" ||
					json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got) != 1 || got["error"] != tc.message {
					t.Fatal("expected only the documented JSON error")
				}
			}

			// Read through a fresh pool even when the original pool failed.
			reopened, err := storage.Open(file)
			if err != nil {
				t.Fatal(err)
			}
			defer testutil.Close(t, reopened)
			owner, grants, err := reopened.ForAPIKey(t.Context(), existing.Secret)
			if err != nil {
				t.Fatal("original key was lost")
			}
			keys, err := owner.APIKeys(t.Context())
			if err != nil || len(keys) != 1 || grants != 63 || keys[0] != (storage.APIKey{
				ID: existing.ID, Name: existing.Name, Masked: existing.Masked, CreatedAt: existing.CreatedAt, ExpiresAt: existing.ExpiresAt, Status: "active", Grants: 63,
			}) {
				t.Fatal("rejected creation changed the stored keys")
			}
		})
	}
}
