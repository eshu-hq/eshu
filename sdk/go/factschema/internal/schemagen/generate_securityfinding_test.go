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
	for _, optField := range []string{
		"fix_available", "exploit_available", "epss_score", "cve_id",
		"package_name", "installed_version", "fixed_version",
		"remediation_action", "archived_count",
	} {
		if _, present := props[optField]; !present {
			t.Fatalf("missing additive optional property %q", optField)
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
	itemProps, _ := items["properties"].(map[string]any)
	for _, optField := range []string{"platform", "image_digest", "image_tags", "repository_name"} {
		if _, present := itemProps[optField]; !present {
			t.Fatalf("affected_resources.items missing additive optional property %q", optField)
		}
	}
}

func TestVulnerabilityPostureAndTrustedAdvisorSchemaGenerators(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		generate     func() ([]byte, error)
		wantID       string
		wantRequired []any
		wantDates    []string
		optEnums     []string
	}{
		{
			name:     "cloud_resource_vulnerability_posture",
			generate: CloudResourceVulnerabilityPostureSchema,
			wantID:   CloudResourceVulnerabilityPostureSchemaID,
			wantRequired: []any{
				"provider", "source_service", "account_id", "region",
				"resource_type", "resource_id", "scan_status",
				"critical_count", "high_count", "medium_count", "low_count",
				"informational_count", "total_findings_count",
				"public_exploit_count", "critical_with_exploit_and_fix_count",
				"fix_os_update", "fix_kernel_reboot", "fix_app_dep", "no_fix_yet",
			},
			wantDates: []string{"last_scanned_at", "observed_at"},
		},
		{
			name:     "cloud_trusted_advisor_check",
			generate: CloudTrustedAdvisorCheckSchema,
			wantID:   CloudTrustedAdvisorCheckSchemaID,
			wantRequired: []any{
				"provider", "account_id", "check_id", "dedup_key",
				"name", "status", "source",
				"error_count", "warning_count", "ok_count", "suppressed_count",
			},
			wantDates: []string{"last_updated_at"},
		},
		{
			name:     "cloud_trusted_advisor_resource",
			generate: CloudTrustedAdvisorResourceSchema,
			wantID:   CloudTrustedAdvisorResourceSchemaID,
			wantRequired: []any{
				"provider", "account_id", "check_id", "resource_id",
				"dedup_key", "status",
			},
			wantDates: []string{"last_updated_at"},
			optEnums:  []string{"source"},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			data, err := tc.generate()
			if err != nil {
				t.Fatalf("%s schema generate error = %v", tc.name, err)
			}
			var doc map[string]any
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatalf("invalid JSON: %v", err)
			}
			if gotID, _ := doc["$id"].(string); gotID != tc.wantID {
				t.Fatalf("$id = %q, want %q", gotID, tc.wantID)
			}
			if addProps, ok := doc["additionalProperties"].(bool); !ok || !addProps {
				t.Fatalf("top-level additionalProperties = %v, want true", doc["additionalProperties"])
			}
			if !reflect.DeepEqual(doc["required"], tc.wantRequired) {
				t.Fatalf("required = %#v, want %#v", doc["required"], tc.wantRequired)
			}
			props, _ := doc["properties"].(map[string]any)
			for _, tsField := range tc.wantDates {
				prop, _ := props[tsField].(map[string]any)
				if got, _ := prop["format"].(string); got != "date-time" {
					t.Fatalf("timestamp %q format = %q, want date-time", tsField, got)
				}
			}
			for _, optEnum := range tc.optEnums {
				prop, _ := props[optEnum].(map[string]any)
				enumVals, _ := prop["enum"].([]any)
				if len(enumVals) == 0 || enumVals[len(enumVals)-1] != nil {
					t.Fatalf("optional enum %q enum = %#v, want trailing null member", optEnum, prop["enum"])
				}
			}
		})
	}
}
