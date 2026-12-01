// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package githublogin

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// testLoginHTTPClient returns the explicit client connector tests pass to
// NewGitHubConnector, mirroring a host's 15-second login client.
func testLoginHTTPClient() *http.Client {
	return &http.Client{Timeout: 15 * time.Second}
}

// countingTransport delegates to the default transport (to reach the
// httptest fake) while counting each path it carries, so a test can prove
// every GitHub leg used the injected client and not an inline one.
type countingTransport struct {
	base http.RoundTripper
	mu   sync.Mutex
	hits map[string]int
}

func (c *countingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	c.mu.Lock()
	c.hits[req.URL.Path]++
	c.mu.Unlock()
	return c.base.RoundTrip(req) //nolint:wrapcheck // test transport forwards unchanged
}

func (c *countingTransport) count(path string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hits[path]
}

// TestNewGitHubConnectorNilLoginClientFailsClosed proves a nil login
// client errors before any secret read (issue #11865).
func TestNewGitHubConnectorNilLoginClientFailsClosed(t *testing.T) {
	t.Parallel()
	_, err := NewGitHubConnector(context.Background(), ProviderConfig{
		ClientID:         "client-id",
		ClientSecretFile: "/nonexistent/secret",
		RedirectURL:      "https://eshu.example.test/callback",
		AllowedOrgs:      []string{"eshu-hq"},
	}, nil)
	if err == nil {
		t.Fatal("NewGitHubConnector(nil client) error = nil, want fail-closed error")
	}
	if !strings.Contains(err.Error(), "login http client") {
		t.Fatalf("error = %v, want it to name the login http client (before secret read)", err)
	}
}

// TestGitHubConnectorUsesInjectedLoginClientForEveryLeg proves the token
// exchange and every identity call traverse the injected client.
func TestGitHubConnectorUsesInjectedLoginClientForEveryLeg(t *testing.T) {
	t.Parallel()
	server := fakeGitHubServer(t, true)
	defer server.Close()

	transport := &countingTransport{base: http.DefaultTransport, hits: map[string]int{}}
	client := &http.Client{Transport: transport}
	connector, err := NewGitHubConnector(context.Background(), ProviderConfig{
		ProviderConfigID: "github-dev",
		BaseURL:          server.URL,
		APIBaseURL:       server.URL,
		ClientID:         "client-id",
		ClientSecret:     "client-secret",
		RedirectURL:      "https://eshu.example.test/callback",
		AllowedOrgs:      []string{"eshu-hq"},
	}, client)
	if err != nil {
		t.Fatalf("NewGitHubConnector() error = %v", err)
	}
	tokens, err := connector.Exchange(context.Background(), "auth-code")
	if err != nil {
		t.Fatalf("Exchange() error = %v", err)
	}
	if _, err := connector.FetchIdentity(context.Background(), tokens.AccessToken, []string{"eshu-hq"}); err != nil {
		t.Fatalf("FetchIdentity() error = %v", err)
	}
	for _, path := range []string{"/login/oauth/access_token", "/user", "/user/emails", "/user/memberships/orgs", "/user/teams"} {
		if got := transport.count(path); got < 1 {
			t.Errorf("%s hits = %d, want >= 1 on the injected transport", path, got)
		}
	}
}
