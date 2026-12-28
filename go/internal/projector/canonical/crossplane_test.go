// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/projector/decode"
)

func TestExtractEntitiesExcludesCrossplaneFixtureAndPatchPaths(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactID:   "f-1",
			FactKind: decode.FactKindParsedEntityObserved,
			Payload: map[string]any{
				"entity_type":   "CrossplaneXRD",
				"entity_name":   "prod-xrd",
				"relative_path": "apis/database/xrd.yaml",
				"repo_id":       "repo-1",
			},
		},
		{
			FactID:   "f-2",
			FactKind: decode.FactKindParsedEntityObserved,
			Payload: map[string]any{
				"entity_type":   "CrossplaneXRD",
				"entity_name":   "fixture-xrd",
				"relative_path": "apis/testdata/xrd.yaml",
				"repo_id":       "repo-1",
			},
		},
		{
			FactID:   "f-3",
			FactKind: decode.FactKindParsedEntityObserved,
			Payload: map[string]any{
				"entity_type":   "CrossplaneComposition",
				"entity_name":   "prod-comp",
				"relative_path": "attestations/composition.yaml",
				"repo_id":       "repo-1",
			},
		},
		{
			FactID:   "f-4",
			FactKind: decode.FactKindParsedEntityObserved,
			Payload: map[string]any{
				"entity_type":   "CrossplaneComposition",
				"entity_name":   "patch-comp",
				"relative_path": "overlays/prod/rds-patch.yaml",
				"repo_id":       "repo-1",
			},
		},
		{
			FactID:   "f-5",
			FactKind: decode.FactKindParsedEntityObserved,
			Payload: map[string]any{
				"entity_type":   "CrossplaneComposition",
				"entity_name":   "example-comp",
				"relative_path": "examples/rds/composition.yaml",
				"repo_id":       "repo-1",
			},
		},
		{
			// Generic K8sResource nodes must NOT be dropped by canonical builder.
			FactID:   "f-6",
			FactKind: decode.FactKindParsedEntityObserved,
			Payload: map[string]any{
				"entity_id":     "k8s:fixture-deploy",
				"entity_type":   "K8sResource",
				"entity_name":   "fixture-deploy",
				"relative_path": "testdata/deploy.yaml",
				"repo_id":       "repo-1",
			},
		},
	}

	rows := ExtractEntityRows(envelopes, "repo-1", "/repo-1")
	gotNames := make([]string, 0, len(rows))
	for _, row := range rows {
		gotNames = append(gotNames, row.Label+":"+row.EntityName)
	}
	wantNames := []string{
		"CrossplaneXRD:prod-xrd",
		"CrossplaneComposition:prod-comp",
		"K8sResource:fixture-deploy",
	}
	if !reflect.DeepEqual(gotNames, wantNames) {
		t.Fatalf("ExtractEntityRows() emitted %v, want %v", gotNames, wantNames)
	}
}

func TestExtractEntitiesPreservesPipelineModeCompositionMetadata(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactKind: decode.FactKindParsedEntityObserved,
			Payload: map[string]any{
				"entity_type":   "CrossplaneComposition",
				"entity_name":   "rds-kcl-pipeline",
				"relative_path": "compositions/rds/composition.yaml",
				"repo_id":       "repo-platform",
				"entity_metadata": map[string]any{
					"composite_api_version": "database.example.org/v1alpha1",
					"composite_kind":        "XPostgreSQL",
					"mode":                  "Pipeline",
					"pipeline_step_count":   3,
					"function_refs":         []any{"function-kcl", "function-auto-ready"},
					"resource_count":        4,
				},
			},
		},
	}

	rows := ExtractEntityRows(envelopes, "repo-platform", "/repo-platform")
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.Label != "CrossplaneComposition" {
		t.Fatalf("row.Label = %q, want CrossplaneComposition", row.Label)
	}
	wantMeta := map[string]any{
		"composite_api_version": "database.example.org/v1alpha1",
		"composite_kind":        "XPostgreSQL",
		"mode":                  "Pipeline",
		"pipeline_step_count":   3,
		"function_refs":         []any{"function-kcl", "function-auto-ready"},
		"resource_count":        4,
	}
	if !reflect.DeepEqual(row.Metadata, wantMeta) {
		t.Fatalf("row.Metadata = %#v, want %#v", row.Metadata, wantMeta)
	}
}
