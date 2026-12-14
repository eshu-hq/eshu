// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
)

// TestContentProbeShapeGrantsCoversDeadCodeIntentColumns pins that the
// shared_projection_intents content-probe grant includes completed_at and
// repository_id in sorted order so dead-code incoming-edge queries do not
// hit SQLSTATE 42501 on least-privilege content-reader roles.
func TestContentProbeShapeGrantsCoversDeadCodeIntentColumns(t *testing.T) {
	t.Parallel()
	var cols []string
	for _, g := range mutation.ContentProbeShapeGrants() {
		if g.Schema == "public" && g.Table == "shared_projection_intents" {
			cols = g.Columns
			break
		}
	}
	if len(cols) == 0 {
		t.Fatal("missing public.shared_projection_intents row in ContentProbeShapeGrants")
	}
	if !slices.IsSorted(cols) {
		t.Fatalf("shared_projection_intents columns not sorted: %v", cols)
	}
	for _, want := range []string{"completed_at", "repository_id"} {
		if !slices.Contains(cols, want) {
			t.Errorf("shared_projection_intents missing %q (have %v)", want, cols)
		}
	}
}
