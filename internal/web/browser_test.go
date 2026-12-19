//go:build browser

package web

import (
	"bufio"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"finplan/internal/storage"
)

// TestAuthBrowserServer is only compiled into the test binary used by Playwright.
func TestAuthBrowserServer(t *testing.T) {
	ca := os.Getenv("FINPLAN_TEST_CA")
	if ca == "" {
		t.Skip("started by Playwright")
	}
	db, err := storage.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app := httptest.NewUnstartedServer(nil)
	origin := url.URL{Scheme: "https", Host: app.Listener.Addr().String()}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		for _, name := range []string{"alice", "bob"} {
			fmt.Fprintf(w, `<a href="%s%s?code=%s&amp;state=%s">%s</a>`, origin.String(), Callback, name, url.QueryEscape(r.URL.Query().Get("state")), name)
		}
	}))
	defer provider.Close()
	// The other hostname exercises Chrome's real cross-site callback behavior.
	var offset atomic.Int64
	clock := db.WithKeyClock(func() time.Time { return time.Now().Add(time.Duration(offset.Load())) })
	login := fixture{strings.Replace(provider.URL, "127.0.0.1", "localhost", 1)}
	var redirect string
	if os.Getenv("FINPLAN_TEST_MCP") == "1" {
		// A separate loopback origin receives the actual navigation from a
		// consent form. Never serve or log the callback parameters.
		callback := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/callback" || r.Referer() != "" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<link rel="icon" href="data:,"><h1>Callback received</h1>`)
		}))
		defer callback.Close()
		redirect = strings.Replace(callback.URL, "127.0.0.1", "localhost", 1) + "/callback"
		app.Config.Handler, _ = connectedAppFixture(t, clock, origin, time.Minute, login, redirect)
	} else {
		app.Config.Handler = Hosted(clock, origin, time.Minute, login)
	}
	app.StartTLS()
	defer app.Close()
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: app.Certificate().Raw})
	if err := os.WriteFile(ca, cert, 0600); err != nil {
		t.Fatal(err)
	}
	fmt.Println(app.URL)
	if redirect != "" {
		fmt.Println(redirect)
	}
	input := bufio.NewScanner(os.Stdin)
	for input.Scan() {
		if input.Text() == "advance" {
			offset.Add(int64(15 * time.Minute))
			fmt.Println("advanced")
		}
	}
}
