// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schemagen

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestCloudSecurityFindingSchemaGeneratorProducesValidOpenNullableSchema(t *testing.T) {
	t.Parallel()

	data, err := CloudSecurityFindingSchema()
	if err != nil {
		t.Fatalf("CloudSecurityFindingSchema() error = %v", err)
	}

	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if gotID, _ := doc["$id"].(string); gotID != CloudSecurityFindingSchemaID {
		t.Fatalf("$id = %q, want %q", gotID, CloudSecurityFindingSchemaID)
	}
	if addProps, ok := doc["additionalProperties"].(bool); !ok || !addProps {
		t.Fatalf("top-level additionalProperties = %v, want true", doc["additionalProperties"])
	}

	wantRequired := []any{
		"provider",
		"source_service",
		"account_id",
		"region",
		"finding_id",
		"dedup_key",
		"finding_type",
		"severity_label",
		"record_state",
	}
	if !reflect.DeepEqual(doc["required"], wantRequired) {
		t.Fatalf("required = %#v, want %#v", doc["required"], wantRequired)
	}

	props, _ := doc["properties"].(map[string]any)
	for _, optEnum := range []string{"category", "workflow_status"} {
		prop, _ := props[optEnum].(map[string]any)
		enumVals, _ := prop["enum"].([]any)
		if len(enumVals) == 0 || enumVals[len(enumVals)-1] != nil {
			t.Fatalf("optional enum %q enum = %#v, want trailing null member", optEnum, prop["enum"])
		}
	}
	for _, tsField := range []string{"first_seen_at", "last_seen_at"} {
		prop, _ := props[tsField].(map[string]any)
		if got, _ := prop["format"].(string); got != "date-time" {
			t.Fatalf("timestamp %q format = %q, want date-time", tsField, got)
		}
	}
	for _, nestedObj := range []string{"action_summary", "actor_summary"} {
		prop, _ := props[nestedObj].(map[string]any)
		if addProps, ok := prop["additionalProperties"].(bool); !ok || !addProps {
			t.Fatalf("%s additionalProperties = %v, want true", nestedObj, prop["additionalProperties"])
		}
	}
	affected, _ := props["affected_resources"].(map[string]any)
	items, _ := affected["items"].(map[string]any)
	if addProps, ok := items["additionalProperties"].(bool); !ok || !addProps {
		t.Fatalf("affected_resources.items additionalProperties = %v, want true", items["additionalProperties"])
	}
}
