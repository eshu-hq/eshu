// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package oidclogin

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/secretcrypto"
)

// oidcProbeTransport is a counting RoundTripper that serves canned OIDC
// discovery/JWKS documents for issuer https://idp.example.test.
type oidcProbeTransport struct {
	hits atomic.Int64
}

func (t *oidcProbeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.hits.Add(1)
	body := `{"issuer":"https://idp.example.test","authorization_endpoint":"https://idp.example.test/authorize","token_endpoint":"https://idp.example.test/token","jwks_uri":"https://idp.example.test/jwks","id_token_signing_alg_values_supported":["RS256"]}`
	if strings.HasSuffix(req.URL.Path, "/jwks") {
		body = `{"keys":[]}`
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

// sealOIDCProbeSecret seals a well-formed client_secret payload for pc_1/rev_1.
func sealOIDCProbeSecret(t *testing.T, kr *secretcrypto.Keyring) string {
	t.Helper()
	sealed, err := kr.Seal([]byte(`{"client_secret":"probe-secret"}`), []byte(ProviderSecretAAD("pc_1", "rev_1")))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	return sealed
}

// TestTestConnectionNilProbeFailsClosed proves a nil probe client errors
// instead of falling back to http.DefaultClient (issue #11862).
func TestTestConnectionNilProbeFailsClosed(t *testing.T) {
	t.Parallel()
	kr := testDBProviderKeyring(t)
	sealed := sealOIDCProbeSecret(t, kr)

	_, err := TestConnection(context.Background(), nil, kr, "pc_1", "rev_1", "https://idp.example.test", sealed)
	if err == nil {
		t.Fatal("TestConnection() with nil probe error = nil, want fail-closed error")
	}
	if !strings.Contains(err.Error(), "probe") {
		t.Fatalf("TestConnection() error = %v, want it to name the probe client", err)
	}
}

// TestTestConnectionUsesInjectedProbeClient proves discovery goes through
// the injected client and only that client.
func TestTestConnectionUsesInjectedProbeClient(t *testing.T) {
	t.Parallel()
	kr := testDBProviderKeyring(t)
	sealed := sealOIDCProbeSecret(t, kr)
	transport := &oidcProbeTransport{}
	probe := &http.Client{Transport: transport}

	result, err := TestConnection(context.Background(), probe, kr, "pc_1", "rev_1", "https://idp.example.test", sealed)
	if err != nil {
		t.Fatalf("TestConnection() error = %v", err)
	}
	if !result.OK {
		t.Fatalf("TestConnection() = %+v, want OK", result)
	}
	if transport.hits.Load() < 1 {
		t.Fatal("injected probe transport was never hit; discovery must use the injected client")
	}
}

// TestTestConnectionInjectedDiscoverBypassesProbeGuard proves the internal
// discover seam still works with a nil probe (guard is discover==nil &&
// probe==nil).
func TestTestConnectionInjectedDiscoverBypassesProbeGuard(t *testing.T) {
	t.Parallel()
	kr := testDBProviderKeyring(t)
	sealed := sealOIDCProbeSecret(t, kr)
	discover := func(context.Context, string) error { return nil }

	result, err := testConnection(context.Background(), nil, kr, "pc_1", "rev_1", "https://idp.example.test", sealed, discover)
	if err != nil {
		t.Fatalf("testConnection() error = %v", err)
	}
	if !result.OK {
		t.Fatalf("testConnection() = %+v, want OK with injected discover", result)
	}
}
