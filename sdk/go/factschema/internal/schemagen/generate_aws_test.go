// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schemagen

import (
	"encoding/json"
	"testing"
)

func TestAWSCloudTrailActivitySummarySchemaGeneratorProducesRedactedSchema(t *testing.T) {
	t.Parallel()

	data, err := AWSCloudTrailActivitySummarySchema()
	if err != nil {
		t.Fatalf("AWSCloudTrailActivitySummarySchema() error = %v", err)
	}

	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if gotID, _ := doc["$id"].(string); gotID != AWSCloudTrailActivitySummarySchemaID {
		t.Fatalf("$id = %q, want %q", gotID, AWSCloudTrailActivitySummarySchemaID)
	}
	props, _ := doc["properties"].(map[string]any)
	for _, reqField := range []string{
		"account_id", "region", "anchor_finding_uid", "anchor_finding_updated_at",
		"anchor_kind", "anchor_value", "window_start", "window_end", "events", "truncated",
	} {
		if _, ok := props[reqField]; !ok {
			t.Fatalf("missing property %q", reqField)
		}
	}
	eventsProp, _ := props["events"].(map[string]any)
	items, _ := eventsProp["items"].(map[string]any)
	itemProps, _ := items["properties"].(map[string]any)
	for _, forbidden := range []string{
		"request_parameters", "requestParameters",
		"response_elements", "responseElements",
		"additional_event_data", "additionalEventData",
		"error_message", "errorMessage",
		"cloud_trail_event", "cloudTrailEvent",
	} {
		if _, present := itemProps[forbidden]; present {
			t.Fatalf("event schema must not expose forbidden raw field %q", forbidden)
		}
	}
}
