// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical

import (
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestTerraformStateCassetteDecodesCleanlyThroughSeam is the durable guard
// against the stale-payload regression the Wave 4b typed-payload migration
// surfaced: every terraform_state fact (both the pinned factschema/fixturepack
// valid payloads and the joined snapshot/resource/module/tag/output/provider
// fixture) must decode cleanly through ExtractTerraformStateRows with zero
// quarantined facts and materialize every consumed canonical row.
func TestTerraformStateCassetteDecodesCleanlyThroughSeam(t *testing.T) {
	t.Parallel()

	envelopes := terraformStateFixtureEnvelopes(t)
	if len(envelopes) == 0 {
		t.Fatal("fixture carried no terraform_state facts")
	}

	mat := &CanonicalMaterialization{ScopeID: "fixture-tfstate-scd"}
	quarantined := ExtractTerraformStateRows(mat, envelopes)

	if len(quarantined) != 0 {
		for _, q := range quarantined {
			t.Errorf("fixture fact %s (%s) quarantined as input_invalid on field %q; payload drifted from the typed factschema seam", q.FactID, q.FactKind, q.Field)
		}
		t.FailNow()
	}

	if len(mat.TerraformStateResources) == 0 {
		t.Error("resource facts did not materialize any TerraformStateResource row")
	}
	if len(mat.TerraformStateModules) == 0 {
		t.Error("module facts did not materialize any TerraformStateModule row")
	}
	if len(mat.TerraformStateOutputs) == 0 {
		t.Error("output fact did not materialize a TerraformStateOutput row")
	}
	var sawTagJoin bool
	for _, resource := range mat.TerraformStateResources {
		if len(resource.TagKeyHashes) > 0 {
			sawTagJoin = true
		}
	}
	if !sawTagJoin {
		t.Error("tag_observation fact did not join to any resource's TagKeyHashes")
	}
}

// TestTerraformStateCassetteResourcesCarryDriftAttributes locks in that
// terraform_state_resource fixtures carry the classified attributes object
// required by Postgres query-time drift loaders
// (payload->'attributes'->>'arn'/'id'/'self_link').
func TestTerraformStateCassetteResourcesCarryDriftAttributes(t *testing.T) {
	t.Parallel()

	driftJoinKeys := []string{"arn", "id", "self_link"}
	var sawResource bool
	for _, envelope := range terraformStateJoinedFixtureEnvelopes() {
		if envelope.FactKind != "terraform_state_resource" {
			continue
		}
		sawResource = true
		attributes, ok := envelope.Payload["attributes"].(map[string]any)
		if !ok || len(attributes) == 0 {
			t.Errorf("resource fact %s carries no non-empty attributes object; drift loaders join on payload->'attributes'->>'arn'/'id'/'self_link'", envelope.FactID)
			continue
		}
		var sawJoinKey bool
		for _, key := range driftJoinKeys {
			if value, present := attributes[key].(string); present && value != "" {
				sawJoinKey = true
				break
			}
		}
		if !sawJoinKey {
			t.Errorf("resource fact %s attributes carry none of the drift-join keys %v", envelope.FactID, driftJoinKeys)
		}
	}
	if !sawResource {
		t.Fatal("fixture carried no terraform_state_resource facts; the drift-attributes guard exercised nothing")
	}
}

// TestTerraformStateCassetteResourceCarriesProviderBinding is the #5446
// non-vacuous regression guard for the provider-binding pre-pass: a
// terraform_state_provider_binding fact for
// module.ecs.aws_ecs_cluster.supply-chain-demo (provider_type "aws") joins
// onto that resource's row by ResourceAddress through ExtractTerraformStateRows.
func TestTerraformStateCassetteResourceCarriesProviderBinding(t *testing.T) {
	t.Parallel()

	envelopes := terraformStateFixtureEnvelopes(t)
	mat := &CanonicalMaterialization{ScopeID: "fixture-tfstate-scd"}
	quarantined := ExtractTerraformStateRows(mat, envelopes)
	if len(quarantined) != 0 {
		t.Fatalf("ExtractTerraformStateRows quarantined %d facts, want 0: %#v", len(quarantined), quarantined)
	}

	var sawProvider bool
	for _, resource := range mat.TerraformStateResources {
		if resource.Address != "module.ecs.aws_ecs_cluster.supply-chain-demo" {
			continue
		}
		if resource.Provider != "aws" {
			t.Fatalf("resource %s Provider = %q, want %q", resource.Address, resource.Provider, "aws")
		}
		if resource.ProviderSourceAddress != "registry.terraform.io/hashicorp/aws" {
			t.Fatalf("resource %s ProviderSourceAddress = %q, want %q", resource.Address, resource.ProviderSourceAddress, "registry.terraform.io/hashicorp/aws")
		}
		sawProvider = true
	}
	if !sawProvider {
		t.Fatal("provider_binding fact did not join to module.ecs.aws_ecs_cluster.supply-chain-demo")
	}
}

// terraformStateFixtureEnvelopes combines the joined multi-fact scope fixture
// with every pinned valid payload in factschema/fixturepack for the
// terraform_state_* kinds.
func terraformStateFixtureEnvelopes(t *testing.T) []facts.Envelope {
	t.Helper()

	envelopes := terraformStateJoinedFixtureEnvelopes()
	fixtureKinds := []string{
		"terraform_state_snapshot",
		"terraform_state_resource",
		"terraform_state_module",
		"terraform_state_provider_binding",
		"terraform_state_tag_observation",
		"terraform_state_output",
	}
	for i, kind := range fixtureKinds {
		payload, ok := fixturepack.ValidPayload(kind)
		if !ok {
			t.Fatalf("fixturepack missing valid payload for %q", kind)
		}
		envelopes = append(envelopes, facts.Envelope{
			FactID:        terraformStateCassetteFactID("fixturepack:"+kind, i),
			ScopeID:       "state_snapshot:s3:fixturepack",
			GenerationID:  "fixturepack-tfstate-gen1",
			FactKind:      kind,
			SchemaVersion: "1.0.0",
			StableFactKey: "fixturepack:" + kind,
			Payload:       payload,
		})
	}
	return envelopes
}

// terraformStateJoinedFixtureEnvelopes returns a self-consistent single-scope
// Terraform state fixture covering snapshot, resources with drift-join
// attributes, modules, provider binding, tag observation, and output.
func terraformStateJoinedFixtureEnvelopes() []facts.Envelope {
	const (
		scopeID = "state_snapshot:s3:299b28d40110e54bf81beb51e9459bdef688dbc58419782b29aa83a5930b48a7"
		genID   = "fixture-tfstate-scd-gen1"
	)
	return []facts.Envelope{
		{
			FactID:        terraformStateCassetteFactID("terraform_state_snapshot", 0),
			ScopeID:       scopeID,
			GenerationID:  genID,
			FactKind:      "terraform_state_snapshot",
			SchemaVersion: "1.0.0",
			StableFactKey: "terraform_state_snapshot:snapshot",
			Payload: map[string]any{
				"format_version":    "1.9",
				"terraform_version": "1.9.8",
				"serial":            4,
				"lineage":           "supply-chain-demo-lineage",
				"backend_kind":      "s3",
				"locator_hash":      "299b28d40110e54bf81beb51e9459bdef688dbc58419782b29aa83a5930b48a7",
				"source_size_bytes": 4096,
			},
		},
		{
			FactID:        terraformStateCassetteFactID("terraform_state_resource", 1),
			ScopeID:       scopeID,
			GenerationID:  genID,
			FactKind:      "terraform_state_resource",
			SchemaVersion: "1.0.0",
			StableFactKey: "terraform_state_resource:resource:module.ecs.aws_ecs_cluster.supply-chain-demo",
			Payload: map[string]any{
				"address":  "module.ecs.aws_ecs_cluster.supply-chain-demo",
				"mode":     "managed",
				"type":     "aws_ecs_cluster",
				"name":     "supply-chain-demo",
				"module":   "module.ecs",
				"provider": `provider["registry.terraform.io/hashicorp/aws"]`,
				"correlation_anchors": []any{
					map[string]any{"anchor_kind": "arn", "value_hash": "anchor-hash-ecs-cluster"},
					map[string]any{"anchor_kind": "name", "value_hash": "anchor-hash-ecs-cluster-name"},
				},
				"attributes": map[string]any{
					"arn":  "arn:aws:ecs:us-east-1:123456789012:cluster/supply-chain-demo",
					"name": "supply-chain-demo",
				},
			},
		},
		{
			FactID:        terraformStateCassetteFactID("terraform_state_resource", 2),
			ScopeID:       scopeID,
			GenerationID:  genID,
			FactKind:      "terraform_state_resource",
			SchemaVersion: "1.0.0",
			StableFactKey: "terraform_state_resource:resource:module.ecs.aws_ecs_service.supply-chain-demo",
			Payload: map[string]any{
				"address":  "module.ecs.aws_ecs_service.supply-chain-demo",
				"mode":     "managed",
				"type":     "aws_ecs_service",
				"name":     "supply-chain-demo",
				"module":   "module.ecs",
				"provider": `provider["registry.terraform.io/hashicorp/aws"]`,
				"correlation_anchors": []any{
					map[string]any{"anchor_kind": "arn", "value_hash": "anchor-hash-ecs-service"},
				},
				"attributes": map[string]any{
					"arn":           "arn:aws:ecs:us-east-1:123456789012:service/supply-chain-demo/supply-chain-demo",
					"cluster":       "arn:aws:ecs:us-east-1:123456789012:cluster/supply-chain-demo",
					"desired_count": 2,
					"name":          "supply-chain-demo",
				},
			},
		},
		{
			FactID:        terraformStateCassetteFactID("terraform_state_module", 3),
			ScopeID:       scopeID,
			GenerationID:  genID,
			FactKind:      "terraform_state_module",
			SchemaVersion: "1.0.0",
			StableFactKey: "terraform_state_module:module:module.ecs:resource:module.ecs.aws_ecs_cluster.supply-chain-demo",
			Payload: map[string]any{
				"module_address": "module.ecs",
				"resource_count": 1,
			},
		},
		{
			FactID:        terraformStateCassetteFactID("terraform_state_provider_binding", 4),
			ScopeID:       scopeID,
			GenerationID:  genID,
			FactKind:      "terraform_state_provider_binding",
			SchemaVersion: "1.0.0",
			StableFactKey: "terraform_state_provider_binding:module.ecs.aws_ecs_cluster.supply-chain-demo",
			Payload: map[string]any{
				"resource_address":        "module.ecs.aws_ecs_cluster.supply-chain-demo",
				"provider_address":        `provider["registry.terraform.io/hashicorp/aws"]`,
				"provider_source_address": "registry.terraform.io/hashicorp/aws",
				"provider_type":           "aws",
			},
		},
		{
			FactID:        terraformStateCassetteFactID("terraform_state_tag_observation", 5),
			ScopeID:       scopeID,
			GenerationID:  genID,
			FactKind:      "terraform_state_tag_observation",
			SchemaVersion: "1.0.0",
			StableFactKey: "terraform_state_tag_observation:tag_observation:module.ecs.aws_ecs_cluster.supply-chain-demo:tags:tag-key-hash-env",
			Payload: map[string]any{
				"resource_address": "module.ecs.aws_ecs_cluster.supply-chain-demo",
				"tag_source":       "tags",
				"tag_key_hash":     "tag-key-hash-env",
			},
		},
		{
			FactID:        terraformStateCassetteFactID("terraform_state_output", 6),
			ScopeID:       scopeID,
			GenerationID:  genID,
			FactKind:      "terraform_state_output",
			SchemaVersion: "1.0.0",
			StableFactKey: "terraform_state_output:output:ecs_cluster_arn",
			Payload: map[string]any{
				"name":        "ecs_cluster_arn",
				"sensitive":   false,
				"value_shape": "scalar",
				"value":       "arn:aws:ecs:us-east-1:123456789012:cluster/supply-chain-demo",
			},
		},
	}
}

// terraformStateCassetteFactID synthesizes a stable, unique fact id for a
// fixture fact so a quarantine message can name the offending fact
// deterministically.
func terraformStateCassetteFactID(factKind string, index int) string {
	return fmt.Sprintf("fixture:%s:%d", factKind, index)
}
