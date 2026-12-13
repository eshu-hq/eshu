// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package oidclogin

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
)

func defaultTenantDBProvider(tenantID string) ProviderConfig {
	return ProviderConfig{
		ProviderConfigID: "db-provider-1",
		IssuerURL:        "https://idp.example.test/oauth2/default",
		ClientID:         "db-client-id",
		ClientSecret:     "db-client-secret",
		RedirectURL:      "https://eshu.example.test/api/v0/auth/oidc/callback",
		Scopes:           []string{"openid", "email"},
		TenantID:         tenantID,
		WorkspaceID:      "workspace_default",
		SubjectClaim:     "sub",
		EmailClaim:       "email",
	}
}

// TestServiceResolvesOmittedTenantToDefaultForDBProviders proves a login start
// that names no tenant looks the DB-backed provider up in the configured
// default tenant (#12774) and logs in with that tenant, while an explicit
// tenant still wins over the default.
func TestServiceResolvesOmittedTenantToDefaultForDBProviders(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)

	t.Run("omitted tenant uses default", func(t *testing.T) {
		resolver := &fakeDBProviderResolver{provider: defaultTenantDBProvider("default"), found: true}
		store := &fakeStateStore{}
		service := NewService(Config{StateTTL: 10 * time.Minute}, store, StaticGrantResolver{}, fakeConnectorFactory(t),
			WithNow(func() time.Time { return now }),
			WithSecretGenerator(sequenceOIDCSecrets("state-secret", "nonce-secret")),
			WithDBProviderResolver(resolver), WithDefaultTenantID("default"))

		if _, err := service.StartOIDCLogin(context.Background(), auth.OIDCLoginStartRequest{ProviderConfigID: "db-provider-1"}); err != nil {
			t.Fatalf("StartOIDCLogin() error = %v, want the default-tenant DB provider to resolve", err)
		}
		if resolver.gotTenant != "default" {
			t.Fatalf("resolver tenant = %q, want default", resolver.gotTenant)
		}
		if len(store.created) != 1 || store.created[0].TenantID != "default" {
			t.Fatalf("created state tenant = %+v, want one state for tenant default", store.created)
		}
	})

	t.Run("configured default is honoured", func(t *testing.T) {
		resolver := &fakeDBProviderResolver{provider: defaultTenantDBProvider("acme"), found: true}
		service := NewService(Config{StateTTL: 10 * time.Minute}, &fakeStateStore{}, StaticGrantResolver{}, fakeConnectorFactory(t),
			WithNow(func() time.Time { return now }),
			WithSecretGenerator(sequenceOIDCSecrets("state-secret", "nonce-secret")),
			WithDBProviderResolver(resolver), WithDefaultTenantID("acme"))
		if _, err := service.StartOIDCLogin(context.Background(), auth.OIDCLoginStartRequest{ProviderConfigID: "db-provider-1"}); err != nil {
			t.Fatalf("StartOIDCLogin() error = %v", err)
		}
		if resolver.gotTenant != "acme" {
			t.Fatalf("resolver tenant = %q, want acme", resolver.gotTenant)
		}
	})

	t.Run("explicit tenant wins", func(t *testing.T) {
		resolver := &fakeDBProviderResolver{provider: defaultTenantDBProvider("tenant_a"), found: true}
		service := NewService(Config{StateTTL: 10 * time.Minute}, &fakeStateStore{}, StaticGrantResolver{}, fakeConnectorFactory(t),
			WithNow(func() time.Time { return now }),
			WithSecretGenerator(sequenceOIDCSecrets("state-secret", "nonce-secret")),
			WithDBProviderResolver(resolver), WithDefaultTenantID("default"))
		if _, err := service.StartOIDCLogin(context.Background(), auth.OIDCLoginStartRequest{ProviderConfigID: "db-provider-1", TenantID: "tenant_a"}); err != nil {
			t.Fatalf("StartOIDCLogin() error = %v", err)
		}
		if resolver.gotTenant != "tenant_a" {
			t.Fatalf("resolver tenant = %q, want the explicit tenant_a", resolver.gotTenant)
		}
	})

	t.Run("no default configured keeps the old fail-closed behavior", func(t *testing.T) {
		resolver := &fakeDBProviderResolver{provider: defaultTenantDBProvider("default"), found: true}
		service := NewService(Config{StateTTL: 10 * time.Minute}, &fakeStateStore{}, StaticGrantResolver{}, fakeConnectorFactory(t),
			WithNow(func() time.Time { return now }), WithDBProviderResolver(resolver))
		if _, err := service.StartOIDCLogin(context.Background(), auth.OIDCLoginStartRequest{ProviderConfigID: "db-provider-1"}); err == nil {
			t.Fatal("StartOIDCLogin() error = nil, want ErrOIDCLoginInvalidRequest when no default tenant is configured")
		}
		if resolver.called {
			t.Fatal("resolver consulted with an empty tenant")
		}
	})
}

// TestServiceOmittedTenantStillUsesEnvProviderTenant proves the default tenant
// never overrides an env-file provider's own tenant: an env provider in a
// non-default tenant keeps logging in when the request names no tenant.
func TestServiceOmittedTenantStillUsesEnvProviderTenant(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)
	resolver := &fakeDBProviderResolver{}
	store := &fakeStateStore{}
	service := NewService(Config{
		DefaultProviderID: "env-provider",
		Providers: []ProviderConfig{{
			ProviderConfigID: "env-provider",
			IssuerURL:        "https://idp.example.test/oauth2/default",
			ClientID:         "env-client-id",
			RedirectURL:      "https://eshu.example.test/api/v0/auth/oidc/callback",
			TenantID:         "acme",
			WorkspaceID:      "workspace_a",
		}},
		StateTTL: 10 * time.Minute,
	}, store, StaticGrantResolver{}, fakeConnectorFactory(t),
		WithNow(func() time.Time { return now }),
		WithSecretGenerator(sequenceOIDCSecrets("state-secret", "nonce-secret")),
		WithDBProviderResolver(resolver), WithDefaultTenantID("default"))

	if _, err := service.StartOIDCLogin(context.Background(), auth.OIDCLoginStartRequest{ProviderConfigID: "env-provider"}); err != nil {
		t.Fatalf("StartOIDCLogin() error = %v, want the env provider in tenant acme to log in without tenant_id", err)
	}
	if len(store.created) != 1 || store.created[0].TenantID != "acme" {
		t.Fatalf("created state = %+v, want tenant acme from the env provider", store.created)
	}
	if resolver.called {
		t.Fatal("DB resolver consulted for an env provider")
	}
}
