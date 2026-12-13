// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query"
)

// samlStubConnector is a *sql.DB that never opens a connection: SAML handler
// construction only wraps the handle in stores and runs no query.
type samlStubConnector struct{}

func (samlStubConnector) Connect(context.Context) (driver.Conn, error) {
	return nil, errors.New("samlStubConnector: no connections in construction-only tests")
}
func (samlStubConnector) Driver() driver.Driver { return nil }

const envAuthSAMLEnabledForTest = "ESHU_AUTH_SAML_ENABLED"

func samlEnvWith(overrides map[string]string) func(string) string {
	base := samlTestGetenv()
	return func(key string) string {
		if v, ok := overrides[key]; ok {
			return v
		}
		return base(key)
	}
}

// TestNewSAMLHandlerActivation proves ESHU_AUTH_SAML_ENABLED (#12774) mounts
// DB-backed SAML without ESHU_SAML_PROVIDERS_JSON, mirrors GitHub and OIDC
// activation precedence (false disables even with env providers, an unparsable
// value is a startup error), and leaves the env-provider path unchanged.
func TestNewSAMLHandlerActivation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		env         func(string) string
		wantMounted bool
		wantIDs     []string
		wantErr     string
	}{
		{name: "nothing configured stays off", env: func(string) string { return "" }},
		{name: "enabled without providers json mounts DB-only", env: samlEnvWith(map[string]string{envSAMLProvidersJSON: "", envAuthSAMLEnabledForTest: "true"}), wantMounted: true},
		{name: "disabled without providers json stays off", env: samlEnvWith(map[string]string{envSAMLProvidersJSON: "", envAuthSAMLEnabledForTest: "false"})},
		{name: "disabled wins over providers json", env: samlEnvWith(map[string]string{envAuthSAMLEnabledForTest: "false"})},
		{name: "providers json alone still mounts, unchanged", env: samlTestGetenv(), wantMounted: true, wantIDs: []string{"provider_a"}},
		{name: "enabled with providers json keeps env providers", env: samlEnvWith(map[string]string{envAuthSAMLEnabledForTest: "true"}), wantMounted: true, wantIDs: []string{"provider_a"}},
		{name: "unparsable enabled value is an error", env: samlEnvWith(map[string]string{envAuthSAMLEnabledForTest: "maybe"}), wantErr: envAuthSAMLEnabledForTest},
		{name: "empty providers json without enabled fails closed", env: samlEnvWith(map[string]string{envSAMLProvidersJSON: "[]"}), wantErr: "at least one SAML provider is required"},
		{name: "empty providers json with enabled mounts DB-only", env: samlEnvWith(map[string]string{envSAMLProvidersJSON: "[]", envAuthSAMLEnabledForTest: "true"}), wantMounted: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			database := sql.OpenDB(samlStubConnector{})
			t.Cleanup(func() { _ = database.Close() })
			handler, err := newSAMLHandler(database, nil, tc.env, fakeBrowserSessionStore{}, query.CookieSecureAuto, nil)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("newSAMLHandler() error = %v, want it to name %s", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("newSAMLHandler() error = %v", err)
			}
			if (handler != nil) != tc.wantMounted {
				t.Fatalf("handler mounted = %t, want %t", handler != nil, tc.wantMounted)
			}
			if handler == nil {
				return
			}
			got := handler.RegisteredProviderIDs()
			if len(got) != len(tc.wantIDs) {
				t.Fatalf("RegisteredProviderIDs() = %v, want %v", got, tc.wantIDs)
			}
			for i := range got {
				if got[i] != tc.wantIDs[i] {
					t.Fatalf("RegisteredProviderIDs() = %v, want %v", got, tc.wantIDs)
				}
			}
		})
	}
}

// TestNewSAMLHandlerEnabledStillRequiresPostgres proves enabling SAML without a
// database fails closed at startup.
func TestNewSAMLHandlerEnabledStillRequiresPostgres(t *testing.T) {
	t.Parallel()
	env := samlEnvWith(map[string]string{envSAMLProvidersJSON: "", envAuthSAMLEnabledForTest: "true"})
	_, err := newSAMLHandler(nil, nil, env, fakeBrowserSessionStore{}, query.CookieSecureAuto, nil)
	if err == nil || !strings.Contains(err.Error(), "postgres is required") {
		t.Fatalf("newSAMLHandler() error = %v, want the postgres requirement", err)
	}
}

// TestNewSAMLHandlerEnabledStillRequiresSessions proves enabling SAML without
// a browser session store fails closed at startup rather than mounting routes
// that could not mint a session after a successful assertion.
func TestNewSAMLHandlerEnabledStillRequiresSessions(t *testing.T) {
	t.Parallel()
	env := samlEnvWith(map[string]string{envSAMLProvidersJSON: "", envAuthSAMLEnabledForTest: "true"})
	database := sql.OpenDB(samlStubConnector{})
	t.Cleanup(func() { _ = database.Close() })
	handler, err := newSAMLHandler(database, nil, env, nil, query.CookieSecureAuto, nil)
	if err == nil || !strings.Contains(err.Error(), "browser sessions are required") {
		t.Fatalf("newSAMLHandler() = %v, %v, want the browser-session requirement", handler, err)
	}
	if handler != nil {
		t.Fatalf("newSAMLHandler() mounted a handler without sessions")
	}
}
