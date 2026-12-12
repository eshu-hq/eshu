// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package openapi

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// TestRepositoryRefConflictComponents pins the #12492 components in the
// assembled spec: the RepositoryRefConflict response names both ref conflict
// codes and the ambiguous selector it shares the status with, and the
// RepositoryRefConflictError schema requires the code and the two refs every
// conflict carries, leaving the matched head optional.
func TestRepositoryRefConflictComponents(t *testing.T) {
	t.Parallel()

	var spec map[string]any
	if err := json.Unmarshal([]byte(Spec()), &spec); err != nil {
		t.Fatalf("unmarshal spec: %v", err)
	}
	components, ok := spec["components"].(map[string]any)
	if !ok {
		t.Fatal("spec has no components")
	}

	responses, _ := components["responses"].(map[string]any)
	response, ok := responses["RepositoryRefConflict"].(map[string]any)
	if !ok {
		t.Fatal("components.responses lacks RepositoryRefConflict")
	}
	description, _ := response["description"].(string)
	for _, want := range []string{"ambiguous", "ref_not_indexed", "ref_metadata_unavailable", "requested_ref", "indexed_ref"} {
		if !strings.Contains(description, want) {
			t.Errorf("RepositoryRefConflict description does not mention %q", want)
		}
	}
	if _, ok := responses["Conflict"]; !ok {
		t.Error("components.responses lost the shared Conflict response")
	}

	schemas, _ := components["schemas"].(map[string]any)
	schema, ok := schemas["RepositoryRefConflictError"].(map[string]any)
	if !ok {
		t.Fatal("components.schemas lacks RepositoryRefConflictError")
	}
	if got, want := schema["required"], []any{"code", "requested_ref", "indexed_ref"}; !reflect.DeepEqual(got, want) {
		t.Errorf("RepositoryRefConflictError.required = %v, want %v", got, want)
	}
	properties, _ := schema["properties"].(map[string]any)
	for _, key := range []string{"code", "requested_ref", "requested_ref_head_sha", "indexed_ref"} {
		property, ok := properties[key].(map[string]any)
		if !ok {
			t.Errorf("RepositoryRefConflictError lacks property %q", key)
			continue
		}
		if text, _ := property["description"].(string); !strings.Contains(text, "Owner:") {
			t.Errorf("RepositoryRefConflictError.%s description names no owner", key)
		}
	}
	code, _ := properties["code"].(map[string]any)
	if got, want := code["enum"], []any{"ref_not_indexed", "ref_metadata_unavailable"}; !reflect.DeepEqual(got, want) {
		t.Errorf("RepositoryRefConflictError.code enum = %v, want %v", got, want)
	}
}

// TestRepositoryComponentDocumentsRoleSummaryFields pins the Repository row
// fields the full list projection emits for #12678: role with its closed
// enum, workload_count as a non-negative integer, and platforms and
// infra_families as string arrays.
func TestRepositoryComponentDocumentsRoleSummaryFields(t *testing.T) {
	t.Parallel()

	var spec map[string]any
	if err := json.Unmarshal([]byte(Spec()), &spec); err != nil {
		t.Fatalf("unmarshal spec: %v", err)
	}
	components, _ := spec["components"].(map[string]any)
	schemas, _ := components["schemas"].(map[string]any)
	repository, _ := schemas["Repository"].(map[string]any)
	properties, ok := repository["properties"].(map[string]any)
	if !ok {
		t.Fatal("components.schemas.Repository has no properties")
	}

	role, _ := properties["role"].(map[string]any)
	if got, want := role["enum"], []any{"service", "iac", "library", "repository"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Repository.role enum = %#v, want %#v", got, want)
	}
	workloads, _ := properties["workload_count"].(map[string]any)
	if workloads["type"] != "integer" || workloads["minimum"] != float64(0) {
		t.Errorf("Repository.workload_count = %#v, want integer with minimum 0", workloads)
	}
	for _, field := range []string{"platforms", "infra_families"} {
		prop, _ := properties[field].(map[string]any)
		items, _ := prop["items"].(map[string]any)
		if prop["type"] != "array" || items["type"] != "string" {
			t.Errorf("Repository.%s = %#v, want an array of strings", field, prop)
		}
	}
}
