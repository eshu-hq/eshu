// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"strings"
	"testing"
)

func TestOCIRegistryFactKindRegistry(t *testing.T) {
	t.Parallel()

	wantKinds := []string{
		OCIRegistryRepositoryFactKind,
		OCIImageTagObservationFactKind,
		OCIImageManifestFactKind,
		OCIImageIndexFactKind,
		OCIImageDescriptorFactKind,
		OCIImageReferrerFactKind,
		OCIRegistryWarningFactKind,
	}

	gotKinds := OCIRegistryFactKinds()
	if len(gotKinds) != len(wantKinds) {
		t.Fatalf("OCIRegistryFactKinds() len = %d, want %d: %#v", len(gotKinds), len(wantKinds), gotKinds)
	}
	for i, want := range wantKinds {
		if gotKinds[i] != want {
			t.Fatalf("OCIRegistryFactKinds()[%d] = %q, want %q", i, gotKinds[i], want)
		}
		version, ok := OCIRegistrySchemaVersion(want)
		if !ok {
			t.Fatalf("OCIRegistrySchemaVersion(%q) ok = false, want true", want)
		}
		if version != "1.0.0" {
			t.Fatalf("OCIRegistrySchemaVersion(%q) = %q, want 1.0.0", want, version)
		}
	}

	gotKinds[0] = "mutated"
	freshKinds := OCIRegistryFactKinds()
	if freshKinds[0] != OCIRegistryRepositoryFactKind {
		t.Fatalf("OCIRegistryFactKinds() returned mutable backing slice: %#v", freshKinds)
	}
}

func TestSupplyChainFamiliesPayloadSchemasUseCanonicalPrefix(t *testing.T) {
	t.Parallel()
	const wantPrefix = "github.com/eshu-hq/eshu-sdk/factschema/schema/"
	checked := 0
	check := func(kind, schema string) {
		if schema == "" {
			return
		}
		checked++
		if !strings.HasPrefix(schema, wantPrefix) {
			t.Errorf("%s PayloadSchema = %q, want prefix %q", kind, schema, wantPrefix)
		}
	}
	for _, k := range OCIRegistryFamilyDeclaration.Kinds {
		check(k.Kind, k.PayloadSchema)
	}
	for _, k := range PackageRegistryFamilyDeclaration.Kinds {
		check(k.Kind, k.PayloadSchema)
	}
	for _, k := range SBOMAttestationFamilyDeclaration.Kinds {
		check(k.Kind, k.PayloadSchema)
	}
	for _, k := range VulnerabilityIntelligenceFamilyDeclaration.Kinds {
		check(k.Kind, k.PayloadSchema)
	}
	for _, k := range VulnerabilitySuppressionFamilyDeclaration.Kinds {
		check(k.Kind, k.PayloadSchema)
	}
	if checked == 0 {
		t.Fatal("expected at least one declared PayloadSchema across supply chain families")
	}
}
