// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts/contract"
)

// TestValidateFamilyMetadataReportsMissingFieldsInSortedOrder pins the Wave 2
// migration of validateFamilyMetadata from the hand-rolled sortedKeys helper
// to slices.Sorted(maps.Keys(...)): every blank required field must be
// reported, in ascending field-name order, so diagnostics are deterministic
// across runs.
func TestValidateFamilyMetadataReportsMissingFieldsInSortedOrder(t *testing.T) {
	t.Parallel()

	fam := &discoveredFamily{
		family: contract.Family{ID: "wave2family"},
		pos:    sourcePos{file: "families.go", line: 1},
	}
	var diags diagnostics
	(&validationContext{}).validateFamilyMetadata(fam, &diags)

	wantFields := []string{
		"AdmissionHook",
		"FactDir",
		"LifecycleOwner",
		"OwnerRepository",
		"ProjectionHook",
		"ReadSurface",
		"ReducerDomain",
		"SchemaVersion",
		"TruthProfile",
	}
	if len(diags) != len(wantFields)+1 {
		t.Fatalf("got %d diagnostics %q, want %d field diagnostics plus the no-kinds diagnostic", len(diags), diags, len(wantFields))
	}
	for i, field := range wantFields {
		if !strings.Contains(diags[i], "missing required metadata "+field) {
			t.Fatalf("diagnostics[%d] = %q, want missing-metadata diagnostic for field %q (full: %q)", i, diags[i], field, diags)
		}
	}
	if !strings.Contains(diags[len(diags)-1], "declares no kinds") {
		t.Fatalf("last diagnostic = %q, want the no-kinds diagnostic", diags[len(diags)-1])
	}
}
