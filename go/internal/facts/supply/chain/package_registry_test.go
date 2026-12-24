// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import "testing"

func TestPackageRegistryFactKindRegistry(t *testing.T) {
	t.Parallel()

	wantKinds := []string{
		PackageRegistryPackageFactKind,
		PackageRegistryPackageVersionFactKind,
		PackageRegistryPackageDependencyFactKind,
		PackageRegistryPackageArtifactFactKind,
		PackageRegistrySourceHintFactKind,
		PackageRegistryVulnerabilityHintFactKind,
		PackageRegistryRegistryEventFactKind,
		PackageRegistryRepositoryHostingFactKind,
		PackageRegistryWarningFactKind,
	}

	gotKinds := PackageRegistryFactKinds()
	if len(gotKinds) != len(wantKinds) {
		t.Fatalf("PackageRegistryFactKinds() len = %d, want %d: %#v", len(gotKinds), len(wantKinds), gotKinds)
	}
	for i, want := range wantKinds {
		if gotKinds[i] != want {
			t.Fatalf("PackageRegistryFactKinds()[%d] = %q, want %q", i, gotKinds[i], want)
		}
		version, ok := PackageRegistrySchemaVersion(want)
		if !ok {
			t.Fatalf("PackageRegistrySchemaVersion(%q) ok = false, want true", want)
		}
		if version != "1.0.0" {
			t.Fatalf("PackageRegistrySchemaVersion(%q) = %q, want 1.0.0", want, version)
		}
	}

	gotKinds[0] = "mutated"
	freshKinds := PackageRegistryFactKinds()
	if freshKinds[0] != PackageRegistryPackageFactKind {
		t.Fatalf("PackageRegistryFactKinds() returned mutable backing slice: %#v", freshKinds)
	}
}

// TestPackageRegistryUnconsumedKindsCiteRetiredDisclosureLedger pins the
// #13258 evidence rewrite: package_registry.repository_hosting stays
// unconsumed and cites the no-consumer search instead of the retired
// internal/mcp kind-disclosure ledger.
func TestPackageRegistryUnconsumedKindsCiteRetiredDisclosureLedger(t *testing.T) {
	t.Parallel()

	const wantEvidence = "no-consumer search over reducer, projector, query, and storage trees; kind-disclosure ledger retired with internal/mcp (#13258)"
	for _, kind := range PackageRegistryFamilyDeclaration.Kinds {
		if kind.Kind != PackageRegistryRepositoryHostingFactKind {
			continue
		}
		if kind.Disposition != "unconsumed" {
			t.Fatalf("%s Disposition = %q, want unconsumed", kind.Kind, kind.Disposition)
		}
		if kind.NoReducerEvidence != wantEvidence {
			t.Fatalf("%s NoReducerEvidence = %q, want %q", kind.Kind, kind.NoReducerEvidence, wantEvidence)
		}
		return
	}
	t.Fatalf("PackageRegistryFamilyDeclaration missing %q", PackageRegistryRepositoryHostingFactKind)
}
