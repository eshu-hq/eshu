// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"strings"
	"testing"
)

func TestIncidentContextFactKinds(t *testing.T) {
	t.Parallel()

	got := IncidentContextFactKinds()
	want := []string{
		IncidentRecordFactKind,
		IncidentAlertFactKind,
		IncidentLifecycleEventFactKind,
		ChangeRecordFactKind,
	}
	if len(got) != len(want) {
		t.Fatalf("IncidentContextFactKinds len = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("IncidentContextFactKinds[%d] = %q, want %q", i, got[i], want[i])
		}
	}
	got[0] = "mutated"
	if IncidentContextFactKinds()[0] != IncidentRecordFactKind {
		t.Fatal("IncidentContextFactKinds returned mutable backing slice")
	}
}

func TestIncidentContextSchemaVersion(t *testing.T) {
	t.Parallel()

	for _, kind := range IncidentContextFactKinds() {
		version, ok := IncidentContextSchemaVersion(kind)
		if !ok {
			t.Fatalf("IncidentContextSchemaVersion(%q) ok = false", kind)
		}
		if version != IncidentContextSchemaVersionV1 {
			t.Fatalf("IncidentContextSchemaVersion(%q) = %q, want %q", kind, version, IncidentContextSchemaVersionV1)
		}
	}
	if version, ok := IncidentContextSchemaVersion("unknown"); ok || version != "" {
		t.Fatalf("unknown schema version = %q, %v; want empty, false", version, ok)
	}
}

func TestIncidentFamiliesPayloadSchemasUseCanonicalPrefix(t *testing.T) {
	t.Parallel()
	const wantPrefix = "github.com/eshu-hq/eshu-sdk/factschema/schema/"
	for _, k := range IncidentContextFamilyDeclaration.Kinds {
		if !strings.HasPrefix(k.PayloadSchema, wantPrefix) {
			t.Errorf("%s PayloadSchema = %q, want prefix %q", k.Kind, k.PayloadSchema, wantPrefix)
		}
	}
	for _, k := range IncidentRoutingFamilyDeclaration.Kinds {
		if !strings.HasPrefix(k.PayloadSchema, wantPrefix) {
			t.Errorf("%s PayloadSchema = %q, want prefix %q", k.Kind, k.PayloadSchema, wantPrefix)
		}
	}
}
