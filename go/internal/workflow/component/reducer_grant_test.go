// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package component

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/reducer"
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

// TestComponentReasonsAliasContractReasons pins that the registry's reason
// vocabulary is the Layer 0 contract's, so reducer and producer decisions
// compare equal across the package boundary.
func TestComponentReasonsAliasContractReasons(t *testing.T) {
	t.Parallel()

	// Passing the component constants where the contract type is required
	// compiles only while the two vocabularies are the same type.
	asContract := func(r reducercontract.GrantReason) reducercontract.GrantReason { return r }
	if asContract(GrantReasonDomainMismatch) != reducercontract.GrantReasonDomainMismatch {
		t.Fatalf("GrantReasonDomainMismatch = %q, want contract value", GrantReasonDomainMismatch)
	}
	grant := liveReducerGrant()
	now := time.Now()
	if got := ClassifyReducerSurface([]ReducerGrant{grant}, queryFor(grant), now); got != GrantReasonGranted {
		t.Fatalf("ClassifyReducerSurface() = %q, want granted", got)
	}
	other := queryFor(grant)
	other.Domain = "other_domain"
	if got := ClassifyReducerSurface([]ReducerGrant{grant}, other, now); got != GrantReasonDomainMismatch {
		t.Fatalf("ClassifyReducerSurface() = %q, want domain_mismatch", got)
	}
	if !AuthorizesReducerSurface([]ReducerGrant{grant}, queryFor(grant), now) {
		t.Fatal("AuthorizesReducerSurface() = false, want true")
	}
	if NormalizeGrantVersion("0.1.0") != reducercontract.NormalizeGrantVersion("0.1.0") ||
		normalizeSemver(" 0.1.0 ") != reducercontract.NormalizeGrantVersion(" 0.1.0 ") {
		t.Fatal("component and contract version normalization diverged")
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
