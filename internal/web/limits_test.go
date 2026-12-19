package web

import (
	"strings"
	"testing"

	"finplan/internal/storage"
)

func TestHostedLimitResponses(t *testing.T) {
	h := testServer(t)
	h.store = h.store.WithLimits(storage.Limits{Plans: 1, Keys: 1})
	alice := client{t: t, handler: boundary(h.serve)}.login("alice")
	key := issue(t, alice, "First")
	name := map[string]string{"Name": "Blocked"}
	var plans []storage.Summary
	alice.api("GET", "plans", nil, 200, &plans)
	w := alice.request("POST", base+"api-keys", map[string]any{"Name": "Blocked", "LifetimeSeconds": 3600, "Grants": []string{"plans:read"}}, 409)
	if strings.Contains(w.Body.String(), "Secret") || !strings.Contains(w.Body.String(), "Revoke") {
		t.Fatal("unexpected key error")
	}
	for _, path := range []string{"plans", "plans/" + plans[0].ID + "/duplicate"} {
		alice.api("POST", path, name, 409, nil)
		checkBearer(t, alice.handler, bearerRequest(t.Context(), "POST", base+path, key.Secret, name), 409, nil)
	}
	for _, collection := range []string{"plans", "api-keys"} {
		for _, query := range []string{"?offset=-1", "?offset=", "?offset=1&offset=2", "?offset=2147483648", "?offset=%ZZ", "?offset=100&offset=%ZZ"} {
			alice.api("GET", collection+query, nil, 400, nil)
		}
	}
}

func TestHostedPagination(t *testing.T) {
	h := testServer(t)
	ctx := t.Context()
	owner, err := h.store.WithLimits(storage.Limits{Plans: 101, Keys: 101}).ForIdentity(ctx, "fixture", "test", "alice")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 101 {
		if i > 0 {
			if _, err = owner.Create(ctx, "Same"); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err = owner.CreateAPIKey(ctx, "Same", storage.PlansRead, 3600, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	// Reopen the account under the lower default limits.
	alice := client{t: t, handler: boundary(h.serve)}.login("alice")
	for _, collection := range []string{"plans", "api-keys"} {
		var first, more []struct{ ID string }
		alice.api("GET", collection, nil, 200, &first)
		alice.api("GET", collection+"?offset=100", nil, 200, &more)
		if len(first) != 100 || len(more) != 1 {
			t.Fatal("incorrect page size")
		}
		for _, entry := range first {
			if entry.ID == more[0].ID {
				t.Fatal("repeated entry across pages")
			}
		}
		alice.api("DELETE", collection+"/"+more[0].ID, nil, 204, nil)
		alice.api("GET", collection+"?offset=100", nil, 200, &more)
		if len(more) != 0 {
			t.Fatal("could not remove item on later page")
		}
	}
}
