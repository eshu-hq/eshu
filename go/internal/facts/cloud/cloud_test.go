// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

func TestCanonicalCloudFactKindRegistryMatchesFactSchema(t *testing.T) {
	t.Parallel()

	kinds := cloud.FactKinds()
	want := []struct {
		local  string
		schema string
	}{
		{cloud.ResourceFactKind, factschema.FactKindCloudResource},
		{cloud.RelationshipFactKind, factschema.FactKindCloudRelationship},
		{cloud.DNSRecordFactKind, factschema.FactKindCloudDNSRecord},
		{cloud.TagObservationFactKind, factschema.FactKindCloudTagObservation},
		{cloud.WarningFactKind, factschema.FactKindCloudWarning},
	}

	if len(kinds) != len(want) {
		t.Fatalf("len(cloud.FactKinds()) = %d, want %d", len(kinds), len(want))
	}

	for i, tc := range want {
		if kinds[i] != tc.local {
			t.Fatalf("cloud.FactKinds()[%d] = %q, want %q", i, kinds[i], tc.local)
		}
		if tc.local != tc.schema {
			t.Fatalf("cloud constant %q != factschema constant %q", tc.local, tc.schema)
		}
		version, ok := cloud.SchemaVersion(kinds[i])
		if !ok || version != cloud.CanonicalSchemaVersion {
			t.Fatalf("cloud.SchemaVersion(%q) = (%q, %v), want (%q, true)", kinds[i], version, ok, cloud.CanonicalSchemaVersion)
		}

		raw, ok := factschema.SchemaBytes(kinds[i])
		if !ok || len(raw) == 0 {
			t.Fatalf("factschema.SchemaBytes(%q) missing or empty", kinds[i])
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil || len(doc) == 0 {
			t.Fatalf("factschema.SchemaBytes(%q) invalid JSON: %v", kinds[i], err)
		}
	}

	kinds[0] = "mutated"
	if got := cloud.FactKinds()[0]; got != cloud.ResourceFactKind {
		t.Fatalf("cloud.FactKinds() returned mutable backing slice, got %q", got)
	}
}

func TestCanonicalCloudSchemaVersionUnknownKind(t *testing.T) {
	t.Parallel()

	if _, ok := cloud.SchemaVersion("cloud.unknown"); ok {
		t.Fatal("cloud.SchemaVersion(unknown) ok = true, want false")
	}
}

func TestCanonicalCloudFactKindsAreCoreAndRegistered(t *testing.T) {
	t.Parallel()

	core := facts.CoreFactKinds()
	for _, kind := range cloud.FactKinds() {
		if !slices.Contains(core, kind) {
			t.Fatalf("facts.CoreFactKinds() missing %q", kind)
		}
		if !facts.IsCoreFactKind(kind) {
			t.Fatalf("facts.IsCoreFactKind(%q) = false, want true", kind)
		}
		entry, ok := facts.FactKindRegistryEntryFor(kind)
		if !ok {
			t.Fatalf("facts.FactKindRegistryEntryFor(%q) ok = false, want true", kind)
		}
		wantSchema := "github.com/eshu-hq/eshu-sdk/factschema/schema/" + kind + ".v1.schema.json"
		if entry.PayloadSchema != wantSchema {
			t.Fatalf("entry.PayloadSchema for %q = %q, want %q", kind, entry.PayloadSchema, wantSchema)
		}
		if entry.SchemaVersion != cloud.CanonicalSchemaVersion {
			t.Fatalf("entry.SchemaVersion for %q = %q, want %q", kind, entry.SchemaVersion, cloud.CanonicalSchemaVersion)
		}
	}
}
