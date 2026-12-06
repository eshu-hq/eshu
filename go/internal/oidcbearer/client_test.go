// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package oidcbearer

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
)

// bearerIssuerTransport serves OIDC discovery and JWKS for an issuer reachable
// ONLY through this transport, counting hits per path so tests prove every
// leg traverses the injected HTTP client.
type bearerIssuerTransport struct {
	mu     sync.Mutex
	key    *rsa.PrivateKey
	kid    string
	issuer string
	hits   map[string]int
}

func newBearerIssuerTransport(t *testing.T) *bearerIssuerTransport {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	return &bearerIssuerTransport{
		key:    key,
		kid:    "bearer-test-key-1",
		issuer: testIssuer,
		hits:   map[string]int{},
	}
}

func (tr *bearerIssuerTransport) rotateKey(t *testing.T, kid string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rotated rsa key: %v", err)
	}
	tr.mu.Lock()
	tr.key = key
	tr.kid = kid
	tr.mu.Unlock()
}

func (tr *bearerIssuerTransport) count(path string) int {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return tr.hits[path]
}

func (tr *bearerIssuerTransport) mintAccessToken(t *testing.T, audience string) string {
	t.Helper()
	tr.mu.Lock()
	key := tr.key
	kid := tr.kid
	issuer := tr.issuer
	tr.mu.Unlock()

	now := time.Now()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss":    issuer,
		"aud":    audience,
		"sub":    "user-1",
		"groups": []string{"engineering"},
		"iat":    now.Add(-time.Minute).Unix(),
		"exp":    now.Add(time.Hour).Unix(),
	})
	tok.Header["kid"] = kid
	signed, err := tok.SignedString(key)
	if err != nil {
		t.Fatalf("sign access token: %v", err)
	}
	return signed
}

func (tr *bearerIssuerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	tr.mu.Lock()
	tr.hits[req.URL.Path]++
	key := tr.key
	kid := tr.kid
	issuer := tr.issuer
	tr.mu.Unlock()

	var body string
	status := http.StatusOK
	statusText := "200 OK"
	switch req.URL.Path {
	case "/.well-known/openid-configuration":
		body = fmt.Sprintf(
			`{"issuer":%q,"authorization_endpoint":%q,"token_endpoint":%q,"jwks_uri":%q,"id_token_signing_alg_values_supported":["RS256"]}`,
			issuer, issuer+"/authorize", issuer+"/token", issuer+"/jwks",
		)
	case "/jwks":
		pub := &key.PublicKey
		encoded, _ := json.Marshal(map[string]any{
			"keys": []map[string]string{{
				"kty": "RSA",
				"use": "sig",
				"kid": kid,
				"alg": "RS256",
				"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
			}},
		})
		body = string(encoded)
	default:
		status = http.StatusNotFound
		statusText = "404 Not Found"
		body = `{"error":"not_found"}`
	}
	return &http.Response{
		StatusCode:    status,
		Status:        statusText,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        http.Header{"Content-Type": []string{"application/json"}},
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       req,
	}, nil
}

// TestNewResolver_NilHTTPClientWithoutFactoryFailsClosed proves NewResolver
// fails closed before querying ProviderSource or touching the network when
// VerifierFactory and HTTPClient are both nil (#11945).
func TestNewResolver_NilHTTPClientWithoutFactoryFailsClosed(t *testing.T) {
	t.Parallel()
	sourceCalled := false
	source := ProviderSourceFunc(func(context.Context) ([]BearerProvider, error) {
		sourceCalled = true
		return []BearerProvider{testProvider()}, nil
	})
	_, err := NewResolver(context.Background(), Config{
		Source:        source,
		GrantResolver: testGrantResolver(),
		Audience:      testAudience,
	})
	if !errors.Is(err, ErrHTTPClientRequired) {
		t.Fatalf("NewResolver(nil HTTPClient) error = %v, want ErrHTTPClientRequired", err)
	}
	if sourceCalled {
		t.Fatal("ProviderSource called despite nil HTTPClient; must fail before listing or fetching")
	}
}

// TestNewProviderVerifierFactory_NilClientFailsClosed proves calling the
// production factory with a nil client fails closed before any discovery fetch.
func TestNewProviderVerifierFactory_NilClientFailsClosed(t *testing.T) {
	t.Parallel()
	factory := NewProviderVerifierFactory(nil)
	_, err := factory(context.Background(), testIssuer, testAudience)
	if !errors.Is(err, ErrHTTPClientRequired) {
		t.Fatalf("NewProviderVerifierFactory(nil)() error = %v, want ErrHTTPClientRequired", err)
	}
}

// TestNewResolver_HTTPClientUsedForDiscoveryAndJWKS proves both initial OIDC
// discovery, lazy JWKS verification on a fresh request context, and background
// TTL rebuilds traverse the injected HTTPClient (#11945).
func TestNewResolver_HTTPClientUsedForDiscoveryAndJWKS(t *testing.T) {
	t.Parallel()
	transport := newBearerIssuerTransport(t)
	client := &http.Client{Transport: transport}

	provider := testProvider()
	source := &fakeProviderSource{providers: []BearerProvider{provider}}
	fakeNow := time.Now()

	resolver, err := NewResolver(context.Background(), Config{
		Source:        source,
		GrantResolver: testGrantResolver(),
		Audience:      testAudience,
		HTTPClient:    client,
		TTL:           time.Millisecond,
		Now:           func() time.Time { return fakeNow },
	})
	if err != nil {
		t.Fatalf("NewResolver() error = %v", err)
	}
	if got := transport.count("/.well-known/openid-configuration"); got != 1 {
		t.Fatalf("discovery hits after NewResolver = %d, want 1", got)
	}

	token := transport.mintAccessToken(t, testAudience)
	authCtx, ok, err := resolver.ResolveScopedToken(context.Background(), token)
	if err != nil || !ok {
		t.Fatalf("ResolveScopedToken() = (%+v, %v, %v), want resolved", authCtx, ok, err)
	}
	if authCtx.Mode != auth.AuthModeScoped || authCtx.TenantID != "tenant_a" {
		t.Fatalf("authCtx = %+v, want scoped tenant_a", authCtx)
	}
	if got := transport.count("/jwks"); got != 1 {
		t.Fatalf("jwks hits after Verify = %d, want 1", got)
	}

	// Rotate key + provider revision and trigger background TTL rebuild: both
	// discovery and the subsequent JWKS refresh must still use client.
	transport.rotateKey(t, "bearer-test-key-2")
	initial := resolver.cache.ptr.Load()
	provider.RevisionID = "rev_2"
	source.providers = []BearerProvider{provider}
	fakeNow = fakeNow.Add(time.Hour)
	resolver.cache.triggerRebuild()
	waitForRebuild(t, resolver.cache, initial.builtAt)

	if got := transport.count("/.well-known/openid-configuration"); got != 2 {
		t.Fatalf("discovery hits after revision rebuild = %d, want 2", got)
	}
	rotatedToken := transport.mintAccessToken(t, testAudience)
	authCtx, ok, err = resolver.ResolveScopedToken(context.Background(), rotatedToken)
	if err != nil || !ok {
		t.Fatalf("ResolveScopedToken(rotated) = (%+v, %v, %v), want resolved", authCtx, ok, err)
	}
	if got := transport.count("/jwks"); got != 2 {
		t.Fatalf("jwks hits after rotated Verify = %d, want 2", got)
	}
}
