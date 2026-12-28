// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package shape

import (
	"reflect"
	"testing"
)

func TestMaterializeExcludesCrossplaneFixtureAndPatchEntitiesButKeepsFiles(t *testing.T) {
	t.Parallel()

	mat, err := Materialize(Input{
		RepoID:       "repo-platform",
		SourceSystem: "git",
		Files: []File{
			{
				Path:     "apis/database/xrd.yaml",
				Body:     "apiVersion: apiextensions.crossplane.io/v1\nkind: CompositeResourceDefinition\n",
				Language: "yaml",
				EntityBuckets: map[string][]Entity{
					"crossplane_xrds": {{Name: "prod-xrd", LineNumber: 1}},
				},
			},
			{
				Path:     "apis/testdata/xrd.yaml",
				Body:     "apiVersion: apiextensions.crossplane.io/v1\nkind: CompositeResourceDefinition\n",
				Language: "yaml",
				EntityBuckets: map[string][]Entity{
					"crossplane_xrds": {{Name: "fixture-xrd", LineNumber: 1}},
					"k8s_resources":   {{Name: "fixture-k8s", LineNumber: 1}},
				},
			},
			{
				Path:     "overlays/prod/rds-patch.yaml",
				Body:     "apiVersion: apiextensions.crossplane.io/v1\nkind: Composition\n",
				Language: "yaml",
				EntityBuckets: map[string][]Entity{
					"crossplane_compositions": {{Name: "patch-comp", LineNumber: 1}},
				},
			},
			{
				Path:     "compositions/rds/composition.yaml",
				Body:     "apiVersion: apiextensions.crossplane.io/v1\nkind: Composition\n",
				Language: "yaml",
				EntityBuckets: map[string][]Entity{
					"crossplane_compositions": {{Name: "prod-comp", LineNumber: 1}},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("Materialize() error = %v", err)
	}
	if len(mat.Records) != 4 {
		t.Fatalf("len(mat.Records) = %d, want 4 (File content records stay intact)", len(mat.Records))
	}
	gotEntities := make([]string, 0, len(mat.Entities))
	for _, entity := range mat.Entities {
		gotEntities = append(gotEntities, entity.EntityType+":"+entity.EntityName)
	}
	wantEntities := []string{
		"CrossplaneXRD:prod-xrd",
		"K8sResource:fixture-k8s",
		"CrossplaneComposition:prod-comp",
	}
	if !reflect.DeepEqual(gotEntities, wantEntities) {
		t.Fatalf("Materialize() entities = %v, want %v", gotEntities, wantEntities)
	}
}
