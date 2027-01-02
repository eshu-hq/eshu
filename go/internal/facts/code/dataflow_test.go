// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package code_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/code"
)

func TestCodeDataflowFactKindRegistryMatchesFactSchema(t *testing.T) {
	t.Parallel()

	kinds := code.DataflowFactKinds()
	want := []string{
		code.DataflowScannedFactKind,
		code.DataflowFunctionFactKind,
		code.TaintEvidenceFactKind,
		code.InterprocEvidenceFactKind,
		code.FunctionSummaryFactKind,
		code.FunctionSourceFactKind,
	}
	if len(kinds) != len(want) {
		t.Fatalf("len(code.DataflowFactKinds()) = %d, want %d", len(kinds), len(want))
	}

	core := facts.CoreFactKinds()
	for i, kind := range want {
		if kinds[i] != kind {
			t.Fatalf("code.DataflowFactKinds()[%d] = %q, want %q", i, kinds[i], kind)
		}
		version, ok := code.DataflowSchemaVersion(kind)
		if !ok || version != code.DataflowSchemaVersionV1 {
			t.Fatalf("code.DataflowSchemaVersion(%q) = (%q, %v), want (%q, true)", kind, version, ok, code.DataflowSchemaVersionV1)
		}
		if !slices.Contains(core, kind) || !facts.IsCoreFactKind(kind) {
			t.Fatalf("code dataflow kind %q is not registered as core", kind)
		}
		entry, ok := facts.FactKindRegistryEntryFor(kind)
		if !ok {
			t.Fatalf("facts.FactKindRegistryEntryFor(%q) ok = false, want true", kind)
		}
		wantSchema := "github.com/eshu-hq/eshu-sdk/factschema/schema/" + kind + ".v1.schema.json"
		if entry.PayloadSchema != wantSchema {
			t.Fatalf("entry.PayloadSchema for %q = %q, want %q", kind, entry.PayloadSchema, wantSchema)
		}
		raw, ok := factschema.SchemaBytes(kind)
		if !ok || len(raw) == 0 {
			t.Fatalf("factschema.SchemaBytes(%q) missing or empty", kind)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil || len(doc) == 0 {
			t.Fatalf("factschema.SchemaBytes(%q) invalid JSON: %v", kind, err)
		}
	}

	kinds[0] = "mutated"
	if got := code.DataflowFactKinds()[0]; got != code.DataflowScannedFactKind {
		t.Fatalf("code.DataflowFactKinds() returned mutable backing slice, got %q", got)
	}
	if _, ok := code.DataflowSchemaVersion("code_unknown"); ok {
		t.Fatal("code.DataflowSchemaVersion(unknown) ok = true, want false")
	}
}
