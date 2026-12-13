// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query"
)

// stubConnector is a *sql.DB that never opens a real connection: SAML handler
// construction only wraps the handle in stores, it runs no query.
type stubConnector struct{}

func (stubConnector) Connect(context.Context) (driver.Conn, error) {
	return nil, errors.New("stubConnector: no connections in construction-only tests")
}
func (stubConnector) Driver() driver.Driver { return nil }

type samlSessionsStub struct{ query.BrowserSessionStore }

const (
	samlActivationMetadataEnv = "SAML_ACTIVATION_METADATA_XML"
	samlActivationMetadata    = `<EntityDescriptor entityID="https://idp.example.com/metadata"/>`
	samlActivationProviders   = `[{"provider_config_id":"env_saml","service_provider_entity_id":"https://eshu.example.com/saml","service_provider_acs_url":"https://eshu.example.com/api/v0/auth/saml/acs","identity_provider_metadata_xml_env":"` + samlActivationMetadataEnv + `"}]`
)

func samlActivationEnv(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func buildSAMLForActivation(t *testing.T, env map[string]string) (*query.SAMLHandler, error) {
	t.Helper()
	database := sql.OpenDB(stubConnector{})
	t.Cleanup(func() { _ = database.Close() })
	return newCoreSAMLHandler(database, nil, samlActivationEnv(env), samlSessionsStub{}, query.CookieSecureAuto, nil, nil)
}

// TestNewCoreSAMLHandlerActivation proves ESHU_AUTH_SAML_ENABLED (#12774)
// mounts DB-backed SAML without ESHU_SAML_PROVIDERS_JSON, mirrors the GitHub
// and OIDC activation precedence (false disables even with env providers, an
// unparsable value is a startup error), and leaves the env-provider path
// unchanged.
func TestNewCoreSAMLHandlerActivation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		env         map[string]string
		wantMounted bool
		wantIDs     []string
		wantErr     string
	}{
		{name: "nothing configured stays off", env: map[string]string{}},
		{name: "enabled without providers json mounts DB-only", env: map[string]string{coreEnvAuthSAMLEnabled: "true"}, wantMounted: true},
		{name: "enabled accepts 1", env: map[string]string{coreEnvAuthSAMLEnabled: "1"}, wantMounted: true},
		{name: "disabled without providers json stays off", env: map[string]string{coreEnvAuthSAMLEnabled: "false"}},
		{
			name: "disabled wins over providers json",
			env: map[string]string{
				coreEnvAuthSAMLEnabled: "false", coreEnvSAMLProvidersJSON: samlActivationProviders, samlActivationMetadataEnv: samlActivationMetadata,
			},
		},
		{
			name: "providers json alone still mounts, unchanged",
			env: map[string]string{
				coreEnvSAMLProvidersJSON: samlActivationProviders, samlActivationMetadataEnv: samlActivationMetadata,
			},
			wantMounted: true, wantIDs: []string{"env_saml"},
		},
		{
			name: "enabled with providers json keeps env providers",
			env: map[string]string{
				coreEnvAuthSAMLEnabled: "true", coreEnvSAMLProvidersJSON: samlActivationProviders, samlActivationMetadataEnv: samlActivationMetadata,
			},
			wantMounted: true, wantIDs: []string{"env_saml"},
		},
		{name: "unparsable enabled value is an error", env: map[string]string{coreEnvAuthSAMLEnabled: "maybe"}, wantErr: coreEnvAuthSAMLEnabled},
		{name: "empty providers json without enabled fails closed", env: map[string]string{coreEnvSAMLProvidersJSON: "[]"}, wantErr: "at least one SAML provider is required"},
		{name: "empty providers json with enabled mounts DB-only", env: map[string]string{coreEnvSAMLProvidersJSON: "[]", coreEnvAuthSAMLEnabled: "true"}, wantMounted: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			handler, err := buildSAMLForActivation(t, tc.env)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("newCoreSAMLHandler() error = %v, want it to name %s", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("newCoreSAMLHandler() error = %v", err)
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

// TestNewCoreSAMLHandlerEnabledStillRequiresPostgres proves enabling SAML
// without a database fails closed at startup rather than mounting routes that
// can never resolve a provider.
func TestNewCoreSAMLHandlerEnabledStillRequiresPostgres(t *testing.T) {
	t.Parallel()
	_, err := newCoreSAMLHandler(nil, nil, samlActivationEnv(map[string]string{coreEnvAuthSAMLEnabled: "true"}),
		samlSessionsStub{}, query.CookieSecureAuto, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "postgres is required") {
		t.Fatalf("newCoreSAMLHandler() error = %v, want the postgres requirement", err)
	}
}

// TestNewCoreSAMLHandlerEnabledStillRequiresSessions proves enabling SAML
// without a browser session store fails closed at startup rather than
// mounting routes that could not mint a session after a valid assertion.
func TestNewCoreSAMLHandlerEnabledStillRequiresSessions(t *testing.T) {
	t.Parallel()
	database := sql.OpenDB(stubConnector{})
	t.Cleanup(func() { _ = database.Close() })
	handler, err := newCoreSAMLHandler(database, nil, samlActivationEnv(map[string]string{coreEnvAuthSAMLEnabled: "true"}),
		nil, query.CookieSecureAuto, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "browser sessions are required") {
		t.Fatalf("newCoreSAMLHandler() = %v, %v, want the browser-session requirement", handler, err)
	}
	if handler != nil {
		t.Fatalf("newCoreSAMLHandler() mounted a handler without sessions")
	}
}
