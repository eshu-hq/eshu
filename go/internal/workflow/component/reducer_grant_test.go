// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package component

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func liveReducerGrant() ReducerGrant {
	return ReducerGrant{
		ProducerID: "dev.example.reducer.pick",
		Version:    "0.1.0",
		Surface:    ReducerSurfaceLabel,
		Name:       "Workload",
		Domain:     "example_domain",
		Scope:      "repository",
		ExpiresAt:  time.Now().Add(time.Hour).UTC(),
	}
}

func queryFor(g ReducerGrant) ReducerSurfaceQuery {
	return ReducerSurfaceQuery{
		ProducerID: g.ProducerID,
		Version:    g.Version,
		Surface:    g.Surface,
		Name:       g.Name,
		Domain:     g.Domain,
		Scope:      g.Scope,
	}
}

func TestClassifyReducerSurfaceGrantsALiveMatchingGrant(t *testing.T) {
	t.Parallel()

	grant := liveReducerGrant()
	now := time.Now()
	if got := ClassifyReducerSurface([]ReducerGrant{grant}, queryFor(grant), now); got != GrantReasonGranted {
		t.Fatalf("ClassifyReducerSurface() = %q, want granted", got)
	}
	if !AuthorizesReducerSurface([]ReducerGrant{grant}, queryFor(grant), now) {
		t.Fatal("AuthorizesReducerSurface() = false, want true")
	}
}

func TestClassifyReducerSurfaceVersionSpellingsShareIdentity(t *testing.T) {
	t.Parallel()

	grant := liveReducerGrant()
	grant.Version = "v0.1.0"
	query := queryFor(grant)
	query.Version = "0.1.0"
	if got := ClassifyReducerSurface([]ReducerGrant{grant}, query, time.Now()); got != GrantReasonGranted {
		t.Fatalf("v-prefixed grant vs bare query = %q, want granted", got)
	}
}

// TestClassifyReducerSurfaceDeniesEveryMismatch proves each grant field is
// load-bearing: one deviation from a live matching grant denies with a single
// closed reason, and nothing grants by default.
func TestClassifyReducerSurfaceDeniesEveryMismatch(t *testing.T) {
	t.Parallel()

	now := time.Now()
	cases := []struct {
		name   string
		grant  func(*ReducerGrant)
		query  func(*ReducerSurfaceQuery)
		reason GrantReason
	}{
		{name: "no grants at all", grant: func(g *ReducerGrant) { g.Name = "Other" }, reason: GrantReasonNoMatchingGrant},
		{name: "different producer", grant: func(g *ReducerGrant) { g.ProducerID = "dev.example.other" }, reason: GrantReasonNoMatchingGrant},
		{name: "different version", grant: func(g *ReducerGrant) { g.Version = "0.2.0" }, reason: GrantReasonNoMatchingGrant},
		{name: "different surface", grant: func(g *ReducerGrant) { g.Surface = ReducerSurfaceEdgeType }, reason: GrantReasonNoMatchingGrant},
		{name: "revoked", grant: func(g *ReducerGrant) { g.Revoked = true }, reason: GrantReasonRevoked},
		{name: "expired", grant: func(g *ReducerGrant) { g.ExpiresAt = now.Add(-time.Second) }, reason: GrantReasonExpired},
		{name: "zero expiry", grant: func(g *ReducerGrant) { g.ExpiresAt = time.Time{} }, reason: GrantReasonExpired},
		{name: "expires exactly now", grant: func(g *ReducerGrant) { g.ExpiresAt = now }, reason: GrantReasonExpired},
		{name: "wrong domain", grant: func(g *ReducerGrant) { g.Domain = "other_domain" }, reason: GrantReasonDomainMismatch},
		{name: "wrong scope", grant: func(g *ReducerGrant) { g.Scope = "account" }, reason: GrantReasonScopeMismatch},
		{name: "empty scope never matches", grant: func(g *ReducerGrant) { g.Scope = "" }, query: func(q *ReducerSurfaceQuery) { q.Scope = "" }, reason: GrantReasonScopeMismatch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			grant := liveReducerGrant()
			query := queryFor(grant)
			tc.grant(&grant)
			if tc.query != nil {
				tc.query(&query)
			}
			got := ClassifyReducerSurface([]ReducerGrant{grant}, query, now)
			if got != tc.reason {
				t.Fatalf("ClassifyReducerSurface() = %q, want %q", got, tc.reason)
			}
			if AuthorizesReducerSurface([]ReducerGrant{grant}, query, now) {
				t.Fatal("AuthorizesReducerSurface() = true, want false")
			}
		})
	}
	if got := ClassifyReducerSurface(nil, queryFor(liveReducerGrant()), now); got != GrantReasonNoMatchingGrant {
		t.Fatalf("nil grants = %q, want no_matching_grant", got)
	}
}

// TestClassifyReducerSurfaceAnyDomainScopeIgnoresDomainAndScopeOnly proves the
// install-time query ignores domain and scope but keeps every other gate: a
// revoked or expired grant still denies, and a live one for another domain
// satisfies it.
func TestClassifyReducerSurfaceAnyDomainScopeIgnoresDomainAndScopeOnly(t *testing.T) {
	t.Parallel()

	now := time.Now()
	grant := liveReducerGrant()
	grant.Domain = "some_other_domain"
	grant.Scope = "account"
	query := queryFor(liveReducerGrant())
	query.AnyDomainScope = true
	if got := ClassifyReducerSurface([]ReducerGrant{grant}, query, now); got != GrantReasonGranted {
		t.Fatalf("live grant for another domain/scope = %q, want granted", got)
	}
	grant.Revoked = true
	if got := ClassifyReducerSurface([]ReducerGrant{grant}, query, now); got != GrantReasonRevoked {
		t.Fatalf("revoked grant = %q, want revoked", got)
	}
	grant.Revoked = false
	grant.ExpiresAt = now.Add(-time.Minute)
	if got := ClassifyReducerSurface([]ReducerGrant{grant}, query, now); got != GrantReasonExpired {
		t.Fatalf("expired grant = %q, want expired", got)
	}
	grant.ExpiresAt = now.Add(time.Hour)
	grant.Name = "Other"
	if got := ClassifyReducerSurface([]ReducerGrant{grant}, query, now); got != GrantReasonNoMatchingGrant {
		t.Fatalf("grant for another name = %q, want no_matching_grant", got)
	}
}

func TestClassifyReducerSurfaceAnyLiveGrantWinsOverRevokedTwin(t *testing.T) {
	t.Parallel()

	live := liveReducerGrant()
	revoked := liveReducerGrant()
	revoked.Revoked = true
	if got := ClassifyReducerSurface([]ReducerGrant{revoked, live}, queryFor(live), time.Now()); got != GrantReasonGranted {
		t.Fatalf("revoked twin beside a live grant = %q, want granted", got)
	}
}

func TestRegistryRecordsAndRevokesReducerGrants(t *testing.T) {
	t.Parallel()

	registry := NewRegistry(t.TempDir())
	grant := liveReducerGrant()
	if err := registry.RecordReducerGrant(grant); err != nil {
		t.Fatalf("RecordReducerGrant() error = %v", err)
	}
	grants, err := registry.ReducerGrants()
	if err != nil || len(grants) != 1 {
		t.Fatalf("ReducerGrants() = %v, %v, want one grant", grants, err)
	}

	// Re-issuing under the other version spelling replaces, never twins.
	reissued := grant
	reissued.Version = "v0.1.0"
	reissued.ExpiresAt = grant.ExpiresAt.Add(time.Hour)
	if err := registry.RecordReducerGrant(reissued); err != nil {
		t.Fatalf("RecordReducerGrant(reissue) error = %v", err)
	}
	grants, _ = registry.ReducerGrants()
	if len(grants) != 1 {
		t.Fatalf("grants after reissue = %d, want 1", len(grants))
	}

	if err := registry.RevokeReducerGrant(grant.ProducerID, "0.1.0", grant.Surface, grant.Name, grant.Domain, grant.Scope); err != nil {
		t.Fatalf("RevokeReducerGrant() error = %v", err)
	}
	grants, _ = registry.ReducerGrants()
	if len(grants) != 1 || !grants[0].Revoked {
		t.Fatalf("grants after revoke = %+v, want one revoked", grants)
	}
	if AuthorizesReducerSurface(grants, queryFor(grant), time.Now()) {
		t.Fatal("revoked grant still authorizes")
	}

	err = registry.RevokeReducerGrant("dev.example.nobody", "0.1.0", grant.Surface, grant.Name, grant.Domain, grant.Scope)
	var coded *Error
	if !errors.As(err, &coded) || coded.Code != ErrorCodeGrantNotFound {
		t.Fatalf("RevokeReducerGrant(unknown) error = %v, want grant_not_found", err)
	}
}

func TestRecordReducerGrantRejectsMalformedGrants(t *testing.T) {
	t.Parallel()

	for name, mutate := range map[string]func(*ReducerGrant){
		"blank producer": func(g *ReducerGrant) { g.ProducerID = " " },
		"blank version":  func(g *ReducerGrant) { g.Version = "" },
		"unknown surface": func(g *ReducerGrant) {
			g.Surface = "table"
		},
		"blank name":   func(g *ReducerGrant) { g.Name = "" },
		"blank domain": func(g *ReducerGrant) { g.Domain = "" },
		"blank scope":  func(g *ReducerGrant) { g.Scope = "" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			grant := liveReducerGrant()
			mutate(&grant)
			err := NewRegistry(t.TempDir()).RecordReducerGrant(grant)
			var coded *Error
			if !errors.As(err, &coded) || coded.Code != ErrorCodeInvalidInput {
				t.Fatalf("RecordReducerGrant() error = %v, want invalid_input", err)
			}
		})
	}
}

// TestReducerGrantsFailClosedOnUnreadableStore proves the store contract: a
// missing registry file means zero grants, a corrupt one is an error the caller
// must treat as a denial of everything, and a registry written before reducer
// grants existed still loads.
func TestReducerGrantsFailClosedOnUnreadableStore(t *testing.T) {
	t.Parallel()

	missing := NewRegistry(t.TempDir())
	grants, err := missing.ReducerGrants()
	if err != nil || len(grants) != 0 {
		t.Fatalf("missing store ReducerGrants() = %v, %v, want none and no error", grants, err)
	}

	corrupt := t.TempDir()
	if err := os.WriteFile(filepath.Join(corrupt, registryFileName), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewRegistry(corrupt).ReducerGrants(); err == nil {
		t.Fatal("corrupt store ReducerGrants() error = nil, want corrupted_registry_state")
	}

	legacy := t.TempDir()
	if err := os.WriteFile(filepath.Join(legacy, registryFileName), []byte(`{"components":[],"grants":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	grants, err = NewRegistry(legacy).ReducerGrants()
	if err != nil || len(grants) != 0 {
		t.Fatalf("legacy store ReducerGrants() = %v, %v, want none and no error", grants, err)
	}

	if _, err := NewRegistry("").ReducerGrants(); err == nil {
		t.Fatal("blank home ReducerGrants() error = nil, want invalid_input")
	}
}
