// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package node

import "testing"

func TestEntityMetadataPropertiesPassesTerraformModuleSource(t *testing.T) {
	t.Parallel()
	if _, reserved := EntityMetadataReservedProperties["source"]; reserved {
		t.Fatal("\"source\" must not be reserved; TerraformModule nodes need m.source in Neo4j")
	}
	got := EntityMetadataProperties(map[string]any{
		"entity_metadata": map[string]any{
			"source":  "registry.example.com/org/sqs-queue/aws",
			"version": "1.0",
			"uid":     "must-be-dropped",
		},
	})
	if got["source"] != "registry.example.com/org/sqs-queue/aws" {
		t.Fatalf("EntityMetadataProperties source = %#v, want registry source (all: %#v)", got["source"], got)
	}
	if got["uid"] != nil {
		t.Fatalf("reserved uid leaked: %#v", got)
	}
}
