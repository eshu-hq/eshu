// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package oidclogin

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
	"math/big"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// loginIssuerTransport serves a fake issuer reachable only through this
// transport: discovery, token, and JWKS for https://idp.example.test. It
// counts each leg so a test can prove every leg used the injected client.
type loginIssuerTransport struct {
	key      *rsa.PrivateKey
	kid      string
	idToken  string
	mu       sync.Mutex
	hits     map[string]int
	issuer   string
	clientID string
}

func newLoginIssuerTransport(t *testing.T) *loginIssuerTransport {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	tr := &loginIssuerTransport{
		key:      key,
		kid:      "login-test-key",
		hits:     map[string]int{},
		issuer:   "https://idp.example.test",
		clientID: "client-1",
	}
	tr.idToken = tr.mintIDToken(t)
	return tr
}

func (tr *loginIssuerTransport) count(path string) int {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return tr.hits[path]
}

func (tr *loginIssuerTransport) mintIDToken(t *testing.T) string {
	t.Helper()
	now := time.Now()
	header := map[string]any{"alg": "RS256", "kid": tr.kid, "typ": "JWT"}
	claims := map[string]any{
		"iss":    tr.issuer,
		"sub":    "user-1",
		"aud":    tr.clientID,
		"exp":    now.Add(5 * time.Minute).Unix(),
		"iat":    now.Add(-time.Minute).Unix(),
		"nonce":  "nonce-1",
		"email":  "user@example.test",
		"groups": []string{"member"},
	}
	hdr, err := json.Marshal(header)
	if err != nil {
		t.Fatalf("marshal header: %v", err)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	enc := base64.RawURLEncoding.EncodeToString
	signing := enc(hdr) + "." + enc(payload)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, tr.key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatalf("sign id token: %v", err)
	}
	return signing + "." + enc(sig)
}

func (tr *loginIssuerTransport) jwksBody() string {
	pub := &tr.key.PublicKey
	eBytes := big.NewInt(int64(pub.E)).Bytes()
	body, _ := json.Marshal(map[string]any{
		"keys": []map[string]string{{
			"kty": "RSA",
			"use": "sig",
			"kid": tr.kid,
			"alg": "RS256",
			"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(eBytes),
		}},
	})
	return string(body)
}

func (tr *loginIssuerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	tr.mu.Lock()
	tr.hits[req.URL.Path]++
	tr.mu.Unlock()
	var body string
	switch req.URL.Path {
	case "/.well-known/openid-configuration":
		body = fmt.Sprintf(`{"issuer":%q,"authorization_endpoint":%q,"token_endpoint":%q,"jwks_uri":%q,"response_types_supported":["code"],"subject_types_supported":["public"],"id_token_signing_alg_values_supported":["RS256"]}`,
			tr.issuer, tr.issuer+"/authorize", tr.issuer+"/token", tr.issuer+"/jwks")
	case "/token":
		body = fmt.Sprintf(`{"access_token":"access-test","token_type":"Bearer","expires_in":3600,"id_token":%q}`, tr.idToken)
	case "/jwks":
		body = tr.jwksBody()
	default:
		body = `{"error":"not_found"}`
		return &http.Response{
			StatusCode:    http.StatusNotFound,
			Status:        "404 Not Found",
			Proto:         "HTTP/1.1",
			ProtoMajor:    1,
			ProtoMinor:    1,
			Header:        http.Header{"Content-Type": []string{"application/json"}},
			Body:          io.NopCloser(strings.NewReader(body)),
			ContentLength: int64(len(body)),
			Request:       req,
		}, nil
	}
	return &http.Response{
		StatusCode:    http.StatusOK,
		Status:        "200 OK",
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        http.Header{"Content-Type": []string{"application/json"}},
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       req,
	}, nil
}

// TestNewOIDCConnectorNilLoginClientFailsClosed proves a nil login client
// errors before any secret read or network call (issue #11865).
func TestNewOIDCConnectorNilLoginClientFailsClosed(t *testing.T) {
	t.Parallel()
	_, err := NewOIDCConnector(context.Background(), ProviderConfig{
		IssuerURL:        "https://idp.example.test",
		ClientID:         "client-1",
		ClientSecretFile: "/nonexistent/secret",
		RedirectURL:      "https://eshu.example.test/callback",
	}, nil)
	if err == nil {
		t.Fatal("NewOIDCConnector(nil client) error = nil, want fail-closed error")
	}
	if !strings.Contains(err.Error(), "login http client") {
		t.Fatalf("error = %v, want it to name the login http client (before secret read)", err)
	}
}

// TestOIDCConnectorUsesInjectedLoginClientForEveryLeg proves discovery,
// token exchange, and JWKS verification all traverse the injected client:
// the issuer is reachable only through that client's transport.
func TestOIDCConnectorUsesInjectedLoginClientForEveryLeg(t *testing.T) {
	t.Parallel()
	transport := newLoginIssuerTransport(t)
	client := &http.Client{Transport: transport}

	connector, err := NewOIDCConnector(context.Background(), ProviderConfig{
		IssuerURL:    transport.issuer,
		ClientID:     transport.clientID,
		ClientSecret: "client-secret",
		RedirectURL:  "https://eshu.example.test/callback",
		Scopes:       []string{"openid"},
		SubjectClaim: "sub",
		EmailClaim:   "email",
		GroupsClaim:  "groups",
	}, client)
	if err != nil {
		t.Fatalf("NewOIDCConnector() error = %v", err)
	}
	tokens, err := connector.Exchange(context.Background(), "auth-code")
	if err != nil {
		t.Fatalf("Exchange() error = %v", err)
	}
	if tokens.IDToken == "" {
		t.Fatal("Exchange() returned empty ID token")
	}
	// Fresh request context with a cold key cache: JWKS must still use the
	// client bound at construction time.
	claims, err := connector.VerifyIDToken(context.Background(), tokens.IDToken)
	if err != nil {
		t.Fatalf("VerifyIDToken() error = %v", err)
	}
	if claims.Subject != "user-1" || claims.Email != "user@example.test" || claims.Nonce != "nonce-1" {
		t.Fatalf("claims = %+v, want user-1 claims", claims)
	}
	if got := transport.count("/.well-known/openid-configuration"); got < 1 {
		t.Errorf("discovery hits = %d, want >= 1 on the injected transport", got)
	}
	if got := transport.count("/token"); got < 1 {
		t.Errorf("token hits = %d, want >= 1 on the injected transport", got)
	}
	if got := transport.count("/jwks"); got < 1 {
		t.Errorf("jwks hits = %d, want >= 1 on the injected transport", got)
	}
}
