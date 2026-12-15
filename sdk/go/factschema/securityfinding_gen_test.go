// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/sdk/go/factschema/fixturepack"
)

func TestSecurityFindingFamilySchemaConstraintsAndSanitization(t *testing.T) {
	t.Parallel()

	taSources := []any{
		"ta_check",
		"security_hub",
		"rds",
		"well_architected",
		"compute_optimizer",
		"cost_optimization_hub",
		"other",
	}
	taSourcesNullable := append(append([]any(nil), taSources...), nil)

	cases := []struct {
		kind        string
		schemaFile  string
		wantEnums   map[string][]any
		wantDates   []string
		wantPresent []string
	}{
		{
			kind:       FactKindCloudSecurityFinding,
			schemaFile: "cloud_security_finding.v1.schema.json",
			wantEnums: map[string][]any{
				"severity_label":  {"CRITICAL", "HIGH", "MEDIUM", "LOW", "INFORMATIONAL"},
				"record_state":    {"ACTIVE", "ARCHIVED"},
				"category":        {"threat", "posture", "vulnerability", "health", nil},
				"workflow_status": {"NEW", "NOTIFIED", "SUPPRESSED", "RESOLVED", nil},
			},
			wantDates: []string{"first_seen_at", "last_seen_at"},
			wantPresent: []string{
				"fix_available", "exploit_available", "epss_score", "cve_id",
				"package_name", "installed_version", "fixed_version",
				"remediation_action", "archived_count", "is_sample",
			},
		},
		{
			kind:       FactKindCloudResourceVulnerabilityPosture,
			schemaFile: "cloud_resource_vulnerability_posture.v1.schema.json",
			wantEnums: map[string][]any{
				"scan_status": {"ACTIVE", "INACTIVE", "UNSUPPORTED", "SUSPENDED", "TRUNCATED", "UNKNOWN"},
			},
			wantDates: []string{"last_scanned_at", "observed_at"},
			wantPresent: []string{
				"critical_count", "high_count", "medium_count", "low_count",
				"informational_count", "total_findings_count", "public_exploit_count",
				"critical_with_exploit_and_fix_count", "fix_os_update",
				"fix_kernel_reboot", "fix_app_dep", "no_fix_yet", "truncated",
			},
		},
		{
			kind:       FactKindCloudTrustedAdvisorCheck,
			schemaFile: "cloud_trusted_advisor_check.v1.schema.json",
			wantEnums: map[string][]any{
				"status": {"ERROR", "WARNING", "OK"},
				"source": taSources,
			},
			wantDates: []string{"last_updated_at"},
			wantPresent: []string{
				"error_count", "warning_count", "ok_count", "suppressed_count",
				"pillars", "recommended_action", "console_url",
			},
		},
		{
			kind:       FactKindCloudTrustedAdvisorResource,
			schemaFile: "cloud_trusted_advisor_resource.v1.schema.json",
			wantEnums: map[string][]any{
				"status": {"ERROR", "WARNING", "OK"},
				"source": taSourcesNullable,
			},
			wantDates: []string{"last_updated_at"},
			wantPresent: []string{
				"target_resource_id", "exclusion_status", "is_excluded",
				"correlation_anchors", "metadata",
			},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.kind, func(t *testing.T) {
			t.Parallel()

			raw, ok := SchemaBytes(tc.kind)
			if !ok {
				t.Fatalf("SchemaBytes(%q) ok = false, want true", tc.kind)
			}
			packed, ok := fixturepack.SchemaFor(tc.kind)
			if !ok {
				t.Fatalf("fixturepack.SchemaFor(%q) ok = false, want true", tc.kind)
			}
			if !bytes.Equal(raw, packed) {
				t.Fatalf("SchemaBytes differs from fixturepack.SchemaFor for %q", tc.kind)
			}
			canonical, err := os.ReadFile(filepath.Join("schema", tc.schemaFile))
			if err != nil {
				t.Fatalf("os.ReadFile(schema/%s) error = %v", tc.schemaFile, err)
			}
			if !bytes.Equal(raw, canonical) {
				t.Fatalf("SchemaBytes differs from canonical schema file %s", tc.schemaFile)
			}

			var doc struct {
				Properties map[string]struct {
					Enum   []any  `json:"enum"`
					Format string `json:"format"`
				} `json:"properties"`
			}
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatalf("json.Unmarshal(schema) error = %v", err)
			}

			for field, want := range tc.wantEnums {
				if got := doc.Properties[field].Enum; !reflect.DeepEqual(got, want) {
					t.Fatalf("%s enum = %#v, want %#v", field, got, want)
				}
			}
			for _, tsField := range tc.wantDates {
				if got := doc.Properties[tsField].Format; got != "date-time" {
					t.Fatalf("%s format = %q, want date-time", tsField, got)
				}
			}
			for _, field := range tc.wantPresent {
				if _, present := doc.Properties[field]; !present {
					t.Fatalf("%s missing expected property %q", tc.kind, field)
				}
			}

			var generic map[string]any
			if err := json.Unmarshal(raw, &generic); err != nil {
				t.Fatalf("json.Unmarshal(generic) error = %v", err)
			}
			if found := forbiddenSecurityFindingProperties(generic, ""); len(found) > 0 {
				t.Fatalf("schema %s declares forbidden sensitive properties: %v", tc.kind, found)
			}
		})
	}

	t.Run("seeded_red", func(t *testing.T) {
		t.Parallel()
		seeded := map[string]any{
			"properties": map[string]any{
				"actor_summary": map[string]any{
					"properties": map[string]any{
						"access_key_id":     map[string]any{"type": "string"},
						"secret_access_key": map[string]any{"type": "string"},
						"raw_payload":       map[string]any{"type": "string"},
					},
				},
			},
		}
		got := forbiddenSecurityFindingProperties(seeded, "")
		want := []string{"actor_summary.raw_payload", "actor_summary.secret_access_key"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("seeded forbidden properties = %v, want %v", got, want)
		}
	})
}

func forbiddenSecurityFindingProperties(node map[string]any, path string) []string {
	forbiddenSubstrings := []string{
		"secret",
		"token",
		"password",
		"credential",
		"api_key",
		"private_key",
		"authorization",
		"raw_payload",
		"raw_request",
		"raw_response",
	}
	var found []string
	if props, ok := node["properties"].(map[string]any); ok {
		for name, rawProp := range props {
			lower := strings.ToLower(name)
			for _, bad := range forbiddenSubstrings {
				if strings.Contains(lower, bad) {
					found = append(found, path+name)
					break
				}
			}
			if propMap, ok := rawProp.(map[string]any); ok {
				found = append(found, forbiddenSecurityFindingProperties(propMap, path+name+".")...)
			}
		}
	}
	if items, ok := node["items"].(map[string]any); ok {
		found = append(found, forbiddenSecurityFindingProperties(items, path+"[].")...)
	}
	sort.Strings(found)
	return found
}
