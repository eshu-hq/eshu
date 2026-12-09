// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/eshu-hq/eshu/go/internal/oidcbearer"
)

// TestNewOIDCBearerResolverDisabledWhenAudienceUnset proves ESHU_AUTH_RESOURCE_URI
// unset disables the IdP bearer resolver entirely (issue #5162): no
// resolver is constructed, no error, and — critically — no database access
// is attempted, so a token-only deployment that never sets this variable
// pays nothing for the feature.
func TestNewOIDCBearerResolverDisabledWhenAudienceUnset(t *testing.T) {
	t.Parallel()
	resolver, err := newOIDCBearerResolver(context.Background(), func(string) string { return "" }, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("newOIDCBearerResolver() error = %v, want nil", err)
	}
	if resolver != nil {
		t.Fatalf("newOIDCBearerResolver() = %#v, want nil when ESHU_AUTH_RESOURCE_URI is unset", resolver)
	}
}

// TestNewOIDCBearerResolverRequiresDatabaseWhenAudienceSet proves that once
// ESHU_AUTH_RESOURCE_URI is configured, a missing database fails wiring
// closed with an actionable error rather than silently disabling the
// resolver or panicking.
func TestNewOIDCBearerResolverRequiresDatabaseWhenAudienceSet(t *testing.T) {
	t.Parallel()
	getenv := func(key string) string {
		if key == envAuthResourceURI {
			return "https://eshu.example.test"
		}
		return ""
	}
	_, err := newOIDCBearerResolver(context.Background(), getenv, nil, nil, nil, &http.Client{Timeout: time.Second})
	if err == nil {
		t.Fatal("newOIDCBearerResolver() error = nil, want a postgres-required error")
	}
}

// TestLoadOIDCBearerEnvConfigEmptyPathIsValid proves an unset
// ESHU_AUTH_OIDC_CONFIG_FILE is a valid, zero-value configuration (DB-backed
// providers alone are a fully supported deployment shape), not an error.
func TestLoadOIDCBearerEnvConfigEmptyPathIsValid(t *testing.T) {
	t.Parallel()
	config, staticResolver, err := loadOIDCBearerEnvConfig(func(string) string { return "" })
	if err != nil {
		t.Fatalf("loadOIDCBearerEnvConfig() error = %v, want nil", err)
	}
	if len(config.Providers) != 0 {
		t.Fatalf("config.Providers = %v, want empty", config.Providers)
	}
	if staticResolver.HasIgnoredPolicyRevisionHash() {
		t.Fatal("staticResolver unexpectedly carries state from a zero-value config")
	}
}

// TestLoadOIDCBearerEnvConfigMissingFileErrors proves a configured but
// unreadable config file fails closed with a wrapped error rather than
// silently falling back to zero providers.
func TestLoadOIDCBearerEnvConfigMissingFileErrors(t *testing.T) {
	t.Parallel()
	getenv := func(key string) string {
		if key == envAuthOIDCConfigFile {
			return "/nonexistent/oidc-config-file-for-test.json"
		}
		return ""
	}
	if _, _, err := loadOIDCBearerEnvConfig(getenv); err == nil {
		t.Fatal("loadOIDCBearerEnvConfig() error = nil, want a file-read error")
	}
}

type localBearerEmptyConnector struct{}

func (localBearerEmptyConnector) Connect(context.Context) (driver.Conn, error) {
	return localBearerEmptyConn{}, nil
}

func (localBearerEmptyConnector) Driver() driver.Driver { return nil }

type localBearerEmptyConn struct{}

func (localBearerEmptyConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (localBearerEmptyConn) Close() error                        { return nil }
func (localBearerEmptyConn) Begin() (driver.Tx, error)           { return nil, errors.New("unused") }

func (localBearerEmptyConn) CheckNamedValue(*driver.NamedValue) error {
	return nil
}

func (localBearerEmptyConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return localBearerEmptyRows{}, nil
}

type localBearerEmptyRows struct{}

func (localBearerEmptyRows) Columns() []string         { return []string{"c"} }
func (localBearerEmptyRows) Close() error              { return nil }
func (localBearerEmptyRows) Next([]driver.Value) error { return io.EOF }

type localBearerTransport struct {
	mu     sync.Mutex
	key    *rsa.PrivateKey
	kid    string
	issuer string
	hits   map[string]int
}

func (tr *localBearerTransport) count(path string) int {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return tr.hits[path]
}

func (tr *localBearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	tr.mu.Lock()
	tr.hits[req.URL.Path]++
	tr.mu.Unlock()

	var body string
	status := http.StatusOK
	statusText := "200 OK"
	switch req.URL.Path {
	case "/.well-known/openid-configuration":
		body = fmt.Sprintf(
			`{"issuer":%q,"authorization_endpoint":%q,"token_endpoint":%q,"jwks_uri":%q,"id_token_signing_alg_values_supported":["RS256"]}`,
			tr.issuer, tr.issuer+"/authorize", tr.issuer+"/token", tr.issuer+"/jwks",
		)
	case "/jwks":
		pub := &tr.key.PublicKey
		encoded, _ := json.Marshal(map[string]any{
			"keys": []map[string]string{{
				"kty": "RSA",
				"use": "sig",
				"kid": tr.kid,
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

// TestNewOIDCBearerResolverRequiresHTTPClientWhenAudienceSet proves a nil
// HTTP client fails closed before any config read or discovery fetch when
// ESHU_AUTH_RESOURCE_URI is configured (#11945).
func TestNewOIDCBearerResolverRequiresHTTPClientWhenAudienceSet(t *testing.T) {
	t.Parallel()
	db := sql.OpenDB(localBearerEmptyConnector{})
	t.Cleanup(func() { _ = db.Close() })

	getenv := func(key string) string {
		if key == envAuthResourceURI {
			return "https://eshu.example.test"
		}
		return ""
	}
	_, err := newOIDCBearerResolver(context.Background(), getenv, db, nil, nil, nil)
	if !errors.Is(err, oidcbearer.ErrHTTPClientRequired) {
		t.Fatalf("newOIDCBearerResolver(nil client) error = %v, want ErrHTTPClientRequired", err)
	}
}

// TestNewOIDCBearerResolverUsesInjectedHTTPClientForDiscoveryAndJWKS proves
// eshu-local-api threads its HTTP client into oidcbearer for both discovery
// and JWKS verification (#11945).
func TestNewOIDCBearerResolverUsesInjectedHTTPClientForDiscoveryAndJWKS(t *testing.T) {
	t.Parallel()
	const issuer = "https://idp.example.test"
	const audience = "https://eshu.example.test"

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	transport := &localBearerTransport{
		key:    key,
		kid:    "local-bearer-key-1",
		issuer: issuer,
		hits:   map[string]int{},
	}

	configJSON := fmt.Sprintf(`{
		"version": 1,
		"providers": [{
			"provider_config_id": "pc_env_1",
			"issuer_url": %q,
			"client_id": "client-1",
			"redirect_url": "https://eshu.example.test/api/v0/auth/oidc/callback",
			"tenant_id": "tenant_a",
			"workspace_id": "workspace_a"
		}],
		"group_role_mappings": [{"group": "engineering", "role_ids": ["role_engineer"]}],
		"role_grants": [{"role_id": "role_engineer", "all_scopes": true}]
	}`, issuer)
	configPath := filepath.Join(t.TempDir(), "oidc.json")
	if err := os.WriteFile(configPath, []byte(configJSON), 0o600); err != nil {
		t.Fatalf("write oidc config: %v", err)
	}

	db := sql.OpenDB(localBearerEmptyConnector{})
	t.Cleanup(func() { _ = db.Close() })

	getenv := func(key string) string {
		switch key {
		case envAuthResourceURI:
			return audience
		case envAuthOIDCConfigFile:
			return configPath
		default:
			return ""
		}
	}
	resolver, err := newOIDCBearerResolver(context.Background(), getenv, db, nil, nil, &http.Client{Transport: transport})
	if err != nil {
		t.Fatalf("newOIDCBearerResolver() error = %v", err)
	}
	if got := transport.count("/.well-known/openid-configuration"); got != 1 {
		t.Fatalf("discovery hits = %d, want 1 via injected client", got)
	}

	now := time.Now()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss":    issuer,
		"aud":    audience,
		"sub":    "user-1",
		"groups": []string{"engineering"},
		"iat":    now.Add(-time.Minute).Unix(),
		"exp":    now.Add(time.Hour).Unix(),
	})
	tok.Header["kid"] = transport.kid
	signed, err := tok.SignedString(key)
	if err != nil {
		t.Fatalf("sign access token: %v", err)
	}

	authCtx, ok, err := resolver.ResolveScopedToken(context.Background(), signed)
	if err != nil || !ok {
		t.Fatalf("ResolveScopedToken() = (%+v, %v, %v), want resolved", authCtx, ok, err)
	}
	if got := transport.count("/jwks"); got != 1 {
		t.Fatalf("jwks hits = %d, want 1 via injected client", got)
	}
}
