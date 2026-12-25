// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph_test

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/graph"
)

// TestInfraSearchKeyLabelsPinCanonicalTaxonomy keeps the schema's search-key
// label set aligned with the canonical 27 infrastructure node labels.
func TestInfraSearchKeyLabelsPinCanonicalTaxonomy(t *testing.T) {
	t.Parallel()

	got := graph.InfraSearchKeyLabels()
	want := []string{
		"ArgoCDApplication",
		"ArgoCDApplicationSet",
		"CloudFormationResource",
		"CloudResource",
		"CrossplaneComposition",
		"CrossplaneXRD",
		"HelmChart",
		"HelmValues",
		"K8sResource",
		"KustomizeOverlay",
		"TerraformBackend",
		"TerraformBlock",
		"TerraformCheck",
		"TerraformDataSource",
		"TerraformImport",
		"TerraformLocal",
		"TerraformLockProvider",
		"TerraformModule",
		"TerraformMovedBlock",
		"TerraformOutput",
		"TerraformProvider",
		"TerraformRemovedBlock",
		"TerraformResource",
		"TerraformStateResource",
		"TerraformVariable",
		"TerragruntConfig",
		"TerragruntDependency",
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("graph.InfraSearchKeyLabels() = %v, want %v", got, want)
	}
}
