// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package shape

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/content"
)

func TestMaterializeTerraformModuleSourcePreservesMetadataAndEntityID(t *testing.T) {
	t.Parallel()
	const repoID = "repository:r_12345678"
	const path = "environments/qa/main.tf"
	const src = "registry.example.com/org/sqs-queue/aws"
	got, err := Materialize(Input{
		RepoID: repoID,
		Files: []File{{
			Path: path,
			Body: "module \"sqs\" {}\n",
			EntityBuckets: map[string][]Entity{
				"terraform_modules": {{Name: "sqs", LineNumber: 1, Source: src}},
			},
		}},
	})
	if err != nil {
		t.Fatalf("Materialize() error = %v", err)
	}
	if len(got.Entities) != 1 {
		t.Fatalf("len(Entities) = %d, want 1: %+v", len(got.Entities), got.Entities)
	}
	entity := got.Entities[0]
	if entity.EntityType != "TerraformModule" {
		t.Fatalf("EntityType = %q, want TerraformModule", entity.EntityType)
	}
	if gotSrc, _ := entity.Metadata["source"].(string); gotSrc != src {
		t.Fatalf("Metadata[source] = %#v, want %q", entity.Metadata["source"], src)
	}
	wantID := content.CanonicalEntityID(repoID, path, "TerraformModule", "sqs", 1)
	if entity.EntityID != wantID {
		t.Fatalf("EntityID = %q, want legacy %q (must not churn)", entity.EntityID, wantID)
	}
	wantWithMeta := content.CanonicalEntityIDWithMetadata(repoID, path, "TerraformModule", "sqs", 1, map[string]any{"source": src})
	if wantWithMeta != wantID {
		t.Fatalf("CanonicalEntityIDWithMetadata with source = %q, want legacy %q", wantWithMeta, wantID)
	}
	// Explicit metadata source wins over the parser Source field.
	got2, err := Materialize(Input{
		RepoID: repoID,
		Files: []File{{
			Path: path,
			Body: "module \"sqs\" {}\n",
			EntityBuckets: map[string][]Entity{
				"terraform_modules": {{Name: "sqs", LineNumber: 1, Source: src, Metadata: map[string]any{"source": "registry.example.com/org/explicit/aws"}}},
			},
		}},
	})
	if err != nil {
		t.Fatalf("Materialize(explicit) error = %v", err)
	}
	if gotSrc, _ := got2.Entities[0].Metadata["source"].(string); gotSrc != "registry.example.com/org/explicit/aws" {
		t.Fatalf("explicit Metadata[source] = %#v, want preserved explicit", got2.Entities[0].Metadata["source"])
	}
	if got2.Entities[0].EntityID != wantID {
		t.Fatalf("explicit EntityID = %q, want %q", got2.Entities[0].EntityID, wantID)
	}
	// An explicit empty source is filled from the parser Source field.
	got3, err := Materialize(Input{
		RepoID: repoID,
		Files: []File{{
			Path: path,
			Body: "module \"sqs\" {}\n",
			EntityBuckets: map[string][]Entity{
				"terraform_modules": {{Name: "sqs", LineNumber: 1, Source: src, Metadata: map[string]any{"source": "  "}}},
			},
		}},
	})
	if err != nil {
		t.Fatalf("Materialize(empty explicit) error = %v", err)
	}
	if gotSrc, _ := got3.Entities[0].Metadata["source"].(string); gotSrc != src {
		t.Fatalf("empty explicit Metadata[source] = %#v, want %q", got3.Entities[0].Metadata["source"], src)
	}
}
