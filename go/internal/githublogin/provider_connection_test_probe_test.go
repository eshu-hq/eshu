// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package githublogin

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/secretcrypto"
)

// testGitHubProbeKeyring builds a deterministic test keyring.
func testGitHubProbeKeyring(t *testing.T) *secretcrypto.Keyring {
	t.Helper()
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 19)
	}
	kr, err := secretcrypto.NewKeyring("k1", map[secretcrypto.KeyID][]byte{"k1": key})
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	return kr
}

// githubProbeTransport is a counting RoundTripper that serves a canned
// GitHub API-root 200.
type githubProbeTransport struct {
	hits atomic.Int64
}

func (t *githubProbeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.hits.Add(1)
	body := `{"current_user_url":"https://api.example.test/user"}`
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

// sealGitHubProbeSecret seals a well-formed client_secret payload for pc_1/rev_1.
func sealGitHubProbeSecret(t *testing.T, kr *secretcrypto.Keyring) string {
	t.Helper()
	sealed, err := kr.Seal([]byte(`{"client_secret":"probe-secret"}`), []byte(ProviderSecretAAD("pc_1", "rev_1")))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	return sealed
}

// TestTestConnectionNilProbeFailsClosed proves a nil probe client errors
// instead of falling back to a locally built client (issue #11862).
func TestTestConnectionNilProbeFailsClosed(t *testing.T) {
	t.Parallel()
	kr := testGitHubProbeKeyring(t)
	sealed := sealGitHubProbeSecret(t, kr)

	_, err := TestConnection(context.Background(), nil, kr, "pc_1", "rev_1", "https://api.example.test", sealed)
	if err == nil {
		t.Fatal("TestConnection() with nil probe error = nil, want fail-closed error")
	}
	if !strings.Contains(err.Error(), "probe") {
		t.Fatalf("TestConnection() error = %v, want it to name the probe client", err)
	}
}

// TestTestConnectionUsesInjectedProbeClient proves the API-root probe goes
// through the injected client.
func TestTestConnectionUsesInjectedProbeClient(t *testing.T) {
	t.Parallel()
	kr := testGitHubProbeKeyring(t)
	sealed := sealGitHubProbeSecret(t, kr)
	transport := &githubProbeTransport{}
	probe := &http.Client{Transport: transport}

	result, err := TestConnection(context.Background(), probe, kr, "pc_1", "rev_1", "https://api.example.test", sealed)
	if err != nil {
		t.Fatalf("TestConnection() error = %v", err)
	}
	if !result.OK {
		t.Fatalf("TestConnection() = %+v, want OK", result)
	}
	if transport.hits.Load() < 1 {
		t.Fatal("injected probe transport was never hit; API-root probe must use the injected client")
	}
}
