// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtime

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

func TestBuildProjectionQueuesTerraformCatalogProjectionIntent(t *testing.T) {
	t.Parallel()

	scopeValue := scope.IngestionScope{
		ScopeID:      "git:repo:terraform-catalog-demo",
		ScopeKind:    scope.KindRepository,
		SourceSystem: "git",
	}
	generation := scope.ScopeGeneration{
		ScopeID:      scopeValue.ScopeID,
		GenerationID: "gen-tf-cat-1",
		ObservedAt:   time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
		IngestedAt:   time.Date(2026, 6, 1, 0, 0, 1, 0, time.UTC),
		Status:       scope.GenerationStatusPending,
	}
	envelopes := []facts.Envelope{
		{
			FactID:       "fact-tf-file-1",
			ScopeID:      scopeValue.ScopeID,
			GenerationID: generation.GenerationID,
			FactKind:     "file",
			ObservedAt:   generation.ObservedAt,
			Payload: map[string]any{
				"repo_id":       "repository:r_tf_cat",
				"relative_path": "main.tf",
				"parsed_file_data": map[string]any{
					"terraform_blocks": []any{
						map[string]any{
							"required_provider_sources":  map[string]any{"aws": "hashicorp/aws"},
							"required_provider_versions": map[string]any{"aws": "~> 5.0"},
						},
					},
				},
			},
		},
	}

	projection, err := buildProjection(scopeValue, generation, envelopes)
	if err != nil {
		t.Fatalf("buildProjection() error = %v", err)
	}
	var matched bool
	for _, intent := range projection.reducerIntents {
		if intent.Domain == reducer.DomainTerraformCatalogProjection {
			matched = true
			break
		}
	}
	if !matched {
		t.Fatalf("projection missing %q reducer intent (got %d intents)", reducer.DomainTerraformCatalogProjection, len(projection.reducerIntents))
	}
}
