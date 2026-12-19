// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCloudResourceAndSummaryOpenAPIContract(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSuffix(strings.TrimSpace(Routes), ",")
	var paths map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &paths); err != nil {
		t.Fatalf("Routes fragment is not valid JSON: %v", err)
	}

	for _, path := range []string{"/api/v0/cloud/resources", "/api/v0/cloud/resources/summary", "/api/v0/cloud/resource-types"} {
		entry, ok := paths[path].(map[string]any)
		if !ok {
			t.Fatalf("Routes missing path %q", path)
		}
		getOp, ok := entry["get"].(map[string]any)
		if !ok {
			t.Fatalf("%s missing get operation", path)
		}
		if scoped, _ := getOp["x-scoped-token-support"].(bool); !scoped {
			t.Errorf("%s missing x-scoped-token-support: true", path)
		}
	}

	summaryGet := paths["/api/v0/cloud/resources/summary"].(map[string]any)["get"].(map[string]any)
	params := summaryGet["parameters"].([]any)
	foundGroupBy := false
	for _, raw := range params {
		param := raw.(map[string]any)
		if param["name"] == "group_by" {
			foundGroupBy = true
			enum := param["schema"].(map[string]any)["enum"].([]any)
			if len(enum) != 6 {
				t.Fatalf("group_by enum len = %d, want 6 (%v)", len(enum), enum)
			}
			wantValues := map[string]bool{}
			for _, v := range enum {
				wantValues[v.(string)] = true
			}
			for _, want := range []string{"resource_type", "provider", "service_kind", "account_id", "region", "management_origin"} {
				if !wantValues[want] {
					t.Fatalf("group_by enum %v missing %q", enum, want)
				}
			}
		}
	}
	if !foundGroupBy {
		t.Fatal("/api/v0/cloud/resources/summary missing group_by parameter")
	}
	for _, path := range []string{"/api/v0/cloud/resources/summary", "/api/v0/cloud/resource-types"} {
		getOp := paths[path].(map[string]any)["get"].(map[string]any)
		found := false
		for _, raw := range getOp["parameters"].([]any) {
			if raw.(map[string]any)["name"] == "include_catalog" {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s missing include_catalog parameter", path)
		}
	}
	if !strings.Contains(Routes, `"#/components/schemas/PaginationMetadata"`) {
		t.Fatal("/api/v0/cloud/resources missing PaginationMetadata $ref")
	}
}

func TestCloudInventoryAndDNSRecordsOpenAPICloudflareContract(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fragment string
		path     string
	}{
		{name: "inventory", fragment: Inventory, path: "/api/v0/cloud/inventory"},
		{name: "dns_records", fragment: DNSRecords, path: "/api/v0/cloud/dns-records"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			trimmed := strings.TrimSuffix(strings.TrimSpace(tc.fragment), ",")
			var paths map[string]any
			if err := json.Unmarshal([]byte("{"+trimmed+"}"), &paths); err != nil {
				t.Fatalf("%s fragment is not valid JSON: %v", tc.name, err)
			}
			entry, ok := paths[tc.path].(map[string]any)
			if !ok {
				t.Fatalf("%s missing path %q", tc.name, tc.path)
			}
			getOp := entry["get"].(map[string]any)
			params := getOp["parameters"].([]any)

			foundProvider := false
			foundAccount := false
			for _, raw := range params {
				param := raw.(map[string]any)
				switch param["name"] {
				case "provider":
					foundProvider = true
					enum := param["schema"].(map[string]any)["enum"].([]any)
					hasCF := false
					for _, v := range enum {
						if v == "cloudflare" {
							hasCF = true
						}
					}
					if !hasCF {
						t.Fatalf("%s provider enum %v missing cloudflare", tc.path, enum)
					}
				case "account_id":
					foundAccount = true
					desc, _ := param["description"].(string)
					if !strings.Contains(desc, "Cloudflare") {
						t.Fatalf("%s account_id description %q missing Cloudflare", tc.path, desc)
					}
				}
			}
			if !foundProvider || !foundAccount {
				t.Fatalf("%s missing expected parameters (provider=%v account_id=%v)", tc.path, foundProvider, foundAccount)
			}
		})
	}
}

func TestSSMHostInventoryOpenAPIIncludesPlatformFiltersAndSummary(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSuffix(strings.TrimSpace(SSMHostInventory), ",")
	var paths map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &paths); err != nil {
		t.Fatalf("SSMHostInventory fragment is not valid JSON: %v", err)
	}
	for _, path := range []string{"/api/v0/cloud/ssm-host-inventory", "/api/v0/cloud/ssm-host-inventory/summary"} {
		entry, ok := paths[path].(map[string]any)
		if !ok {
			t.Fatalf("SSMHostInventory missing path %q", path)
		}
		getOp, ok := entry["get"].(map[string]any)
		if !ok {
			t.Fatalf("%s missing get operation", path)
		}
		if scoped, _ := getOp["x-scoped-token-support"].(bool); !scoped {
			t.Errorf("%s missing x-scoped-token-support: true", path)
		}
	}
	listParams := paths["/api/v0/cloud/ssm-host-inventory"].(map[string]any)["get"].(map[string]any)["parameters"].([]any)
	seen := make(map[string]bool, len(listParams))
	for _, raw := range listParams {
		param := raw.(map[string]any)
		if name, ok := param["name"].(string); ok {
			seen[name] = true
		}
	}
	for _, want := range []string{"platform_name", "platform_version", "eol_only"} {
		if !seen[want] {
			t.Fatalf("/api/v0/cloud/ssm-host-inventory missing parameter %q", want)
		}
	}
}
