package web

import (
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"finplan/internal/finance"
	"finplan/internal/pgtest"
	"finplan/internal/storage"
	"finplan/internal/testutil"
)

func TestHostedOwnerSuspension(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		testHostedOwnerSuspension(t, storage.Open, filepath.Join(t.TempDir(), "accounts.db"))
	})
	t.Run("postgres", func(t *testing.T) {
		testHostedOwnerSuspension(t, storage.OpenPostgres, pgtest.URL(t))
	})
}

func testHostedOwnerSuspension(t *testing.T, open func(string) (*storage.Store, error), source string) {
	t.Helper()
	u, _ := url.Parse(origin)
	start := func() (*storage.Store, client) {
		t.Helper()
		db, err := open(source)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { testutil.Close(t, db) })
		app := Hosted(db, *u, time.Hour, fixture{"https://id.example/login"})
		return db, client{t: t, handler: app}
	}
	db, anon := start()
	alice, idle, bob := anon.login("alice"), anon.login("alice"), anon.login("bob")
	var plan finance.Plan
	alice.api("POST", "plans", map[string]string{"Name": "Private"}, 200, &plan)
	first, second := issue(t, alice, "First"), issue(t, idle, "Second")
	other := issueWith(t, bob, "Other", []string{"plans:read"})
	checkKeys := func(c client, status int) {
		t.Helper()
		for _, key := range []issuedKey{first, second} {
			checkBearer(t, c.handler, bearerRequest(t.Context(), "GET", base+"plans", key.Secret, nil), status, nil)
		}
		checkBearer(t, c.handler, bearerRequest(t.Context(), "GET", base+"plans", other.Secret, nil), 200, nil)
		checkBearer(t, c.handler, bearerRequest(t.Context(), "GET", base+"preferences", other.Secret, nil), 403, nil)
	}
	checkKeys(anon, 200)
	if err := db.SetSuspended(t.Context(), "fixture", "test", "alice", true); err != nil {
		t.Fatal(err)
	}
	alice.api("GET", "session", nil, 401, nil)
	bob.api("GET", "plans", nil, 200, nil)
	checkKeys(anon, 401)

	// Reopen while suspended. Keep the first server alive to check the
	// session that made no requests during the entire suspension.
	reopened, fresh := start()
	flow, callback := fresh.start()
	flow.request("GET", callback+"alice", nil, 401)
	checkKeys(fresh, 401)
	if err := reopened.SetSuspended(t.Context(), "fixture", "test", "alice", false); err != nil {
		t.Fatal(err)
	}
	page := idle.request("GET", "/", nil, 200)
	if !strings.Contains(page.Body.String(), `href="/auth/login"`) {
		t.Fatal("first visit with revoked session did not offer sign-in")
	}
	idle.api("GET", "plans", nil, 401, nil)
	alice.api("GET", "session", nil, 401, nil)
	bob.api("GET", "session", nil, 200, nil)
	checkKeys(fresh, 401)
	restored := fresh.login("alice")
	var keys []listedKey
	restored.api("GET", "api-keys", nil, 200, &keys)
	if len(keys) != 0 {
		t.Fatal("re-enabling restored revoked keys")
	}
	var got finance.Plan
	restored.api("GET", "plans/"+plan.ID, nil, 200, &got)
	if !reflect.DeepEqual(got, plan) {
		t.Fatal("suspension changed saved plan")
	}
	key := issue(t, restored, "Replacement")
	checkBearer(t, fresh.handler, bearerRequest(t.Context(), "GET", base+"plans", key.Secret, nil), 200, nil)
}
