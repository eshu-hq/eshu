// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ecosystemtools

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func TestToolsPreserveEcosystemRegistrationContract(t *testing.T) {
	t.Parallel()

	tools := Tools()
	wantNames := []string{
		"get_ecosystem_overview",
		"get_graph_summary_packet",
		"investigate_contract_impact",
		"trace_deployment_chain",
		"investigate_deployment_config",
		"find_blast_radius",
		"find_infra_resources",
		"investigate_resource",
		"analyze_infra_relationships",
		"get_repo_summary",
		"get_repo_context",
		"get_relationship_evidence",
		"analyze_pre_change_impact",
		"plan_developer_change",
		"list_package_registry_packages",
		"list_package_registry_versions",
		"get_repo_story",
		"get_repository_coverage",
		"trace_resource_to_code",
		"explain_dependency_path",
		"find_change_surface",
		"investigate_change_surface",
		"compare_environments",
	}
	requireEcosystemToolNames(t, tools, wantNames)
	for i, tool := range tools {
		requireEcosystemSchemaTypes(t, fmt.Sprintf("tool %d (%s)", i, tool.Name), tool.InputSchema)
	}

	encoded := marshalEcosystemDefinitions(t, tools)
	// Length reflects the additionalProperties:false marker closing
	// explain_dependency_path (#11766; previously true for the mcp#80
	// in-tree twin) and the get_relationship_evidence note that a
	// resolved_id from a retention-removed generation answers not found
	// (#10823).
	if got, want := len(encoded), 24269; got != want {
		t.Fatalf("serialized ecosystem definitions length = %d, want %d", got, want)
	}
	// Hash of the serialized registry; changes whenever a tool is added or
	// a schema changes (here: additionalProperties:false closing
	// explain_dependency_path, #11766, and the get_relationship_evidence
	// description note, #10823).
	const wantDefinitionsHash = "e86f8540911f61c3ae1d479e9fff2b14f502e8c2bdf506b2e9b4d2bc45a0f5b9"
	if got := fmt.Sprintf("%x", sha256.Sum256(encoded)); got != wantDefinitionsHash {
		t.Fatalf("ecosystem definitions hash = %s, want %s", got, wantDefinitionsHash)
	}
}

// TestExplainDependencyPathSchemaClosed proves the explain_dependency_path
// input schema no longer advertises additionalProperties:true: the handler
// strict-decodes through querycontract.ReadJSON, so an undeclared key
// forwarded by the dispatcher answers 400 (#11766 review). The schema must
// declare the object closed.
func TestExplainDependencyPathSchemaClosed(t *testing.T) {
	t.Parallel()

	for _, tool := range Tools() {
		if tool.Name != "explain_dependency_path" {
			continue
		}
		schema, ok := tool.InputSchema.(map[string]any)
		if !ok {
			t.Fatalf("explain_dependency_path schema type = %T, want map[string]any", tool.InputSchema)
		}
		if got := schema["additionalProperties"]; got != false {
			t.Fatalf("explain_dependency_path additionalProperties = %#v, want false (closed object)", got)
		}
		return
	}
	t.Fatal("explain_dependency_path not registered")
}

func TestToolsReturnIndependentDefinitions(t *testing.T) {
	t.Parallel()

	first := Tools()
	second := Tools()
	encodedSecond := marshalEcosystemDefinitions(t, second)

	for i := range first {
		first[i].Name = "mutated"
		mutateEcosystemSchema(first[i].InputSchema)
	}
	if got := marshalEcosystemDefinitions(t, second); !bytes.Equal(got, encodedSecond) {
		t.Fatal("ecosystem constructors share slice or nested schema storage across calls")
	}
}

func TestToolsKeepSiblingDefinitionsIndependent(t *testing.T) {
	t.Parallel()

	count := len(Tools())
	for mutatedIndex := 0; mutatedIndex < count; mutatedIndex++ {
		tools := Tools()
		before := make([][]byte, len(tools))
		for i := range tools {
			before[i] = marshalEcosystemDefinition(t, tools[i])
		}

		tools[mutatedIndex].Name = "mutated"
		mutateEcosystemSchema(tools[mutatedIndex].InputSchema)
		for siblingIndex := range tools {
			if siblingIndex == mutatedIndex {
				continue
			}
			if got := marshalEcosystemDefinition(t, tools[siblingIndex]); !bytes.Equal(got, before[siblingIndex]) {
				t.Fatalf("ecosystem tool %d mutation changed sibling %d", mutatedIndex, siblingIndex)
			}
		}
	}
}

func requireEcosystemToolNames(
	t *testing.T,
	tools []toolcontract.ToolDefinition,
	wantNames []string,
) {
	t.Helper()

	if got, want := len(tools), len(wantNames); got != want {
		t.Fatalf("ecosystem tool count = %d, want %d", got, want)
	}
	for i, want := range wantNames {
		if got := tools[i].Name; got != want {
			t.Fatalf("ecosystem tool %d name = %q, want %q", i, got, want)
		}
	}
}

func requireEcosystemSchemaTypes(t *testing.T, path string, value any) {
	t.Helper()

	schema, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("%s schema type = %T, want map[string]any", path, value)
	}
	requireEcosystemSchemaValueTypes(t, path, schema)

	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("%s properties type = %T, want map[string]any", path, schema["properties"])
	}
	for name, property := range properties {
		if _, ok := property.(map[string]any); !ok {
			t.Fatalf("%s property %q type = %T, want map[string]any", path, name, property)
		}
	}
	if required, present := schema["required"]; present {
		if _, ok := required.([]string); !ok {
			t.Fatalf("%s required type = %T, want []string", path, required)
		}
	}
}

func requireEcosystemSchemaValueTypes(t *testing.T, path string, value any) {
	t.Helper()

	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			requireEcosystemSchemaValueTypes(t, path+"."+key, child)
		}
	case []string, string, bool, int:
		return
	default:
		t.Fatalf("%s value type = %T, want MCP schema map, []string, string, bool, or int", path, value)
	}
}

func mutateEcosystemSchema(value any) {
	switch typed := value.(type) {
	case map[string]any:
		for _, child := range typed {
			mutateEcosystemSchema(child)
		}
		typed["__mutation__"] = true
	case []any:
		for i := range typed {
			mutateEcosystemSchema(typed[i])
		}
		if len(typed) > 0 {
			typed[0] = "mutated"
		}
	case []string:
		if len(typed) > 0 {
			typed[0] = "mutated"
		}
	}
}

func marshalEcosystemDefinitions(t *testing.T, tools []toolcontract.ToolDefinition) []byte {
	t.Helper()

	encoded, err := json.Marshal(tools)
	if err != nil {
		t.Fatalf("marshal ecosystem definitions: %v", err)
	}
	return encoded
}

func marshalEcosystemDefinition(t *testing.T, tool toolcontract.ToolDefinition) []byte {
	t.Helper()

	encoded, err := json.Marshal(tool)
	if err != nil {
		t.Fatalf("marshal ecosystem definition: %v", err)
	}
	return encoded
}

// TestRepoStoryEvidenceDetailDescriptionNamesFamilies proves the get_repo_story
// evidence_detail description names every row family handles projects (#10605).
// Ranging over querycontract.RepoStoryHandleListFamilies means a family added
// to the list cannot ship undescribed on the MCP surface; keep the list in
// step with the families the shaper projects.
func TestRepoStoryEvidenceDetailDescriptionNamesFamilies(t *testing.T) {
	t.Parallel()

	tools := Tools()
	var story *toolcontract.ToolDefinition
	for i := range tools {
		if tools[i].Name == "get_repo_story" {
			story = &tools[i]
			break
		}
	}
	if story == nil {
		t.Fatal("get_repo_story not registered, want the story tool present")
	}
	schema, ok := story.InputSchema.(map[string]any)
	if !ok {
		t.Fatalf("get_repo_story schema type = %T, want map[string]any", story.InputSchema)
	}
	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("get_repo_story properties type = %T, want map[string]any", schema["properties"])
	}
	detail, ok := properties["evidence_detail"].(map[string]any)
	if !ok {
		t.Fatalf("get_repo_story evidence_detail type = %T, want map[string]any", properties["evidence_detail"])
	}
	description, _ := detail["description"].(string)
	for _, family := range querycontract.RepoStoryHandleListFamilies() {
		if !strings.Contains(description, family) {
			t.Fatalf("get_repo_story evidence_detail description missing handles family %q", family)
		}
	}
}

// TestRepoContextEvidenceDetailDescriptionNamesFamilies proves the
// get_repo_context evidence_detail description names every row family handles
// projects (#10654). Ranging over querycontract.RepoContextHandleListFamilies
// means a family added to the list cannot ship undescribed on the MCP
// surface; keep the list in step with the families the shaper projects.
func TestRepoContextEvidenceDetailDescriptionNamesFamilies(t *testing.T) {
	t.Parallel()

	tools := Tools()
	var repoCtx *toolcontract.ToolDefinition
	for i := range tools {
		if tools[i].Name == "get_repo_context" {
			repoCtx = &tools[i]
			break
		}
	}
	if repoCtx == nil {
		t.Fatal("get_repo_context not registered, want the context tool present")
	}
	schema, ok := repoCtx.InputSchema.(map[string]any)
	if !ok {
		t.Fatalf("get_repo_context schema type = %T, want map[string]any", repoCtx.InputSchema)
	}
	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("get_repo_context properties type = %T, want map[string]any", schema["properties"])
	}
	detail, ok := properties["evidence_detail"].(map[string]any)
	if !ok {
		t.Fatalf("get_repo_context evidence_detail type = %T, want map[string]any", properties["evidence_detail"])
	}
	description, _ := detail["description"].(string)
	for _, family := range querycontract.RepoContextHandleListFamilies() {
		if !strings.Contains(description, family) {
			t.Fatalf("get_repo_context evidence_detail description missing handles family %q", family)
		}
	}
}
