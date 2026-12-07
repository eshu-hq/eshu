// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import "testing"

func TestSearchContentToolsAdvertiseMaxOffset(t *testing.T) {
	t.Parallel()

	for _, tool := range contentTools() {
		if tool.Name != "search_file_content" && tool.Name != "search_entity_content" {
			continue
		}
		schema, ok := tool.InputSchema.(map[string]any)
		if !ok {
			t.Fatalf("%s InputSchema type = %T, want map", tool.Name, tool.InputSchema)
		}
		properties, ok := schema["properties"].(map[string]any)
		if !ok {
			t.Fatalf("%s properties type = %T, want map", tool.Name, schema["properties"])
		}
		offset, ok := properties["offset"].(map[string]any)
		if !ok {
			t.Fatalf("%s offset schema type = %T, want map", tool.Name, properties["offset"])
		}
		if got, want := offset["maximum"], 10000; got != want {
			t.Fatalf("%s offset maximum = %#v, want %#v", tool.Name, got, want)
		}
	}
}

func TestSearchContentToolsDoNotAdvertiseUnsupportedFilters(t *testing.T) {
	t.Parallel()

	unsupported := []string{"languages", "artifact_types", "template_dialects", "iac_relevant", "entity_types"}
	for _, tool := range contentTools() {
		if tool.Name != "search_file_content" && tool.Name != "search_entity_content" {
			continue
		}
		schema, ok := tool.InputSchema.(map[string]any)
		if !ok {
			t.Fatalf("%s InputSchema type = %T, want map", tool.Name, tool.InputSchema)
		}
		properties, ok := schema["properties"].(map[string]any)
		if !ok {
			t.Fatalf("%s properties type = %T, want map", tool.Name, schema["properties"])
		}
		for _, field := range unsupported {
			if _, ok := properties[field]; ok {
				t.Fatalf("%s advertises unsupported filter %s", tool.Name, field)
			}
		}
	}
}

func TestEvidenceCitationToolAdvertisesInputHandleCap(t *testing.T) {
	t.Parallel()

	var tool *ToolDefinition
	for _, candidate := range contentTools() {
		if candidate.Name == "build_evidence_citation_packet" {
			tool = &candidate
			break
		}
	}
	if tool == nil {
		t.Fatal("build_evidence_citation_packet tool is not registered")
	}
	schema, ok := tool.InputSchema.(map[string]any)
	if !ok {
		t.Fatalf("InputSchema type = %T, want map", tool.InputSchema)
	}
	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("properties type = %T, want map", schema["properties"])
	}
	handles, ok := properties["handles"].(map[string]any)
	if !ok {
		t.Fatalf("handles schema type = %T, want map", properties["handles"])
	}
	if got, want := handles["maxItems"], 500; got != want {
		t.Fatalf("handles.maxItems = %#v, want %#v", got, want)
	}
}

// TestEvidenceCitationToolHandlesItemsClosed pins the handles[] item
// object (#11766 review, PR #12278): content.Route forwards handles
// verbatim to POST /api/v0/evidence/citations, whose handler
// strict-decodes []evidence.EvidenceCitationHandle
// (querycontract/evidence/citation_handle.go), so an undeclared key
// inside a handle answers 400. The published items object must
// declare additionalProperties:false with exactly the nine decoded
// handle fields, including confidence, which an earlier schema
// omitted while the handler accepts it.
func TestEvidenceCitationToolHandlesItemsClosed(t *testing.T) {
	t.Parallel()

	var tool *ToolDefinition
	for _, candidate := range contentTools() {
		if candidate.Name == "build_evidence_citation_packet" {
			tool = &candidate
			break
		}
	}
	if tool == nil {
		t.Fatal("build_evidence_citation_packet tool is not registered")
	}
	schema, ok := tool.InputSchema.(map[string]any)
	if !ok {
		t.Fatalf("InputSchema type = %T, want map", tool.InputSchema)
	}
	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("properties type = %T, want map", schema["properties"])
	}
	handles, ok := properties["handles"].(map[string]any)
	if !ok {
		t.Fatalf("handles schema type = %T, want map", properties["handles"])
	}
	items, ok := handles["items"].(map[string]any)
	if !ok {
		t.Fatalf("handles items type = %T, want map", handles["items"])
	}
	if got := items["additionalProperties"]; got != false {
		t.Errorf("handles items additionalProperties = %#v, want false (handler strict-decodes []EvidenceCitationHandle)", got)
	}
	itemProps, ok := items["properties"].(map[string]any)
	if !ok {
		t.Fatalf("handles items properties type = %T, want map", items["properties"])
	}
	for _, want := range []string{"kind", "repo_id", "relative_path", "entity_id", "evidence_family", "reason", "start_line", "end_line", "confidence"} {
		if _, ok := itemProps[want]; !ok {
			t.Errorf("handles items missing property %q (EvidenceCitationHandle field)", want)
		}
	}
	if got, want := len(itemProps), 9; got != want {
		t.Errorf("handles items property count = %d, want %d (exactly the EvidenceCitationHandle fields)", got, want)
	}
	if confidence, ok := itemProps["confidence"].(map[string]any); ok {
		if got := confidence["type"]; got != "number" {
			t.Errorf("handles items confidence type = %#v, want number (EvidenceCitationHandle.Confidence float64)", got)
		}
	}
}

func TestSearchFileContentAdvertisesGroupByAndOrder(t *testing.T) {
	t.Parallel()

	var tool *ToolDefinition
	for _, candidate := range contentTools() {
		if candidate.Name == "search_file_content" {
			tool = &candidate
			break
		}
	}
	if tool == nil {
		t.Fatal("search_file_content tool is not registered")
	}
	schema := tool.InputSchema.(map[string]any)
	props := schema["properties"].(map[string]any)
	groupBy, ok := props["group_by"].(map[string]any)
	if !ok {
		t.Fatal("search_file_content missing group_by property")
	}
	if groupBy["type"] != "string" {
		t.Errorf("group_by type = %#v, want string", groupBy["type"])
	}
	order, ok := props["order"].(map[string]any)
	if !ok {
		t.Fatal("search_file_content missing order property")
	}
	if order["type"] != "string" || order["default"] != "ordered" {
		t.Errorf("order schema = %#v, want type=string default=ordered", order)
	}
}
