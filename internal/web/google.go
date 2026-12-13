package web

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// Identity is a verified external subject. Label is presentation only.
type Identity struct {
	Provider, Issuer, Subject, Label string
}

// Provider separates Google-specific verification from authorization and storage.
type Provider interface {
	LoginURL(state, nonce, verifier string) string
	Verify(ctx context.Context, code, nonce, verifier string) (Identity, error)
}

type googleProvider struct {
	oauth    oauth2.Config
	verifier *oidc.IDTokenVerifier
}

const googleIssuer = "https://accounts.google.com"

// Google uses the server-side authorization code flow with PKCE.
func Google(ctx context.Context, id, secret, redirect string) (Provider, error) {
	return newGoogle(ctx, id, secret, redirect, 10*time.Second)
}

func newGoogle(ctx context.Context, id, secret, redirect string, timeout time.Duration) (Provider, error) {
	// go-oidc refreshes signing keys in a shared background request.
	// A callback deadline only bounds one caller's wait for that refresh.
	client := &http.Client{Timeout: timeout}
	if supplied, _ := ctx.Value(oauth2.HTTPClient).(*http.Client); supplied != nil {
		client.Transport, client.CheckRedirect, client.Jar = supplied.Transport, supplied.CheckRedirect, supplied.Jar
		if supplied.Timeout > 0 && supplied.Timeout < client.Timeout {
			client.Timeout = supplied.Timeout
		}
	}
	provider, err := oidc.NewProvider(oidc.ClientContext(ctx, client), googleIssuer)
	if err != nil {
		return nil, errors.New("unable to load Google OpenID configuration")
	}
	return &googleProvider{
		oauth:    oauth2.Config{ClientID: id, ClientSecret: secret, RedirectURL: redirect, Endpoint: provider.Endpoint(), Scopes: []string{oidc.ScopeOpenID, "email"}},
		verifier: provider.Verifier(&oidc.Config{ClientID: id, SupportedSigningAlgs: []string{oidc.RS256}}),
	}, nil
}

func (p *googleProvider) LoginURL(state, nonce, verifier string) string {
	return p.oauth.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier), oauth2.SetAuthURLParam("prompt", "select_account"))
}

var errLogin = errors.New("Google sign-in failed")

func (p *googleProvider) Verify(ctx context.Context, code, nonce, verifier string) (Identity, error) {
	token, err := p.oauth.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return Identity{}, errLogin
	}
	raw, _ := token.Extra("id_token").(string)
	id, err := p.verifier.Verify(ctx, raw)
	if err != nil || id.Nonce != nonce || nonce == "" || id.Subject == "" || id.IssuedAt.IsZero() || id.IssuedAt.After(time.Now().Add(time.Minute)) {
		return Identity{}, errLogin
	}
	var claims struct {
		Email    string `json:"email"`
		Verified bool   `json:"email_verified"`
		Party    string `json:"azp"`
	}
	if id.Claims(&claims) != nil || !claims.Verified || claims.Email == "" ||
		(claims.Party != "" || len(id.Audience) > 1) && claims.Party != p.oauth.ClientID ||
		id.AccessTokenHash != "" && id.VerifyAccessToken(token.AccessToken) != nil {
		return Identity{}, errLogin
	}
	// The verifier accepts Google's legacy and canonical issuer spellings.
	return Identity{"google", googleIssuer, id.Subject, claims.Email}, nil
}
