// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
)

func TestExtractTerraformStateRowsPopulatesScopeLocatorHash(t *testing.T) {
	t.Parallel()

	versionedLocatorHash := "versioned-hash-abc"
	scopeHash := "263f6923df117b6f60059abdebfa505613e608613f234b5d3a7c79b12e1eeb2d"

	cases := []struct {
		name                 string
		scopeID              string
		wantScopeLocatorHash string
	}{
		{
			name:                 "canonical state_snapshot scope overrides versioned snapshot locator_hash",
			scopeID:              "state_snapshot:s3:" + scopeHash,
			wantScopeLocatorHash: scopeHash,
		},
		{
			name:                 "synthetic test scope falls back to snapshot locator_hash",
			scopeID:              "synthetic-tfstate-scope",
			wantScopeLocatorHash: versionedLocatorHash,
		},
		{
			name:                 "backend mismatch in state_snapshot scope falls back to snapshot locator_hash",
			scopeID:              "state_snapshot:gcs:" + scopeHash,
			wantScopeLocatorHash: versionedLocatorHash,
		},
		{
			name:                 "malformed multi-colon state_snapshot scope falls back to snapshot locator_hash",
			scopeID:              "state_snapshot:s3:region:extra",
			wantScopeLocatorHash: versionedLocatorHash,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			mat := &canonical.CanonicalMaterialization{
				ScopeID:      tc.scopeID,
				GenerationID: "gen-1",
			}
			envelopes := []facts.Envelope{
				{
					FactID:   "fact-snapshot",
					ScopeID:  tc.scopeID,
					FactKind: cloud.TerraformStateSnapshotFactKind,
					Payload: map[string]any{
						"lineage":      "lin-1",
						"serial":       int64(7),
						"backend_kind": "s3",
						"locator_hash": versionedLocatorHash,
					},
				},
				{
					FactID:        "fact-resource",
					ScopeID:       tc.scopeID,
					FactKind:      cloud.TerraformStateResourceFactKind,
					StableFactKey: "tfstate:resource:aws_s3_bucket.data",
					Payload: map[string]any{
						"address":       "aws_s3_bucket.data",
						"mode":          "managed",
						"resource_type": "aws_s3_bucket",
						"name":          "data",
						"provider":      `provider["registry.terraform.io/hashicorp/aws"]`,
					},
				},
			}

			quarantined := canonical.ExtractTerraformStateRows(mat, envelopes)
			if len(quarantined) != 0 {
				t.Fatalf("unexpected quarantined facts: %+v", quarantined)
			}
			if len(mat.TerraformStateResources) != 1 {
				t.Fatalf("got %d resources, want 1", len(mat.TerraformStateResources))
			}
			got := mat.TerraformStateResources[0]
			if got.LocatorHash != versionedLocatorHash {
				t.Fatalf("LocatorHash = %q, want %q", got.LocatorHash, versionedLocatorHash)
			}
			if got.ScopeLocatorHash != tc.wantScopeLocatorHash {
				t.Fatalf("ScopeLocatorHash = %q, want %q", got.ScopeLocatorHash, tc.wantScopeLocatorHash)
			}
			if got.OwningRepoID != "" || got.OwningBackendUID != "" ||
				got.OwnershipOutcome != canonical.TerraformStateOwnershipTransientFailure ||
				got.ConfigMatchAmbiguous || got.ConfigMatchNoCandidate {
				t.Fatalf("extracted row unexpectedly pre-populated enrichment fields: %+v", got)
			}
		})
	}
}
