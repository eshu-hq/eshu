// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
)

// TestExtractTerraformStateRowsLeavesExternalConfigMatchFieldsEmpty pins the
// extraction-purity contract on TerraformStateResourceRow's external-module
// config-match fields: ExtractTerraformStateRows has no database access, so
// ConfigMatchTargetKind, ConfigMatchTargetUID, and
// ConfigMatchResolutionMethod stay empty until the graph writer's enrichment
// pass (ResolveTerraformStateConfigMatchAmbiguity) fills them in.
func TestExtractTerraformStateRowsLeavesExternalConfigMatchFieldsEmpty(t *testing.T) {
	t.Parallel()

	mat := &canonical.CanonicalMaterialization{ScopeID: "synthetic-tfstate-scope", GenerationID: "gen-1"}
	envelopes := []facts.Envelope{
		{
			FactID:   "fact-snapshot",
			ScopeID:  mat.ScopeID,
			FactKind: cloud.TerraformStateSnapshotFactKind,
			Payload: map[string]any{
				"lineage":      "lin-1",
				"serial":       int64(3),
				"backend_kind": "s3",
				"locator_hash": "hash-1",
			},
		},
		{
			FactID:        "fact-resource",
			ScopeID:       mat.ScopeID,
			FactKind:      cloud.TerraformStateResourceFactKind,
			StableFactKey: "tfstate:resource:module.db.aws_rds_cluster_instance.this",
			Payload: map[string]any{
				"address":       "module.db.aws_rds_cluster_instance.this[0]",
				"mode":          "managed",
				"resource_type": "aws_rds_cluster_instance",
				"name":          "this",
				"module":        "module.db",
				"provider":      `provider["registry.terraform.io/hashicorp/aws"]`,
			},
		},
	}

	if quarantined := canonical.ExtractTerraformStateRows(mat, envelopes); len(quarantined) != 0 {
		t.Fatalf("unexpected quarantined facts: %+v", quarantined)
	}
	if len(mat.TerraformStateResources) != 1 {
		t.Fatalf("got %d resources, want 1", len(mat.TerraformStateResources))
	}
	got := mat.TerraformStateResources[0]
	if got.Address != "module.db.aws_rds_cluster_instance.this[0]" || got.ModuleAddress != "module.db" {
		t.Fatalf("extracted row identity = %+v, want module.db address preserved", got)
	}
	if got.ConfigMatchTargetKind != "" || got.ConfigMatchTargetUID != "" || got.ConfigMatchResolutionMethod != "" {
		t.Fatalf("extracted row unexpectedly pre-populated external config-match fields: %+v", got)
	}
	if got.ConfigMatchAmbiguous || got.ConfigMatchNoCandidate {
		t.Fatalf("extracted row unexpectedly flagged config-match failure: %+v", got)
	}
}

// TestTerraformStateResourceRowExternalConfigMatchFieldsRoundTrip proves the
// enriched external-module fields survive verbatim on a row carried in a
// CanonicalMaterialization -- the shape the canonical statement builder reads
// when it chooses the TerraformModule versus TerraformResource MATCHES_STATE
// anchor. A same-repo row keeps all three fields empty.
func TestTerraformStateResourceRowExternalConfigMatchFieldsRoundTrip(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		row  canonical.TerraformStateResourceRow
	}{
		{
			name: "external module resource target",
			row: canonical.TerraformStateResourceRow{
				UID: "uid-ext-resource", Address: "module.db.aws_rds_cluster_instance.this[0]",
				OwningRepoID:                "repo-owning",
				ConfigMatchTargetKind:       "TerraformResource",
				ConfigMatchTargetUID:        "res-rds-this",
				ConfigMatchResolutionMethod: "external_module_resource",
			},
		},
		{
			name: "external module declaration target",
			row: canonical.TerraformStateResourceRow{
				UID: "uid-ext-module", Address: "module.db.aws_rds_cluster.this",
				OwningRepoID:                "repo-owning",
				ConfigMatchTargetKind:       "TerraformModule",
				ConfigMatchTargetUID:        "mod-db",
				ConfigMatchResolutionMethod: "external_module_declaration",
			},
		},
		{
			name: "same-repo match leaves external fields empty",
			row: canonical.TerraformStateResourceRow{
				UID: "uid-same-repo", Address: "aws_vpc.main", OwningRepoID: "repo-owning",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mat := canonical.CanonicalMaterialization{
				ScopeID: "scope-1", GenerationID: "gen-1",
				TerraformStateResources: []canonical.TerraformStateResourceRow{tc.row},
			}
			if mat.IsEmpty() {
				t.Fatal("materialization with a terraform state resource must not be empty")
			}
			got := mat.TerraformStateResources[0]
			if got.UID != tc.row.UID || got.Address != tc.row.Address ||
				got.OwningRepoID != tc.row.OwningRepoID ||
				got.ConfigMatchTargetKind != tc.row.ConfigMatchTargetKind ||
				got.ConfigMatchTargetUID != tc.row.ConfigMatchTargetUID ||
				got.ConfigMatchResolutionMethod != tc.row.ConfigMatchResolutionMethod {
				t.Fatalf("row round-trip = %+v, want %+v", got, tc.row)
			}
		})
	}
}
