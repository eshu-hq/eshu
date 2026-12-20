// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schemagen

import (
	"encoding/json"
	"reflect"
	"testing"
)

// TestSupplyChainSchemaGenerators covers the security_alert scanning kinds and
// vulnerability.changed_name added by eshu-sdk#110.
func TestSupplyChainSchemaGenerators(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		generate     func() ([]byte, error)
		wantID       string
		wantRequired []any
		wantEnums    map[string][]any
	}{
		{
			name:         "security_alert.code_scanning_alert",
			generate:     SecurityAlertCodeScanningAlertSchema,
			wantID:       SecurityAlertCodeScanningAlertSchemaID,
			wantRequired: []any{"repository_id", "rule_id"},
		},
		{
			name:         "security_alert.secret_scanning_alert",
			generate:     SecurityAlertSecretScanningAlertSchema,
			wantID:       SecurityAlertSecretScanningAlertSchemaID,
			wantRequired: []any{"repository_id", "secret_type"},
			wantEnums: map[string][]any{
				"validity": {"active", "inactive", "unknown", nil},
				"resolution": {
					"false_positive", "wont_fix", "revoked", "used_in_tests",
					"pattern_deleted", "pattern_edited", nil,
				},
			},
		},
		{
			name:         "security_alert.scanning_coverage",
			generate:     SecurityAlertScanningCoverageSchema,
			wantID:       SecurityAlertScanningCoverageSchemaID,
			wantRequired: []any{"alert_kind", "provider", "collection_coverage_state", "collection_truncated"},
			wantEnums: map[string][]any{
				"alert_kind":                {"code_scanning", "secret_scanning"},
				"collection_coverage_state": {"complete", "incomplete"},
			},
		},
		{
			name:         "vulnerability.changed_name",
			generate:     VulnerabilityChangedNameSchema,
			wantID:       VulnerabilityChangedNameSchemaID,
			wantRequired: []any{"ecosystem", "package_name", "advisory_id", "withdrawn", "feed_timestamp"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			data, err := tc.generate()
			if err != nil {
				t.Fatalf("generate error = %v", err)
			}
			var doc map[string]any
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatalf("invalid JSON: %v", err)
			}
			if gotID, _ := doc["$id"].(string); gotID != tc.wantID {
				t.Fatalf("$id = %q, want %q", gotID, tc.wantID)
			}
			if open, ok := doc["additionalProperties"].(bool); !ok || !open {
				t.Fatalf("top-level additionalProperties = %v, want true", doc["additionalProperties"])
			}
			if !reflect.DeepEqual(doc["required"], tc.wantRequired) {
				t.Fatalf("required = %#v, want %#v", doc["required"], tc.wantRequired)
			}
			props, _ := doc["properties"].(map[string]any)
			for name, want := range tc.wantEnums {
				prop, _ := props[name].(map[string]any)
				if !reflect.DeepEqual(prop["enum"], want) {
					t.Fatalf("%s enum = %#v, want %#v", name, prop["enum"], want)
				}
			}
		})
	}
}
