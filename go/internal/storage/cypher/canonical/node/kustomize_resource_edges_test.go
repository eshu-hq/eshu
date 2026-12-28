// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package node

import (
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
)

func TestKustomizeResourceEdgePartsFiltersAndResolvesManifests(t *testing.T) {
	t.Parallel()

	mat := canonical.CanonicalMaterialization{
		GenerationID:    "gen-8",
		RepoPath:        "/repos/deploy",
		FirstGeneration: false,
		Entities: []canonical.EntityRow{
			{
				EntityID:     "ko-prod",
				Label:        "KustomizeOverlay",
				EntityName:   "prod",
				FilePath:     "/repos/deploy/overlays/prod/kustomization.yaml",
				RelativePath: "overlays/prod/kustomization.yaml",
				Metadata: map[string]any{
					"resources": []any{
						"deployment.yaml",
						"./service.yml",
						"../../base/common/configmap.yaml",
						"../../base",
						"https://example.com/remote.yaml",
						"git::https://github.com/org/repo//k8s/deploy.yaml",
						"github.com/org/repo/deploy.yaml?ref=v1",
						"../../../outside.yaml",
					},
					"resource_refs": []string{
						"deployment.yaml", // duplicate should be deduped
						"ingress.yaml",
					},
				},
			},
			{
				EntityID:     "ko-empty",
				Label:        "KustomizeOverlay",
				EntityName:   "empty",
				FilePath:     "/repos/deploy/overlays/empty/kustomization.yaml",
				RelativePath: "overlays/empty/kustomization.yaml",
			},
		},
	}

	parts := KustomizeResourceEdgeParts(mat)
	if len(parts) != 2 {
		t.Fatalf("len(parts) = %d, want 2 (1 retract + 1 merge)", len(parts))
	}
	if !parts[0].IsRetract || !parts[0].Drain {
		t.Fatalf("first part must be Drain-marked retract: %+v", parts[0])
	}
	wantUIDs := []string{"ko-empty", "ko-prod"}
	if got := parts[0].Parameters["source_uids"].([]string); !slices.Equal(got, wantUIDs) {
		t.Fatalf("retract source_uids = %v, want %v", got, wantUIDs)
	}
	if strings.Contains(parts[1].Cypher, "MERGE (") && !strings.Contains(parts[1].Cypher, "MERGE (o)-[r:MANAGES]->(k)") {
		t.Fatalf("unexpected non-relationship MERGE in Cypher: %s", parts[1].Cypher)
	}

	rows := mergeRows(t, parts, "MERGE (o)-[r:MANAGES]->(k)")
	var gotPaths []string
	for _, r := range rows {
		gotPaths = append(gotPaths, r["source_uid"].(string)+":"+r["target_file_path"].(string)+":"+r["resource_ref"].(string))
	}
	wantPaths := []string{
		"ko-prod:/repos/deploy/base/common/configmap.yaml:../../base/common/configmap.yaml",
		"ko-prod:/repos/deploy/overlays/prod/deployment.yaml:deployment.yaml",
		"ko-prod:/repos/deploy/overlays/prod/ingress.yaml:ingress.yaml",
		"ko-prod:/repos/deploy/overlays/prod/service.yml:./service.yml",
	}
	if !slices.Equal(gotPaths, wantPaths) {
		t.Fatalf("MANAGES rows = %v, want %v", gotPaths, wantPaths)
	}
}

func TestKustomizeResourceEdgePartsFirstGenerationAndEmpty(t *testing.T) {
	t.Parallel()

	if parts := KustomizeResourceEdgeParts(canonical.CanonicalMaterialization{}); parts != nil {
		t.Fatalf("parts = %v, want nil", parts)
	}

	mat := canonical.CanonicalMaterialization{
		GenerationID:    "gen-1",
		RepoPath:        "/repos/deploy",
		FirstGeneration: true,
		Entities: []canonical.EntityRow{
			{
				EntityID:     "ko-1",
				Label:        "KustomizeOverlay",
				FilePath:     "/repos/deploy/kustomization.yaml",
				RelativePath: "kustomization.yaml",
				Metadata:     map[string]any{"resources": "deploy.yaml"},
			},
		},
	}
	parts := KustomizeResourceEdgeParts(mat)
	if len(parts) != 1 || parts[0].IsRetract {
		t.Fatalf("expected 1 upsert part and 0 retracts on FirstGeneration, got %+v", parts)
	}
	rows := mergeRows(t, parts, "MANAGES")
	if len(rows) != 1 || rows[0]["target_file_path"] != "/repos/deploy/deploy.yaml" {
		t.Fatalf("root overlay target_file_path = %#v, want /repos/deploy/deploy.yaml", rows)
	}
}
