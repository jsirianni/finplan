package web

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"finplan/internal/finance"
)

func TestHostedBehindTLSProxy(t *testing.T) {
	h := testServer(t)
	edge := httptest.NewUnstartedServer(nil)
	public := url.URL{Scheme: "https", Host: edge.Listener.Addr().String()}
	const source = "X-Finplan-Client-IP"
	const loopback = "127.0.0.1"
	app := HostedWithProxy(h.store, public, time.Hour, h.provider, netip.MustParseAddr(loopback), nil)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil || r.Host != public.Host {
			t.Error("expected private HTTP with the public Host")
		}
		if values := r.Header.Values(source); len(values) != 0 && (len(values) != 1 || values[0] != loopback) {
			t.Error("proxy forwarded a client-supplied source")
		}
		if r.Header.Get("Authorization") != "" && (r.Header.Get("Cookie") != "" || r.Header.Get("X-Finplan-View") != "") {
			t.Error("bearer client sent browser credentials")
		}
		app.ServeHTTP(w, r)
	}))
	defer upstream.Close()
	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	edge.Config.Handler = &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target)
		r.Out.Host = r.In.Host
		peer := netip.MustParseAddrPort(r.In.RemoteAddr)
		r.Out.Header.Set(source, peer.Addr().String())
	}}
	edge.StartTLS()
	defer edge.Close()

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	browser := &http.Client{
		Transport: edge.Client().Transport, Jar: jar, Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	request := func(method, endpoint, body string) *http.Request {
		t.Helper()
		r, err := http.NewRequestWithContext(t.Context(), method, endpoint, strings.NewReader(body))
		if err != nil {
			t.Fatal("could not create request")
		}
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		return r
	}
	send := func(c *http.Client, r *http.Request, want int, result any) http.Header {
		t.Helper()
		resp, err := c.Do(r)
		if err != nil {
			t.Fatal("request failed", r.URL.Path)
		}
		defer func() {
			if err := resp.Body.Close(); err != nil {
				t.Error(err)
			}
		}()
		if resp.StatusCode != want {
			t.Fatalf("%s %s returned %d, want %d", r.Method, r.URL.Path, resp.StatusCode, want)
		}
		if result != nil && json.NewDecoder(resp.Body).Decode(result) != nil {
			t.Fatal("invalid JSON", r.URL.Path)
		}
		return resp.Header
	}

	// The same Host and loopback peer are insufficient without the proxy's header.
	direct := request("GET", upstream.URL+"/auth/login", "")
	direct.Host = public.Host
	send(browser, direct, 403, nil)
	login := request("GET", edge.URL+"/auth/login", "")
	login.Header.Add(source, "192.0.2.1")
	login.Header.Add(source, "192.0.2.2")
	redirect := send(browser, login, 302, nil)
	location, err := url.Parse(redirect.Get("Location"))
	if err != nil || location.Scheme != "https" || location.Host != "id.example" || location.Path != "/login" || location.Query().Get("state") == "" {
		t.Fatal("invalid provider redirect")
	}
	callback := request("GET", edge.URL+Callback+"?code=alice&state="+url.QueryEscape(location.Query().Get("state")), "")
	callback.Header.Set("Sec-Fetch-Site", "cross-site")
	callback.Header.Set("Origin", "https://id.example")
	headers := send(browser, callback, 200, nil)
	cookies := (&http.Response{Header: headers}).Cookies()
	if len(cookies) != 1 || cookies[0].Name != "__Host-finplan-session" || !cookies[0].Secure ||
		!cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteLaxMode || cookies[0].Path != "/" || cookies[0].Domain != "" {
		t.Fatal("invalid secure session cookie")
	}
	var info sessionInfo
	send(browser, request("GET", edge.URL+base+"session", ""), 200, &info)
	if info.View == "" || info.Label != "alice@example.test" || !info.APIKeys {
		t.Fatal("wrong proxied session")
	}
	write := func(path, origin string, status int, result any) {
		t.Helper()
		payload := `{"Name":"Proxy test"}`
		if path == "api-keys" {
			payload = `{"LifetimeSeconds":3600,"Name":"Proxy test","Grants":["plans:read"]}`
		}
		r := request("POST", edge.URL+base+path, payload)
		r.Header.Set("Origin", origin)
		r.Header.Set("X-Finplan-View", info.View)
		send(browser, r, status, result)
	}
	write("plans", "https://foreign.example", 403, nil)
	var saved, got finance.Plan
	write("plans", edge.URL, 200, &saved)
	var key issuedKey
	write("api-keys", edge.URL, 200, &key)
	if key.Secret == "" || saved.ID == "" || saved.Name != "Proxy test" {
		t.Fatal("missing key or plan")
	}
	bearer := &http.Client{Transport: edge.Client().Transport, Timeout: 5 * time.Second}
	read := request("GET", edge.URL+base+"plans/"+saved.ID, "")
	read.Header.Set("Authorization", "Bearer "+key.Secret)
	send(bearer, read, 200, &got)
	if !reflect.DeepEqual(got, saved) {
		t.Fatal("bearer could not read the browser's plan")
	}
}
