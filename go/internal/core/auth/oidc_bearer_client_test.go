// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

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

type emptyDBConnector struct {
	onQuery func(string)
}

func (c emptyDBConnector) Connect(context.Context) (driver.Conn, error) {
	return emptyDBConn(c), nil
}

func (c emptyDBConnector) Driver() driver.Driver { return nil }

type emptyDBConn struct {
	onQuery func(string)
}

func (emptyDBConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (emptyDBConn) Close() error                        { return nil }
func (emptyDBConn) Begin() (driver.Tx, error)           { return nil, errors.New("unused") }
func (emptyDBConn) CheckNamedValue(*driver.NamedValue) error {
	return nil
}

func (c emptyDBConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	if c.onQuery != nil {
		c.onQuery(query)
	}
	return emptyDBRows{}, nil
}

type emptyDBRows struct{}

func (emptyDBRows) Columns() []string         { return []string{"c"} }
func (emptyDBRows) Close() error              { return nil }
func (emptyDBRows) Next([]driver.Value) error { return io.EOF }

type bearerClientTestTransport struct {
	mu     sync.Mutex
	key    *rsa.PrivateKey
	kid    string
	issuer string
	hits   map[string]int
}

func newBearerClientTestTransport(t *testing.T, issuer string) *bearerClientTestTransport {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	return &bearerClientTestTransport{
		key:    key,
		kid:    "core-bearer-key-1",
		issuer: issuer,
		hits:   map[string]int{},
	}
}

func (tr *bearerClientTestTransport) count(path string) int {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return tr.hits[path]
}

func (tr *bearerClientTestTransport) mintAccessToken(t *testing.T, audience string) string {
	t.Helper()
	now := time.Now()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss":    tr.issuer,
		"aud":    audience,
		"sub":    "user-1",
		"groups": []string{"engineering"},
		"iat":    now.Add(-time.Minute).Unix(),
		"exp":    now.Add(time.Hour).Unix(),
	})
	tok.Header["kid"] = tr.kid
	signed, err := tok.SignedString(tr.key)
	if err != nil {
		t.Fatalf("sign access token: %v", err)
	}
	return signed
}

func (tr *bearerClientTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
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

// TestBuildScopedTokenChainOIDCBearerNilHTTPClientFailsClosed proves that when
// ESHU_AUTH_RESOURCE_URI is configured, a nil HTTPClient fails closed with
// oidcbearer.ErrHTTPClientRequired before any DB query or network fetch (#11945).
func TestBuildScopedTokenChainOIDCBearerNilHTTPClientFailsClosed(t *testing.T) {
	t.Parallel()

	dbQueried := false
	db := sql.OpenDB(emptyDBConnector{onQuery: func(string) { dbQueried = true }})
	t.Cleanup(func() { _ = db.Close() })

	_, err := BuildScopedTokenChain(context.Background(), ScopedTokenDeps{
		Getenv: func(key string) string {
			if key == "ESHU_AUTH_RESOURCE_URI" {
				return "https://api.example.test"
			}
			return ""
		},
		DB: db,
	})
	if !errors.Is(err, oidcbearer.ErrHTTPClientRequired) {
		t.Fatalf("BuildScopedTokenChain(nil HTTPClient) err = %v, want ErrHTTPClientRequired", err)
	}
	if dbQueried {
		t.Fatal("DB queried despite nil HTTPClient; must fail closed before any query or fetch")
	}
}

// TestBuildScopedTokenChainOIDCBearerUsesInjectedHTTPClient proves
// BuildScopedTokenChain threads ScopedTokenDeps.HTTPClient into oidcbearer so
// both OIDC discovery and JWKS fetches traverse the injected client (#11945).
func TestBuildScopedTokenChainOIDCBearerUsesInjectedHTTPClient(t *testing.T) {
	t.Parallel()

	const issuer = "https://idp.example.test"
	const audience = "https://api.example.test"
	configJSON := fmt.Sprintf(`{
		"version": 1,
		"providers": [{
			"provider_config_id": "pc_env_1",
			"issuer_url": %q,
			"client_id": "client-1",
			"redirect_url": "https://api.example.test/api/v0/auth/oidc/callback",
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

	db := sql.OpenDB(emptyDBConnector{})
	t.Cleanup(func() { _ = db.Close() })

	transport := newBearerClientTestTransport(t, issuer)
	chain, err := BuildScopedTokenChain(context.Background(), ScopedTokenDeps{
		Getenv: func(key string) string {
			switch key {
			case "ESHU_AUTH_RESOURCE_URI":
				return audience
			case coreEnvAuthOIDCConfigFile:
				return configPath
			default:
				return ""
			}
		},
		DB:         db,
		HTTPClient: &http.Client{Transport: transport},
	})
	if err != nil {
		t.Fatalf("BuildScopedTokenChain() error = %v", err)
	}
	if got := transport.count("/.well-known/openid-configuration"); got != 1 {
		t.Fatalf("discovery hits = %d, want 1 via injected HTTPClient", got)
	}

	token := transport.mintAccessToken(t, audience)
	authCtx, ok, err := chain.Resolver.ResolveScopedToken(context.Background(), token)
	if err != nil || !ok {
		t.Fatalf("ResolveScopedToken() = (%+v, %v, %v), want resolved", authCtx, ok, err)
	}
	if authCtx.TenantID != "tenant_a" || len(authCtx.RoleIDs) != 1 || authCtx.RoleIDs[0] != "role_engineer" {
		t.Fatalf("authCtx = %+v, want tenant_a / role_engineer", authCtx)
	}
	if got := transport.count("/jwks"); got != 1 {
		t.Fatalf("jwks hits = %d, want 1 via injected HTTPClient", got)
	}
}
