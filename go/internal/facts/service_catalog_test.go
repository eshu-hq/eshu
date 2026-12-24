// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package facts

import "testing"

func TestServiceCatalogFactKindRegistry(t *testing.T) {
	t.Parallel()

	wantKinds := []string{
		ServiceCatalogEntityFactKind,
		ServiceCatalogOwnershipFactKind,
		ServiceCatalogRepositoryLinkFactKind,
		ServiceCatalogDependencyFactKind,
		ServiceCatalogAPILinkFactKind,
		ServiceCatalogOperationalLinkFactKind,
		ServiceCatalogScorecardDefinitionFactKind,
		ServiceCatalogScorecardResultFactKind,
		ServiceCatalogWarningFactKind,
	}
	gotKinds := ServiceCatalogFactKinds()
	if len(gotKinds) != len(wantKinds) {
		t.Fatalf("ServiceCatalogFactKinds() len = %d, want %d: %#v", len(gotKinds), len(wantKinds), gotKinds)
	}
	for i, want := range wantKinds {
		if gotKinds[i] != want {
			t.Fatalf("ServiceCatalogFactKinds()[%d] = %q, want %q", i, gotKinds[i], want)
		}
		version, ok := ServiceCatalogSchemaVersion(want)
		if !ok {
			t.Fatalf("ServiceCatalogSchemaVersion(%q) ok = false, want true", want)
		}
		if version != "1.0.0" {
			t.Fatalf("ServiceCatalogSchemaVersion(%q) = %q, want 1.0.0", want, version)
		}
	}

	gotKinds[0] = "mutated"
	freshKinds := ServiceCatalogFactKinds()
	if freshKinds[0] != ServiceCatalogEntityFactKind {
		t.Fatalf("ServiceCatalogFactKinds() returned mutable backing slice: %#v", freshKinds)
	}
}

// TestServiceCatalogUnconsumedKindsCiteRetiredDisclosureLedger pins the
// #13258 evidence rewrite for the five unconsumed service-catalog kinds:
// the correlation still decodes only entity, ownership, repository_link,
// and operational_link, and the evidence no longer cites the retired
// internal/mcp kind-disclosure ledger.
func TestServiceCatalogUnconsumedKindsCiteRetiredDisclosureLedger(t *testing.T) {
	t.Parallel()

	const wantEvidence = "no-consumer search over reducer, projector, query, and storage trees; kind-disclosure ledger retired with internal/mcp (#13258)"
	want := map[string]bool{
		ServiceCatalogAPILinkFactKind:             true,
		ServiceCatalogDependencyFactKind:          true,
		ServiceCatalogScorecardDefinitionFactKind: true,
		ServiceCatalogScorecardResultFactKind:     true,
		ServiceCatalogWarningFactKind:             true,
	}
	for _, kind := range ServiceCatalogFamilyDeclaration.Kinds {
		if !want[kind.Kind] {
			continue
		}
		delete(want, kind.Kind)
		if kind.Disposition != "unconsumed" {
			t.Errorf("%s Disposition = %q, want unconsumed", kind.Kind, kind.Disposition)
		}
		if kind.NoReducerEvidence != wantEvidence {
			t.Errorf("%s NoReducerEvidence = %q, want %q", kind.Kind, kind.NoReducerEvidence, wantEvidence)
		}
	}
	for missing := range want {
		t.Errorf("ServiceCatalogFamilyDeclaration missing %q", missing)
	}
}
