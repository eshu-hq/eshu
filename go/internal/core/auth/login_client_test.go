// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"bytes"
	"database/sql"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestBuildWiringNilLoginClientDisablesLogin proves the wiring fail-closed:
// with OIDC and GitHub login enabled and a database, a nil LoginHTTPClient
// still builds but substitutes the empty (503) login handlers, while an
// explicit client wires live services. Never a default client (#11865).
func TestBuildWiringNilLoginClientDisablesLogin(t *testing.T) {
	t.Parallel()
	database, err := sql.Open("authfail", "")
	if err != nil {
		t.Fatalf("open fixture db: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	getenv := func(key string) string {
		switch key {
		case coreEnvAuthOIDCEnabled, coreEnvAuthGitHubEnabled:
			return "true"
		default:
			return validDEKEnv(key)
		}
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))
	wiring, err := BuildWiring(Deps{Getenv: getenv, DB: database, Logger: logger})
	if err != nil {
		t.Fatalf("BuildWiring(nil LoginHTTPClient) err = %v, want build", err)
	}
	if wiring.OIDCLogin == nil || wiring.OIDCLogin.Service != nil {
		t.Fatalf("OIDCLogin = %+v, want empty fail-closed handler (nil Service)", wiring.OIDCLogin)
	}
	if wiring.GitHubLogin == nil || wiring.GitHubLogin.Service != nil {
		t.Fatalf("GitHubLogin = %+v, want empty fail-closed handler (nil Service)", wiring.GitHubLogin)
	}
	logged := logBuf.String()
	for _, eventKey := range []string{"auth.oidc.login_client_missing", "auth.github.login_client_missing"} {
		if got := strings.Count(logged, eventKey); got != 1 {
			t.Fatalf("wiring log = %q, want exactly one %s warning, got %d", logBuf.String(), eventKey, got)
		}
	}

	wiring, err = BuildWiring(Deps{
		Getenv:          getenv,
		DB:              database,
		Logger:          logger,
		LoginHTTPClient: &http.Client{Timeout: time.Second},
	})
	if err != nil {
		t.Fatalf("BuildWiring(with LoginHTTPClient) err = %v, want build", err)
	}
	if wiring.OIDCLogin.Service == nil {
		t.Fatal("OIDCLogin.Service = nil with LoginHTTPClient, want live service")
	}
	if wiring.GitHubLogin.Service == nil {
		t.Fatal("GitHubLogin.Service = nil with LoginHTTPClient, want live service")
	}
}
