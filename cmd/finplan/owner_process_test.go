package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"reflect"
	"testing"
	"time"

	"finplan/internal/finance"
	"finplan/internal/storage"
	"finplan/internal/testutil"
	"finplan/internal/web"
)

// Redirect straight to the local callback with a synthetic Google subject.
type ownerProvider struct{ subject chan string }

func (p *ownerProvider) LoginURL(state, _, _ string) string {
	return web.Callback + "?state=" + url.QueryEscape(state) + "&code=" + <-p.subject
}

func (*ownerProvider) Verify(_ context.Context, code, _, _ string) (web.Identity, error) {
	return web.Identity{Provider: "google", Issuer: "https://accounts.google.com", Subject: code, Label: code}, nil
}

func TestOwnerCLIWithLiveServer(t *testing.T) {
	binary := buildFinplan(t)
	// TestMain strips inherited Finplan settings. The subprocess and the
	// live server share just this temporary SQLite database.
	t.Setenv("FINPLAN_DATABASE_DRIVER", "sqlite")
	raw := lifecycleDatabase(t, "sqlite")
	db, err := storage.Open(os.Getenv("FINPLAN_DATABASE_PATH"))
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, db)
	server := httptest.NewUnstartedServer(nil)
	origin := url.URL{Scheme: "https", Host: server.Listener.Addr().String()}
	provider := &ownerProvider{subject: make(chan string, 1)}
	server.Config.Handler = web.Hosted(db, origin, time.Hour, provider)
	server.StartTLS()
	defer server.Close()

	command := func(operation, subject string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, binary, "owner", operation, subject).CombinedOutput() // #nosec G204 -- Run the binary built by this test with fixture arguments.
		if subject == "unknown" {
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 1 || !bytes.Contains(out, []byte("unknown Google subject")) {
				t.Fatal("expected unknown owner failure")
			}
			var count int
			if err := raw.QueryRowContext(ctx, "SELECT count(*) FROM users WHERE subject='unknown'").Scan(&count); err != nil || count != 0 {
				t.Fatal("unexpected account after failed command", err)
			}
			return
		}
		if err != nil {
			t.Fatalf("owner %s failed: %v", operation, err)
		}
	}

	type caller struct {
		client       *http.Client
		view, secret string
	}
	request := func(c caller, method, path string, input, output any, status int) {
		t.Helper()
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(t.Context(), method, server.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if c.secret != "" {
			req.Header.Set("Authorization", "Bearer "+c.secret)
		} else {
			req.Header.Set("Origin", origin.String())
			req.Header.Set("Content-Type", "application/json")
			if c.view != "" {
				req.Header.Set("X-Finplan-View", c.view)
			}
		}
		resp, err := c.client.Do(req)
		if err != nil {
			t.Fatal("request failed", method, path)
		}
		defer func() {
			if err := resp.Body.Close(); err != nil {
				t.Error(err)
			}
		}()
		if resp.StatusCode != status {
			t.Fatalf("%s %s returned %d, want %d", method, path, resp.StatusCode, status)
		}
		if output != nil && json.NewDecoder(resp.Body).Decode(output) != nil {
			t.Fatal("invalid response", path)
		}
	}
	const api = "/api/v1/"
	login := func(subject string, status int) caller {
		t.Helper()
		jar, err := cookiejar.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		provider.subject <- subject
		c := caller{client: &http.Client{Jar: jar, Transport: server.Client().Transport, Timeout: 10 * time.Second}}
		request(c, "GET", "/auth/login", nil, nil, status)
		if status == 200 {
			var session struct{ View, Label string }
			request(c, "GET", api+"session", nil, &session, 200)
			if session.Label != subject || session.View == "" {
				t.Fatal("wrong browser session")
			}
			c.view = session.View
		}
		return c
	}
	issue := func(c caller) caller {
		t.Helper()
		var key struct{ Secret string }
		request(c, "POST", api+"api-keys", map[string]any{"Name": "CLI test", "LifetimeSeconds": 3600, "Grants": []string{"plans:read"}}, &key, 200)
		if key.Secret == "" {
			t.Fatal("no key issued")
		}
		return caller{client: &http.Client{Transport: server.Client().Transport, Timeout: 10 * time.Second}, secret: key.Secret}
	}
	alice, idle, bob := login("alice", 200), login("alice", 200), login("bob", 200)
	aKey, bKey := issue(alice), issue(bob)
	var plan finance.Plan
	request(alice, "POST", api+"plans", map[string]string{"Name": "Saved work"}, &plan, 200)
	settings := storage.Preferences{Selected: plan.ID, Theme: "dark", Real: true}
	request(alice, "PUT", api+"preferences", settings, nil, 200)
	checkAccess := func(status int) {
		t.Helper()
		request(alice, "GET", api+"session", nil, nil, status)
		request(aKey, "GET", api+"plans/"+plan.ID, nil, nil, status)
		request(bob, "GET", api+"session", nil, nil, 200)
		request(bKey, "GET", api+"plans", nil, nil, 200)
	}
	command("suspend", "unknown")
	checkAccess(200)
	command("suspend", "alice")
	checkAccess(401)
	login("alice", 401)
	command("enable", "alice")
	checkAccess(401)
	request(idle, "GET", api+"session", nil, nil, 401)

	fresh := login("alice", 200)
	var restored storage.Preferences
	var saved finance.Plan
	request(fresh, "GET", api+"preferences", nil, &restored, 200)
	request(issue(fresh), "GET", api+"plans/"+plan.ID, nil, &saved, 200)
	if restored != settings || !reflect.DeepEqual(saved, plan) {
		t.Fatal("owner access changes lost saved work")
	}
}
