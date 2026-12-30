// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package terraform

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

func TestBuildTerraformCatalogProjectionReducerIntent(t *testing.T) {
	t.Parallel()

	t.Run("triggers on terraform file bucket", func(t *testing.T) {
		lookup := projectorintent.NewFactLookup([]facts.Envelope{{
			FactID:   "f-tf",
			FactKind: "file",
			Payload: map[string]any{
				"parsed_file_data": map[string]any{
					"terraform_modules": []any{map[string]any{"name": "vpc", "source": "terraform-aws-modules/vpc/aws"}},
				},
			},
		}})
		got, ok := BuildTerraformCatalogProjectionReducerIntent("git:repo-1", "gen-1", lookup)
		if !ok {
			t.Fatal("expected intent, got ok=false")
		}
		if got.Domain != reducer.DomainTerraformCatalogProjection || got.FactID != "f-tf" {
			t.Fatalf("intent = %+v", got)
		}
	})

	t.Run("triggers on terraform_state_provider_binding", func(t *testing.T) {
		lookup := projectorintent.NewFactLookup([]facts.Envelope{{
			FactID:   "f-state",
			FactKind: cloud.TerraformStateProviderBindingFactKind,
			Payload:  map[string]any{"provider_address": `provider["registry.terraform.io/hashicorp/aws"]`},
		}})
		got, ok := BuildTerraformCatalogProjectionReducerIntent("state_snapshot:s3:abc", "gen-2", lookup)
		if !ok {
			t.Fatal("expected intent, got ok=false")
		}
		if got.Domain != reducer.DomainTerraformCatalogProjection || got.FactID != "f-state" {
			t.Fatalf("intent = %+v", got)
		}
	})

	t.Run("skips non-terraform file", func(t *testing.T) {
		lookup := projectorintent.NewFactLookup([]facts.Envelope{{
			FactID:   "f-go",
			FactKind: "file",
			Payload:  map[string]any{"parsed_file_data": map[string]any{"functions": []any{map[string]any{"name": "main"}}}},
		}})
		if _, ok := BuildTerraformCatalogProjectionReducerIntent("git:repo-1", "gen-1", lookup); ok {
			t.Fatal("expected ok=false for non-terraform file")
		}
	})
}
