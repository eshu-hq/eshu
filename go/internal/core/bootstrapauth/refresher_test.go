// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package bootstrapauth

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestRefresherRevokesSessionWhenGroupsNoLongerMapToGrants(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 23, 11, 0, 0, 0, time.UTC)
	store := &fakeSessionRefreshStore{
		stale: []StaleSession{{
			SessionHash:              "sha256:session1",
			ExternalProviderConfigID: "okta-dev",
			ExternalSubjectIDHash:    "sha256:subject1",
			TenantID:                 "tenant_a",
			WorkspaceID:              "workspace_a",
			PolicyRevisionHash:       "sha256:policy",
			ExternalGroupHashes:      []string{"sha256:group"},
			RoleIDs:                  []string{"developer"},
		}},
	}
	resolver := &fakeRefreshResolver{ok: false}
	refresher := NewRefresher(store, resolver, RefreshConfig{
		BatchSize:     10,
		Window:        15 * time.Minute,
		SubjectLookup: alwaysActiveSubjectLookup{},
	}, WithRefreshNow(func() time.Time { return now }))

	outcome, err := refresher.RefreshOnce(context.Background())
	if err != nil {
		t.Fatalf("RefreshOnce() error = %v", err)
	}
	if outcome.Revoked != 1 || outcome.Refreshed != 0 {
		t.Fatalf("outcome = %#v, want revoked=1 refreshed=0", outcome)
	}
	if len(store.revoked) != 1 || store.revoked[0] != "sha256:session1" {
		t.Fatalf("revoked sessions = %#v, want [sha256:session1]", store.revoked)
	}
	if len(store.updated) != 0 {
		t.Fatalf("updated sessions = %#v, want none", store.updated)
	}
}

func TestRefresherPreservesSessionAndExtendsWindowWhenStillAuthorized(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 23, 11, 10, 0, 0, time.UTC)
	store := &fakeSessionRefreshStore{
		stale: []StaleSession{{
			SessionHash:              "sha256:session1",
			ExternalProviderConfigID: "okta-dev",
			ExternalSubjectIDHash:    "sha256:subject1",
			TenantID:                 "tenant_a",
			WorkspaceID:              "workspace_a",
			PolicyRevisionHash:       "sha256:policy",
			ExternalGroupHashes:      []string{"sha256:group"},
			RoleIDs:                  []string{"developer"},
		}},
	}
	resolver := &fakeRefreshResolver{
		ok: true,
		resolution: GrantResolution{
			RoleIDs:            []string{"developer"},
			PolicyRevisionHash: "sha256:policy",
			AllowedScopeIDs:    []string{"scope_a"},
		},
	}
	refresher := NewRefresher(store, resolver, RefreshConfig{
		BatchSize:     10,
		Window:        15 * time.Minute,
		SubjectLookup: alwaysActiveSubjectLookup{},
	}, WithRefreshNow(func() time.Time { return now }))

	outcome, err := refresher.RefreshOnce(context.Background())
	if err != nil {
		t.Fatalf("RefreshOnce() error = %v", err)
	}
	if outcome.Refreshed != 1 || outcome.Revoked != 0 {
		t.Fatalf("outcome = %#v, want refreshed=1 revoked=0", outcome)
	}
	if len(store.updated) != 1 {
		t.Fatalf("updated sessions = %d, want 1", len(store.updated))
	}
	got := store.updated[0]
	if got.SessionHash != "sha256:session1" || !got.ExternalAuthValidatedAt.Equal(now) || !got.ExternalAuthStaleAfter.Equal(now.Add(15*time.Minute)) {
		t.Fatalf("updated session = %#v, unexpected hash or timestamps", got)
	}
	if len(store.revoked) != 0 {
		t.Fatalf("revoked = %#v, want none", store.revoked)
	}
}

func TestRefresherDowngradesOwnerSessionToDeveloperCatalogSnapshot(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	store := &fakeSessionRefreshStore{
		stale: []StaleSession{{
			SessionHash:              "sha256:owner-session",
			ExternalProviderConfigID: "provider",
			ExternalSubjectIDHash:    "sha256:subject",
			TenantID:                 "tenant",
			WorkspaceID:              "workspace",
			PolicyRevisionHash:       "sha256:policy",
			ExternalGroupHashes:      []string{"sha256:group"},
			RoleIDs:                  []string{"owner"},
			AllScopes:                true,
		}},
	}
	resolver := &fakeRefreshResolver{
		ok: true,
		resolution: GrantResolution{
			RoleIDs:                      []string{"developer"},
			PolicyRevisionHash:           "sha256:policy",
			AllScopes:                    false,
			AllowedScopeIDs:              []string{"scope_a"},
			PermissionCatalogEnforced:    true,
			AllowedPermissionFeatures:    []string{"docs_semantic", "repository_content"},
			AllowedPermissionDataClasses: []string{"documentation_semantic", "repository_metadata", "source_content"},
		},
	}
	refresher := NewRefresher(store, resolver, RefreshConfig{
		BatchSize: 10, Window: 15 * time.Minute, SubjectLookup: alwaysActiveSubjectLookup{},
	}, WithRefreshNow(func() time.Time { return now }))

	outcome, err := refresher.RefreshOnce(context.Background())
	if err != nil {
		t.Fatalf("RefreshOnce() error = %v", err)
	}
	if outcome.Refreshed != 1 || outcome.Revoked != 0 || len(store.updated) != 1 {
		t.Fatalf("outcome = %#v, updated = %d, want one refreshed session", outcome, len(store.updated))
	}
	update := store.updated[0]
	if update.AllScopes {
		t.Fatalf("updated authorization = %#v, want AllScopes=false on owner downgrade", update)
	}
	if !slices.Equal(update.RoleIDs, []string{"developer"}) {
		t.Fatalf("updated role IDs = %#v, want [developer]", update.RoleIDs)
	}
}

func TestRefresherRevokesWhenStoredGroupHashesMissing(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 23, 11, 15, 0, 0, time.UTC)
	store := &fakeSessionRefreshStore{
		stale: []StaleSession{{
			SessionHash:              "sha256:session1",
			ExternalProviderConfigID: "okta-dev",
			ExternalSubjectIDHash:    "sha256:subject1",
			TenantID:                 "tenant_a",
			WorkspaceID:              "workspace_a",
			PolicyRevisionHash:       "sha256:policy",
			RoleIDs:                  []string{"developer"},
		}},
	}
	resolver := &fakeRefreshResolver{
		ok:         true,
		resolution: GrantResolution{RoleIDs: []string{"developer"}, PolicyRevisionHash: "sha256:policy"},
	}
	refresher := NewRefresher(store, resolver, RefreshConfig{
		BatchSize:     10,
		Window:        15 * time.Minute,
		SubjectLookup: alwaysActiveSubjectLookup{},
	}, WithRefreshNow(func() time.Time { return now }))

	outcome, err := refresher.RefreshOnce(context.Background())
	if err != nil {
		t.Fatalf("RefreshOnce() error = %v", err)
	}
	if outcome.Revoked != 1 || outcome.Refreshed != 0 || resolver.calls != 0 {
		t.Fatalf("outcome = %#v, calls = %d, want revoke without resolver call", outcome, resolver.calls)
	}
}

func TestRefresherRevokesWhenExternalSubjectDisabled(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 23, 11, 20, 0, 0, time.UTC)
	store := &fakeSessionRefreshStore{
		stale: []StaleSession{{
			SessionHash:              "sha256:session1",
			ExternalProviderConfigID: "okta-dev",
			ExternalSubjectIDHash:    "sha256:subject1",
			TenantID:                 "tenant_a",
			WorkspaceID:              "workspace_a",
			PolicyRevisionHash:       "sha256:policy",
			RoleIDs:                  []string{"developer"},
		}},
	}
	resolver := &fakeRefreshResolver{
		ok:         true,
		resolution: GrantResolution{RoleIDs: []string{"developer"}, PolicyRevisionHash: "sha256:policy"},
	}
	refresher := NewRefresher(store, resolver, RefreshConfig{
		BatchSize:     10,
		Window:        15 * time.Minute,
		SubjectLookup: fixedSubjectLookup{active: false},
	}, WithRefreshNow(func() time.Time { return now }))

	outcome, err := refresher.RefreshOnce(context.Background())
	if err != nil {
		t.Fatalf("RefreshOnce() error = %v", err)
	}
	if outcome.Revoked != 1 || resolver.calls != 0 {
		t.Fatalf("outcome = %#v, calls = %d, want subject-disabled revoke first", outcome, resolver.calls)
	}
}

func TestRefresherDoesNotRevokeOnProviderUnavailable(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 23, 11, 30, 0, 0, time.UTC)
	store := &fakeSessionRefreshStore{
		stale: []StaleSession{{
			SessionHash:              "sha256:session1",
			ExternalProviderConfigID: "okta-dev",
			ExternalSubjectIDHash:    "sha256:subject1",
			TenantID:                 "tenant_a",
			WorkspaceID:              "workspace_a",
			PolicyRevisionHash:       "sha256:policy",
			ExternalGroupHashes:      []string{"sha256:group"},
			RoleIDs:                  []string{"developer"},
		}},
	}
	resolver := &fakeRefreshResolver{err: errors.New("provider unavailable")}
	refresher := NewRefresher(store, resolver, RefreshConfig{
		BatchSize:     10,
		Window:        15 * time.Minute,
		SubjectLookup: alwaysActiveSubjectLookup{},
	}, WithRefreshNow(func() time.Time { return now }))

	outcome, err := refresher.RefreshOnce(context.Background())
	if err != nil {
		t.Fatalf("RefreshOnce() error = %v", err)
	}
	if outcome.ProviderUnavailable != 1 || len(store.revoked) != 0 || len(store.updated) != 0 {
		t.Fatalf("outcome = %#v, revoked = %v, updated = %v, want provider unavailable only", outcome, store.revoked, store.updated)
	}
}

func TestRefresherIsBoundedAndConcurrentSafe(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 23, 11, 50, 0, 0, time.UTC)
	store := &fakeSessionRefreshStore{
		stale: []StaleSession{{
			SessionHash:              "sha256:session1",
			ExternalProviderConfigID: "okta-dev",
			ExternalSubjectIDHash:    "sha256:subject1",
			TenantID:                 "tenant_a",
			WorkspaceID:              "workspace_a",
			PolicyRevisionHash:       "sha256:policy",
			RoleIDs:                  []string{"developer"},
		}},
	}
	refresher := NewRefresher(store, &fakeRefreshResolver{ok: false}, RefreshConfig{
		BatchSize:     5,
		Window:        15 * time.Minute,
		SubjectLookup: alwaysActiveSubjectLookup{},
	}, WithRefreshNow(func() time.Time { return now }))

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := refresher.RefreshOnce(context.Background()); err != nil {
				t.Errorf("concurrent RefreshOnce() error = %v", err)
			}
		}()
	}
	wg.Wait()
	if store.listLimit != 5 {
		t.Fatalf("list limit = %d, want 5", store.listLimit)
	}
}

func TestLoadBootstrapMode(t *testing.T) {
	t.Parallel()
	if got, err := LoadBootstrapMode(nil); err != nil || got != BootstrapModeGenerated {
		t.Fatalf("LoadBootstrapMode(nil) = %q, %v; want generated, nil", got, err)
	}
	if got, err := LoadBootstrapMode(func(string) string { return "sso-only" }); err != nil || got != BootstrapModeSSOOnly {
		t.Fatalf("LoadBootstrapMode(sso-only) = %q, %v", got, err)
	}
	if _, err := LoadBootstrapMode(func(string) string { return "invalid" }); err == nil {
		t.Fatal("LoadBootstrapMode(invalid) = nil, want error")
	}
}

type fakeSessionRefreshStore struct {
	mu        sync.Mutex
	stale     []StaleSession
	listLimit int
	revoked   []string
	updated   []SessionAuthProofUpdate
}

func (s *fakeSessionRefreshStore) ListStaleSessions(_ context.Context, _ time.Time, limit int) ([]StaleSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listLimit = limit
	return append([]StaleSession(nil), s.stale...), nil
}

func (s *fakeSessionRefreshStore) RevokeSession(_ context.Context, sessionHash string, _ time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revoked = append(s.revoked, sessionHash)
	return nil
}

func (s *fakeSessionRefreshStore) UpdateSessionAuthProof(_ context.Context, update SessionAuthProofUpdate) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.updated = append(s.updated, update)
	return nil
}

type fakeRefreshResolver struct {
	mu         sync.Mutex
	calls      int
	lastQuery  GrantQuery
	ok         bool
	resolution GrantResolution
	err        error
}

func (r *fakeRefreshResolver) ResolveGroupGrants(_ context.Context, query GrantQuery) (GrantResolution, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	r.lastQuery = query
	if r.err != nil {
		return GrantResolution{}, false, r.err
	}
	return r.resolution, r.ok, nil
}

type alwaysActiveSubjectLookup struct{}

func (alwaysActiveSubjectLookup) ExternalSubjectActive(_ context.Context, _, _ string) (bool, error) {
	return true, nil
}

type fixedSubjectLookup struct {
	active bool
	err    error
}

func (l fixedSubjectLookup) ExternalSubjectActive(_ context.Context, _, _ string) (bool, error) {
	return l.active, l.err
}
