// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package githublogin

import (
	"context"
	"testing"
)

// recordingDBProviderResolver records the tenant it was asked for and returns
// a canned provider.
type recordingDBProviderResolver struct {
	called    bool
	gotTenant string
	provider  ProviderConfig
}

func (r *recordingDBProviderResolver) ResolveProvider(_ context.Context, _, tenantID, _ string) (ProviderConfig, bool, error) {
	r.called = true
	r.gotTenant = tenantID
	return r.provider, true, nil
}

func dbGitHubProvider(tenantID string) ProviderConfig {
	provider := testProvider()
	provider.ProviderConfigID = "db-github"
	provider.TenantID = tenantID
	return provider
}

// TestStartGitHubLoginResolvesOmittedTenantToDefault proves a login start that
// names no tenant looks the DB-backed provider up in the configured default
// tenant (#12774), an explicit tenant still wins, and without a configured
// default the DB lookup is skipped as before.
func TestStartGitHubLoginResolvesOmittedTenantToDefault(t *testing.T) {
	t.Parallel()

	t.Run("omitted tenant uses default", func(t *testing.T) {
		resolver := &recordingDBProviderResolver{provider: dbGitHubProvider("default")}
		store := &fakeStateStore{}
		service := NewService(Config{}, store, StaticGrantResolver{}, fakeConnectorFactory(Identity{}),
			WithDBProviderResolver(resolver), WithDefaultTenantID("default"),
			WithSecretGenerator(sequenceSecrets("state-secret")))
		if _, err := service.StartGitHubLogin(context.Background(), StartRequest{ProviderConfigID: "db-github"}); err != nil {
			t.Fatalf("StartGitHubLogin() error = %v, want the default-tenant DB provider to resolve", err)
		}
		if resolver.gotTenant != "default" {
			t.Fatalf("resolver tenant = %q, want default", resolver.gotTenant)
		}
		if len(store.created) != 1 || store.created[0].TenantID != "default" {
			t.Fatalf("created state = %+v, want one state for tenant default", store.created)
		}
	})

	t.Run("explicit tenant wins", func(t *testing.T) {
		resolver := &recordingDBProviderResolver{provider: dbGitHubProvider("tenant_a")}
		service := NewService(Config{}, &fakeStateStore{}, StaticGrantResolver{}, fakeConnectorFactory(Identity{}),
			WithDBProviderResolver(resolver), WithDefaultTenantID("default"),
			WithSecretGenerator(sequenceSecrets("state-secret")))
		if _, err := service.StartGitHubLogin(context.Background(), StartRequest{ProviderConfigID: "db-github", TenantID: "tenant_a"}); err != nil {
			t.Fatalf("StartGitHubLogin() error = %v", err)
		}
		if resolver.gotTenant != "tenant_a" {
			t.Fatalf("resolver tenant = %q, want the explicit tenant_a", resolver.gotTenant)
		}
	})

	t.Run("no default keeps the old fail-closed behavior", func(t *testing.T) {
		resolver := &recordingDBProviderResolver{provider: dbGitHubProvider("default")}
		service := NewService(Config{}, &fakeStateStore{}, StaticGrantResolver{}, fakeConnectorFactory(Identity{}),
			WithDBProviderResolver(resolver), WithSecretGenerator(sequenceSecrets("state-secret")))
		if _, err := service.StartGitHubLogin(context.Background(), StartRequest{ProviderConfigID: "db-github"}); err == nil {
			t.Fatal("StartGitHubLogin() error = nil, want ErrGitHubLoginInvalidRequest without a default tenant")
		}
		if resolver.called {
			t.Fatal("resolver consulted with an empty tenant")
		}
	})
}

// TestStartGitHubLoginOmittedTenantStillUsesEnvProviderTenant proves the
// default tenant never overrides an env-file provider's own tenant.
func TestStartGitHubLoginOmittedTenantStillUsesEnvProviderTenant(t *testing.T) {
	t.Parallel()
	resolver := &recordingDBProviderResolver{}
	store := &fakeStateStore{}
	service := NewService(Config{
		DefaultProviderID: "github-dev",
		Providers:         []ProviderConfig{testProvider()}, // tenant_a
	}, store, StaticGrantResolver{}, fakeConnectorFactory(Identity{}),
		WithDBProviderResolver(resolver), WithDefaultTenantID("default"),
		WithSecretGenerator(sequenceSecrets("state-secret")))

	if _, err := service.StartGitHubLogin(context.Background(), StartRequest{ProviderConfigID: "github-dev"}); err != nil {
		t.Fatalf("StartGitHubLogin() error = %v, want the env provider in tenant_a to log in without tenant_id", err)
	}
	if len(store.created) != 1 || store.created[0].TenantID != "tenant_a" {
		t.Fatalf("created state = %+v, want tenant_a from the env provider", store.created)
	}
	if resolver.called {
		t.Fatal("DB resolver consulted for an env provider")
	}
}
