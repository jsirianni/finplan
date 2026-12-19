package web

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

type discovery string

func (d discovery) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path == "/keys" {
		return http.DefaultTransport.RoundTrip(r)
	}
	data := fmt.Sprintf(`{"issuer":%q,"authorization_endpoint":"%s/login","token_endpoint":"%s/token","jwks_uri":"%s/keys"}`, googleIssuer, d, d, d)
	return googleResponse(strings.NewReader(data)), nil
}

func googleResponse(body io.Reader) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(body)}
}

func googleClaims() map[string]any {
	now := time.Now()
	return map[string]any{"iss": googleIssuer, "sub": "42", "aud": "client", "exp": now.Add(time.Hour).Unix(), "iat": now.Unix(),
		"email": "alice@example.test", "email_verified": true, "nonce": "once"}
}

func TestGoogle(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding.EncodeToString
	verifier := oauth2.GenerateVerifier()
	claims := googleClaims()
	tokens := map[string]string{}
	sign := func(t *testing.T, c map[string]any) string {
		t.Helper()
		payload, _ := json.Marshal(c)
		msg := enc([]byte(`{"alg":"RS256","kid":"one"}`)) + "." + enc(payload)
		hash := sha256.Sum256([]byte(msg))
		sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, hash[:])
		if err != nil {
			t.Fatal(err)
		}
		return msg + "." + enc(sig)
	}
	tokens["ok"] = sign(t, claims)
	tokens["tampered"] = tokens["ok"] + "x"
	tokens["missing"] = ""
	for field, value := range map[string]any{
		"iss": "https://foreign.invalid", "sub": "", "aud": "other", "azp": "other", "nonce": "replayed", "iat": time.Now().Add(time.Hour).Unix(),
		"exp": 0, "email_verified": false, "email": "", "at_hash": "invalid",
	} {
		c := maps.Clone(claims)
		c[field] = value
		tokens[field] = sign(t, c)
	}
	keys := fmt.Sprintf(`{"keys":[{"kty":"RSA","kid":"one","alg":"RS256","n":"%s","e":"AQAB"}]}`, enc(key.N.Bytes()))
	for _, tc := range []struct {
		name   string
		outage bool
	}{
		{"signing key refresh recovers", false},
		{"signing keys remain unavailable", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// Issue the token on the same simulated clock as the verifier.
				testKeyRefresh(t, sign(t, googleClaims()), keys, verifier, tc.outage)
			})
		})
	}

	// Exercise the real HTTP exchange and signature verification over loopback.
	// Only discovery is intercepted here.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/keys" {
			if _, err := io.WriteString(w, keys); err != nil {
				t.Error(err)
			}
			return
		}
		if r.URL.Path != "/token" || r.FormValue("code_verifier") != verifier || r.FormValue("redirect_uri") != origin+Callback {
			http.Error(w, "private response", 400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "private", "token_type": "Bearer", "id_token": tokens[r.FormValue("code")]})
	}))
	defer server.Close()
	ctx := oidc.ClientContext(context.Background(), &http.Client{Transport: discovery(server.URL)})
	provider, err := Google(ctx, "client", "private", origin+Callback)
	if err != nil {
		t.Fatal(err)
	}
	login, err := url.Parse(provider.LoginURL("state", "once", verifier))
	if err != nil {
		t.Fatal(err)
	}
	q := login.Query()
	if q.Get("state") != "state" || q.Get("nonce") != "once" || q.Get("code_challenge") != oauth2.S256ChallengeFromVerifier(verifier) || q.Get("code_challenge_method") != "S256" ||
		q.Get("redirect_uri") != origin+Callback || strings.Contains(login.String(), "private") || strings.Contains(login.String(), verifier) {
		t.Fatal("invalid authorization request")
	}
	for code := range tokens {
		id, err := provider.Verify(context.Background(), code, "once", verifier)
		if code == "ok" {
			if err != nil || id != (Identity{"google", googleIssuer, "42", "alice@example.test"}) {
				t.Fatal(id, err)
			}
		} else if !errors.Is(err, errLogin) {
			t.Fatal(code, err)
		}
	}
	if _, err := provider.Verify(context.Background(), "ok", "once", "wrong"); !errors.Is(err, errLogin) {
		t.Fatal("PKCE mismatch", err)
	}
	if _, err := Google(oidc.ClientContext(context.Background(), &http.Client{Transport: discovery("bad\"")}), "client", "private", ""); err == nil {
		t.Fatal("invalid discovery response")
	}
}

// Keep all HTTP operations inside synctest so the clock can advance while
// go-oidc waits for the key response body.
type refreshTransport struct {
	token, keys        string
	requests, timeouts int
	stop               <-chan struct{}
}

func (tr *refreshTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		defer func() { _ = r.Body.Close() }() // Mock transport only releases the request body.
	}
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		return discovery("https://accounts.example.test").RoundTrip(r)
	case "/token":
		data := fmt.Sprintf(`{"access_token":"private","token_type":"Bearer","id_token":%q}`, tr.token)
		return googleResponse(strings.NewReader(data)), nil
	case "/keys":
		tr.requests++
		if tr.keys == "" {
			return googleResponse(stalledKeyReader{r.Context(), tr}), nil
		}
		return googleResponse(strings.NewReader(tr.keys)), nil
	default:
		return nil, fmt.Errorf("unexpected Google endpoint %q", r.URL.Path)
	}
}

type stalledKeyReader struct {
	request   context.Context
	transport *refreshTransport
}

func (b stalledKeyReader) Read([]byte) (int, error) {
	select {
	case <-b.request.Done():
		if b.request.Err() == context.DeadlineExceeded {
			b.transport.timeouts++
		}
		return 0, b.request.Err()
	case <-b.transport.stop:
		// Unblock the background refresh if the client timeout regresses.
		return 0, io.ErrClosedPipe
	}
}

func testKeyRefresh(t *testing.T, token, keys, verifier string, outage bool) {
	t.Helper()
	const timeout = 250 * time.Millisecond
	tr := &refreshTransport{token: token, stop: t.Context().Done()}
	client := &http.Client{Transport: tr}
	providerTimeout := timeout
	if outage {
		// An operator-supplied shorter client deadline must still win.
		client.Timeout = timeout
		providerTimeout = 2 * timeout
	}
	ctx := oidc.ClientContext(t.Context(), client)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	p, err := newGoogle(ctx, "client", "private", origin+Callback, providerTimeout)
	if err != nil {
		t.Fatal(err)
	}

	checkTimeout := func(wantRequests int) {
		t.Helper()
		start := time.Now()
		id, err := p.Verify(ctx, "ok", "once", verifier)
		// go-oidc can wake the verifier before clearing its shared refresh.
		// Let the background goroutine finish before the next sign-in.
		synctest.Wait()
		if !errors.Is(err, errLogin) || id != (Identity{}) {
			t.Fatal("expected a sanitized sign-in failure and empty identity")
		}
		if elapsed := time.Since(start); elapsed != timeout || ctx.Err() != nil {
			t.Fatalf("refresh took %v, want %v with caller still active (caller error %v)", elapsed, timeout, ctx.Err())
		}
		if tr.requests != wantRequests || tr.timeouts != wantRequests {
			t.Fatalf("got %d signing-key requests and %d timed-out reads, want %d of each", tr.requests, tr.timeouts, wantRequests)
		}
	}
	checkTimeout(1)
	if outage {
		checkTimeout(2)
		return
	}

	tr.keys = keys
	want := Identity{"google", googleIssuer, "42", "alice@example.test"}
	for _, phase := range []string{"recovery", "cached verification"} {
		id, err := p.Verify(ctx, "ok", "once", verifier)
		synctest.Wait()
		if err != nil || id != want || ctx.Err() != nil {
			t.Fatalf("%s failed (verification error %v, caller error %v)", phase, err, ctx.Err())
		}
		if tr.requests != 2 {
			t.Fatalf("%s made %d total signing-key requests, want 2", phase, tr.requests)
		}
	}
}
