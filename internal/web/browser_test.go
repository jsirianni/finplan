//go:build browser

package web

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"finplan/internal/storage"
)

// TestAuthBrowserServer is only compiled into the test binary used by Playwright.
func TestAuthBrowserServer(t *testing.T) {
	db, err := storage.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app := httptest.NewUnstartedServer(nil)
	origin := url.URL{Scheme: "http", Host: app.Listener.Addr().String()}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		for _, name := range []string{"alice", "bob"} {
			fmt.Fprintf(w, `<a href="%s%s?code=%s&amp;state=%s">%s</a>`, origin.String(), Callback, name, url.QueryEscape(r.URL.Query().Get("state")), name)
		}
	}))
	defer provider.Close()
	// The other hostname exercises Chrome's real cross-site callback behavior.
	app.Config.Handler = Hosted(db, origin, time.Minute, fixture{strings.Replace(provider.URL, "127.0.0.1", "localhost", 1)})
	app.Start()
	defer app.Close()
	fmt.Println(app.URL)
	_, _ = io.Copy(io.Discard, os.Stdin)
}
