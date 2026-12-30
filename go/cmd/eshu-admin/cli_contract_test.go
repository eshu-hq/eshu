// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	buildinfo "github.com/eshu-hq/eshu/go/internal/contract/build"
)

// TestCLIContractPinsWireParity pins the shared exit-code table retained in
// contract.go, which the CLI wire contract depends on.
func TestCLIContractPinsWireParity(t *testing.T) {
	t.Parallel()
	for code, want := range map[string]int{
		"ambiguous":              3,
		"index_building":         4,
		"stale":                  4,
		"capability_degraded":    5,
		"partial":                5,
		"unsupported_capability": 6,
		"invalid_argument":       2,
		"not_found":              2,
		"scope_not_found":        2,
		"something_else":         1,
	} {
		if got := traceExitCode(code); got != want {
			t.Errorf("traceExitCode(%q) = %d, want %d", code, got, want)
		}
	}
}

// TestCLIContractSendsBearerCredential drives the real APIClient against a
// real server and proves the credential handling the contract requires: the
// API key travels as a Bearer [REDACTED] header, and the envelope MIME goes
// out on the Accept header that negotiates the canonical envelope.
func TestCLIContractSendsBearerCredential(t *testing.T) {
	t.Parallel()

	var gotAuth, gotAccept string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotAccept = r.Header.Get("Accept")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()

	client := &APIClient{BaseURL: server.URL, APIKey: "probe-key", HTTPClient: server.Client()}
	if err := client.GetEnvelope("/api/v0/health", nil); err != nil {
		t.Fatalf("client.GetEnvelope() error = %v", err)
	}
	if want := "Bearer probe-key"; gotAuth != want {
		t.Errorf("Authorization header = %q, want %q", gotAuth, want)
	}
	if gotAccept != eshuEnvelopeMIMEType {
		t.Errorf("Accept header = %q, want envelope MIME %q", gotAccept, eshuEnvelopeMIMEType)
	}
}

// TestCLIContractLocalRuntimeExcised pins the Wave 2 pure-Go core excision:
// the hidden local-host entrypoint and the local runtime launchers it served
// (local, graph, watch, index, mcp, api, serve) are gone from the core
// binary with the embedded local graph, embedded Postgres, and local
// supervisor they drove. Re-adding any of them fails closed here.
func TestCLIContractLocalRuntimeExcised(t *testing.T) {
	lockCommandTree(t)

	registered := map[string]bool{}
	for _, cmd := range rootCmd.Commands() {
		registered[cmd.Name()] = true
	}
	for _, gone := range []string{"local-host", "local", "graph", "watch", "w", "index", "mcp", "api", "serve"} {
		if registered[gone] {
			t.Errorf("excised local-runtime command %q is registered in eshu-admin; the local runtime was removed in the Wave 2 pure-Go core excision", gone)
		}
	}
}

// TestCLIContractPinsVersionReporting pins the version basis: the CLI reports
// buildinfo.AppVersion(), so a same-tree CLI and core build always report a
// non-empty version.
func TestCLIContractPinsVersionReporting(t *testing.T) {
	t.Parallel()
	if got := buildinfo.AppVersion(); got == "" {
		t.Error("buildinfo.AppVersion() is empty, want a non-empty version basis")
	}
}
