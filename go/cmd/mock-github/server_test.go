// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func defaultTestIdentity() IdentityConfig {
	return IdentityConfig{
		Login:  "e2e-github-user",
		UserID: 1001,
		Email:  "e2e-github-user@example.test",
		Org:    "eshu-e2e-org",
		Teams:  []TeamHandle{{Org: "eshu-e2e-org", Slug: "platform-team"}},
	}
}

func newTestServer(t *testing.T, cfg ServerConfig) *httptest.Server {
	t.Helper()
	srv, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ts := httptest.NewServer(srv.Mux())
	t.Cleanup(ts.Close)
	return ts
}

func TestMockGitHubOAuthAndIdentityEndpoints(t *testing.T) {
	t.Parallel()

	ts := newTestServer(t, ServerConfig{Identity: defaultTestIdentity()})
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	authURL := ts.URL + "/login/oauth/authorize?client_id=eshu-client&redirect_uri=" +
		url.QueryEscape("https://console.example.test/api/v0/auth/github/callback") +
		"&state=state-value"
	authReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, authURL, nil)
	if err != nil {
		t.Fatalf("new authorize request: %v", err)
	}
	resp, err := client.Do(authReq)
	if err != nil {
		t.Fatalf("GET authorize: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("authorize status = %d, want 302", resp.StatusCode)
	}
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatalf("parse redirect Location: %v", err)
	}
	code := loc.Query().Get("code")
	if code == "" || loc.Query().Get("state") != "state-value" {
		t.Fatalf("redirect Location = %q, want code and state=state-value", loc.String())
	}

	form := url.Values{
		"client_id":     {"eshu-client"},
		"client_secret": {"unused-mock-secret"},
		"code":          {code},
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/login/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatalf("new token request: %v", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	tokResp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("POST access_token: %v", err)
	}
	defer func() { _ = tokResp.Body.Close() }()
	if tokResp.StatusCode != http.StatusOK {
		t.Fatalf("access_token status = %d, want 200", tokResp.StatusCode)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
	}
	if err := json.NewDecoder(tokResp.Body).Decode(&tok); err != nil {
		t.Fatalf("decode access_token: %v", err)
	}
	if tok.AccessToken == "" {
		t.Fatal("access_token is empty")
	}

	userReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ts.URL+"/user", nil)
	if err != nil {
		t.Fatalf("new /user request: %v", err)
	}
	userReq.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	userResp, err := ts.Client().Do(userReq)
	if err != nil {
		t.Fatalf("GET /user: %v", err)
	}
	defer func() { _ = userResp.Body.Close() }()
	var user struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
	}
	if err := json.NewDecoder(userResp.Body).Decode(&user); err != nil {
		t.Fatalf("decode /user: %v", err)
	}
	if user.ID != 1001 || user.Login != "e2e-github-user" {
		t.Fatalf("unexpected /user = %+v", user)
	}

	emailReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ts.URL+"/user/emails", nil)
	if err != nil {
		t.Fatalf("new /user/emails request: %v", err)
	}
	emailReq.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	emailResp, err := ts.Client().Do(emailReq)
	if err != nil {
		t.Fatalf("GET /user/emails: %v", err)
	}
	defer func() { _ = emailResp.Body.Close() }()
	var emails []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	if err := json.NewDecoder(emailResp.Body).Decode(&emails); err != nil {
		t.Fatalf("decode /user/emails: %v", err)
	}
	if len(emails) != 1 || emails[0].Email != "e2e-github-user@example.test" || !emails[0].Primary || !emails[0].Verified {
		t.Fatalf("unexpected /user/emails = %+v", emails)
	}
}
