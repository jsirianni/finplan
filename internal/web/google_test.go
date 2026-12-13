package web

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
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
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(data))}, nil
}

// Test the real code exchange and signature verification against a local
// token endpoint and key set. Only discovery is intercepted.
func TestGoogle(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding.EncodeToString
	verifier := oauth2.GenerateVerifier()
	claims := map[string]any{"iss": googleIssuer, "sub": "42", "aud": "client", "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(),
		"email": "alice@example.test", "email_verified": true, "nonce": "once"}
	tokens := map[string]string{}
	sign := func(c map[string]any) string {
		payload, _ := json.Marshal(c)
		msg := enc([]byte(`{"alg":"RS256","kid":"one"}`)) + "." + enc(payload)
		hash := sha256.Sum256([]byte(msg))
		sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, hash[:])
		if err != nil {
			t.Fatal(err)
		}
		return msg + "." + enc(sig)
	}
	tokens["ok"] = sign(claims)
	tokens["tampered"] = tokens["ok"] + "x"
	tokens["missing"] = ""
	for field, value := range map[string]any{
		"iss": "https://foreign.invalid", "sub": "", "aud": "other", "azp": "other", "nonce": "replayed", "iat": time.Now().Add(time.Hour).Unix(),
		"exp": 0, "email_verified": false, "email": "", "at_hash": "invalid",
	} {
		c := maps.Clone(claims)
		c[field] = value
		tokens[field] = sign(c)
	}
	var stall atomic.Bool
	var exchanges, keys, cancelled, healthy atomic.Int32
	stopped := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/keys" {
			keys.Add(1)
			if stall.Swap(false) {
				// Return headers but never finish the body. The HTTP client
				// must stop the read independently of the verification context.
				w.WriteHeader(http.StatusOK)
				w.(http.Flusher).Flush()
				select {
				case <-r.Context().Done():
					cancelled.Add(1)
					close(stopped)
				case <-release:
				}
				return
			}
			healthy.Add(1)
			fmt.Fprintf(w, `{"keys":[{"kty":"RSA","kid":"one","alg":"RS256","n":"%s","e":"AQAB"}]}`, enc(key.N.Bytes()))
			return
		}
		if r.URL.Path != "/token" || r.FormValue("code_verifier") != verifier || r.FormValue("redirect_uri") != origin+Callback {
			http.Error(w, "private response", 400)
			return
		}
		exchanges.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "private", "token_type": "Bearer", "id_token": tokens[r.FormValue("code")]})
	}))
	defer server.Close()
	defer close(release)
	ctx := oidc.ClientContext(context.Background(), &http.Client{Transport: discovery(server.URL)})
	provider, err := Google(ctx, "client", "private", origin+Callback)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("signing key refresh recovers", func(t *testing.T) {
		p, err := newGoogle(ctx, "client", "private", origin+Callback, 250*time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		stall.Store(true)
		defer func() {
			t.Logf("exchanges=%d keys=%d cancelled=%d healthy=%d", exchanges.Load(), keys.Load(), cancelled.Load(), healthy.Load())
		}()
		bounded, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if _, err := p.Verify(bounded, "ok", "once", verifier); err != errLogin {
			t.Fatal("expected sanitized timeout")
		}
		select {
		case <-stopped:
		case <-bounded.Done():
			t.Fatal("signing key request outlived the client timeout")
		}
		if _, err := p.Verify(bounded, "ok", "once", verifier); err != nil {
			t.Fatal("refresh did not recover", err)
		}
	})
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
		} else if err != errLogin {
			t.Fatal(code, err)
		}
	}
	if _, err := provider.Verify(context.Background(), "ok", "once", "wrong"); err != errLogin {
		t.Fatal("PKCE mismatch", err)
	}
	if _, err := Google(oidc.ClientContext(context.Background(), &http.Client{Transport: discovery("bad\"")}), "client", "private", ""); err == nil {
		t.Fatal("invalid discovery response")
	}
}
