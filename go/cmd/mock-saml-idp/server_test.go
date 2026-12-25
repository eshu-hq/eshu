// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testEntityID = "https://mock-saml-idp.example.test/metadata"

func newTestServer(t *testing.T, cfg ServerConfig) (*httptest.Server, *Server) {
	t.Helper()
	ts := httptest.NewUnstartedServer(http.NotFoundHandler())
	addr := "http://" + ts.Listener.Addr().String()
	if strings.TrimSpace(cfg.BaseURL) == "" {
		cfg.BaseURL = addr
	}
	if strings.TrimSpace(cfg.EntityID) == "" {
		cfg.EntityID = testEntityID
	}
	if cfg.Identity.Subject == "" {
		cfg.Identity = IdentityConfig{
			Subject: "member-user-1",
			Email:   "member.user@example.test",
			Groups:  []string{"member"},
		}
	}
	srv, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ts.Config.Handler = srv.Mux()
	ts.Start()
	t.Cleanup(ts.Close)
	return ts, srv
}

func TestMockSAMLIDPMetadataAndHealth(t *testing.T) {
	t.Parallel()

	ts, _ := newTestServer(t, ServerConfig{})

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ts.URL+"/metadata", nil)
	if err != nil {
		t.Fatalf("new /metadata request: %v", err)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("GET /metadata: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/metadata status = %d, want 200", resp.StatusCode)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read /metadata: %v", err)
	}
	var md struct {
		XMLName  xml.Name `xml:"EntityDescriptor"`
		EntityID string   `xml:"entityID,attr"`
	}
	if err := xml.Unmarshal(raw, &md); err != nil {
		t.Fatalf("unmarshal /metadata XML: %v", err)
	}
	if md.EntityID != testEntityID {
		t.Fatalf("EntityID = %q, want %q", md.EntityID, testEntityID)
	}
	if !strings.Contains(string(raw), "IDPSSODescriptor") || !strings.Contains(string(raw), "X509Certificate") {
		t.Fatalf("metadata missing IDPSSODescriptor or X509Certificate")
	}
}
