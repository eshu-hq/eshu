// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudtools

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"
)

func TestToolsPreserveCloudRegistrationContract(t *testing.T) {
	t.Parallel()

	tools := append(InventoryTools(), RuntimeDriftTools()...)
	wantNames := []string{
		"list_cloud_resource_inventory",
		"list_cloud_runtime_drift_findings",
	}
	gotNames := make([]string, 0, len(tools))
	for _, tool := range tools {
		gotNames = append(gotNames, tool.Name)
	}
	if !reflect.DeepEqual(gotNames, wantNames) {
		t.Fatalf("cloud tool names = %#v, want %#v", gotNames, wantNames)
	}

	encoded, err := json.Marshal(tools)
	if err != nil {
		t.Fatalf("marshal cloud tools: %v", err)
	}
	const wantDefinitionsHash = "e2352114cd3ccf9d387e23db85a77c097785ea2e2babc9b44ef8fb04a03b365f"
	if got := fmt.Sprintf("%x", sha256.Sum256(encoded)); got != wantDefinitionsHash {
		t.Fatalf("cloud tool definitions hash = %s, want %s", got, wantDefinitionsHash)
	}
}

func TestToolsReturnIndependentDefinitions(t *testing.T) {
	t.Parallel()

	first := append(InventoryTools(), RuntimeDriftTools()...)
	second := append(InventoryTools(), RuntimeDriftTools()...)
	if len(first) == 0 || len(second) == 0 {
		t.Fatal("cloud tools are empty")
	}
	first[0] = toolcontract.ToolDefinition{Name: "mutated"}
	if second[0].Name == "mutated" {
		t.Fatal("cloud tool constructors share slice storage")
	}
	firstSchema := first[1].InputSchema.(map[string]any)
	secondSchema := second[1].InputSchema.(map[string]any)
	firstSchema["type"] = "mutated"
	if secondSchema["type"] == "mutated" {
		t.Fatal("cloud tool constructors share schema storage")
	}
}

func TestResourceToolsPreserveCloudResourceAndSummaryContract(t *testing.T) {
	t.Parallel()

	first := ResourceTools()
	second := ResourceTools()
	if len(first) != 4 || len(second) != 4 {
		t.Fatalf("len(ResourceTools()) = (%d, %d), want 4", len(first), len(second))
	}
	gotNames := []string{first[0].Name, first[1].Name, first[2].Name, first[3].Name}
	wantNames := []string{"list_cloud_resources", "count_cloud_resources", "list_cloud_resource_types", "list_cloud_resource_relationships"}
	if !reflect.DeepEqual(gotNames, wantNames) {
		t.Fatalf("ResourceTools() names = %#v, want %#v", gotNames, wantNames)
	}
	relSchema := first[3].InputSchema.(map[string]any)
	relProps := relSchema["properties"].(map[string]any)
	for _, key := range []string{"id", "direction", "relationship_type", "target_type", "account_id", "limit", "cursor"} {
		if _, ok := relProps[key]; !ok {
			t.Errorf("list_cloud_resource_relationships schema missing property %q", key)
		}
	}
	if req := relSchema["required"].([]string); !reflect.DeepEqual(req, []string{"id"}) {
		t.Fatalf("list_cloud_resource_relationships required = %#v, want [id]", req)
	}

	listProps := first[0].InputSchema.(map[string]any)["properties"].(map[string]any)
	for _, key := range []string{"provider", "resource_type", "service_kind", "state", "management_origin", "owning_repo_id", "q", "limit", "after_resource_type", "after_id"} {
		if _, ok := listProps[key]; !ok {
			t.Errorf("list_cloud_resources schema missing property %q", key)
		}
	}
	if got := listProps["q"].(map[string]any)["minLength"]; got != 3 {
		t.Fatalf("list_cloud_resources q.minLength = %v, want 3", got)
	}

	summaryProps := first[1].InputSchema.(map[string]any)["properties"].(map[string]any)
	if got := summaryProps["q"].(map[string]any)["minLength"]; got != 3 {
		t.Fatalf("count_cloud_resources q.minLength = %v, want 3", got)
	}
	groupBy := summaryProps["group_by"].(map[string]any)["enum"].([]string)
	wantGroupBy := []string{"resource_type", "provider", "service_kind", "account_id", "region", "management_origin"}
	if _, ok := summaryProps["include_catalog"]; !ok {
		t.Error("count_cloud_resources schema missing property \"include_catalog\"")
	}
	typesProps := first[2].InputSchema.(map[string]any)["properties"].(map[string]any)
	for _, key := range []string{"provider", "service_kind", "account_id", "region", "management_origin", "include_catalog", "limit", "after_provider", "after_service_kind", "after_resource_type"} {
		if _, ok := typesProps[key]; !ok {
			t.Errorf("list_cloud_resource_types schema missing property %q", key)
		}
	}
	if !reflect.DeepEqual(groupBy, wantGroupBy) {
		t.Fatalf("count_cloud_resources group_by enum = %#v, want %#v", groupBy, wantGroupBy)
	}

	first[0].InputSchema.(map[string]any)["type"] = "mutated"
	if second[0].InputSchema.(map[string]any)["type"] == "mutated" {
		t.Fatal("ResourceTools() shares schema storage across calls")
	}
}

func TestDNSRecordToolsContract(t *testing.T) {
	t.Parallel()

	first := DNSRecordTools()
	second := DNSRecordTools()
	if len(first) != 1 || len(second) != 1 {
		t.Fatalf("len(DNSRecordTools()) = (%d, %d), want 1", len(first), len(second))
	}
	if first[0].Name != "list_dns_records" {
		t.Fatalf("tool name = %q, want list_dns_records", first[0].Name)
	}
	schema := first[0].InputSchema.(map[string]any)
	props := schema["properties"].(map[string]any)
	wantProps := []string{
		"provider", "account_id", "hosted_zone_id", "hosted_zone_name",
		"record_name", "record_type", "target", "owning_repo_id",
		"limit", "cursor",
	}
	if len(props) != len(wantProps) {
		t.Fatalf("len(properties) = %d, want %d", len(props), len(wantProps))
	}
	for _, key := range wantProps {
		if _, ok := props[key]; !ok {
			t.Fatalf("list_dns_records schema missing property %q", key)
		}
	}

	first[0].Name = "mutated"
	if second[0].Name == "mutated" {
		t.Fatal("DNSRecordTools shares slice storage")
	}
	schema["type"] = "mutated"
	secondSchema := second[0].InputSchema.(map[string]any)
	if secondSchema["type"] == "mutated" {
		t.Fatal("DNSRecordTools shares schema storage")
	}
}

func TestSSMHostInventoryToolsIncludePlatformFiltersAndSummary(t *testing.T) {
	t.Parallel()

	tools := SSMHostInventoryTools()
	if len(tools) != 2 {
		t.Fatalf("len(SSMHostInventoryTools()) = %d, want 2", len(tools))
	}
	if tools[0].Name != "list_ssm_host_inventory" || tools[1].Name != "count_ssm_host_inventory" {
		t.Fatalf("SSMHostInventoryTools() names = [%q, %q]", tools[0].Name, tools[1].Name)
	}
	listProps := tools[0].InputSchema.(map[string]any)["properties"].(map[string]any)
	for _, key := range []string{"platform_name", "platform_version", "eol_only"} {
		if _, ok := listProps[key]; !ok {
			t.Fatalf("list_ssm_host_inventory missing property %q", key)
		}
	}
	summaryProps := tools[1].InputSchema.(map[string]any)["properties"].(map[string]any)
	for _, key := range []string{"group_by", "platform_name", "platform_version", "eol_only", "offset"} {
		if _, ok := summaryProps[key]; !ok {
			t.Fatalf("count_ssm_host_inventory missing property %q", key)
		}
	}
}
