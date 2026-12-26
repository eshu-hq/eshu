// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package call

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

func TestExtractCodeCallRowsResolvesGoMethodReturnReceiverChain(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactKind: "repository",
			Payload: map[string]any{
				"repo_id": "repo-go",
			},
		},
		{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-go",
				"relative_path": "internal/terraform/node.go",
				"parsed_file_data": map[string]any{
					"path": "internal/terraform/node.go",
					"functions": []any{
						map[string]any{"name": "Execute", "line_number": 20, "end_line": 70, "uid": "content-entity:execute"},
					},
					"function_calls": []any{
						map[string]any{
							"name":                      "GetActionInstance",
							"full_name":                 "ctx.Actions().GetActionInstance",
							"line_number":               40,
							"lang":                      "go",
							"chain_receiver_identifier": "ctx",
							"chain_receiver_method":     "Actions",
							"chain_receiver_obj_type":   "BuiltinEvalContext",
						},
					},
				},
			},
		},
		{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-go",
				"relative_path": "internal/terraform/eval_context_builtin.go",
				"parsed_file_data": map[string]any{
					"path": "internal/terraform/eval_context_builtin.go",
					"functions": []any{
						map[string]any{
							"name":          "Actions",
							"class_context": "BuiltinEvalContext",
							"return_type":   "Actions",
							"line_number":   665,
							"end_line":      667,
							"uid":           "content-entity:builtin-actions",
						},
					},
				},
			},
		},
		{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-go",
				"relative_path": "internal/actions/actions.go",
				"parsed_file_data": map[string]any{
					"path": "internal/actions/actions.go",
					"functions": []any{
						map[string]any{
							"name":          "GetActionInstance",
							"class_context": "Actions",
							"line_number":   49,
							"end_line":      60,
							"uid":           "content-entity:get-action-instance",
						},
					},
				},
			},
		},
		{
			FactKind: "repository",
			Payload: map[string]any{
				"repo_id": "repo-other",
			},
		},
		{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-other",
				"relative_path": "internal/terraform/eval_context_builtin.go",
				"parsed_file_data": map[string]any{
					"path": "internal/terraform/eval_context_builtin.go",
					"functions": []any{
						map[string]any{
							"name":          "Actions",
							"class_context": "BuiltinEvalContext",
							"return_type":   "Widget",
							"line_number":   665,
							"end_line":      667,
							"uid":           "content-entity:other-actions",
						},
					},
				},
			},
		},
	}

	_, rows := ExtractRows(envelopes)
	assertCodeCallRow(t, rows, "content-entity:execute", "content-entity:get-action-instance")
}

func TestExtractCodeCallRowsResolvesGoInterfaceConcreteAssignmentReturnChain(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	callerPath := filepath.Join(repoRoot, "internal", "terraform", "node.go")
	contextPath := filepath.Join(repoRoot, "internal", "terraform", "eval_context_builtin.go")
	actionsPath := filepath.Join(repoRoot, "internal", "actions", "actions.go")
	for _, path := range []string{callerPath, contextPath, actionsPath} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("MkdirAll(%q) error = %v, want nil", filepath.Dir(path), err)
		}
	}
	if err := os.WriteFile(callerPath, []byte(`package terraform

type EvalContext interface {
	Actions() *Actions
}

func Execute() {
	var ctx EvalContext = &BuiltinEvalContext{}
	ctx.Actions().GetActionInstance()
}
`), 0o600); err != nil {
		t.Fatalf("WriteFile(%q) error = %v, want nil", callerPath, err)
	}
	if err := os.WriteFile(contextPath, []byte(`package terraform

type BuiltinEvalContext struct{}
type Actions struct{}

func (ctx *BuiltinEvalContext) Actions() *Actions {
	return &Actions{}
}
`), 0o600); err != nil {
		t.Fatalf("WriteFile(%q) error = %v, want nil", contextPath, err)
	}
	if err := os.WriteFile(actionsPath, []byte(`package actions

type Actions struct{}

func (a *Actions) GetActionInstance() {}
`), 0o600); err != nil {
		t.Fatalf("WriteFile(%q) error = %v, want nil", actionsPath, err)
	}

	engine := newRecordedParserEngine(t)
	callerPayload, err := engine.ParsePath(repoRoot, callerPath, false, recordedParseOptions{})
	if err != nil {
		t.Fatalf("ParsePath(%q) error = %v, want nil", callerPath, err)
	}
	contextPayload, err := engine.ParsePath(repoRoot, contextPath, false, recordedParseOptions{})
	if err != nil {
		t.Fatalf("ParsePath(%q) error = %v, want nil", contextPath, err)
	}
	actionsPayload, err := engine.ParsePath(repoRoot, actionsPath, false, recordedParseOptions{})
	if err != nil {
		t.Fatalf("ParsePath(%q) error = %v, want nil", actionsPath, err)
	}
	for _, function := range callerPayload["functions"].([]map[string]any) {
		if name, _ := function["name"].(string); name == "Execute" {
			function["uid"] = "content-entity:execute"
		}
	}
	for _, function := range contextPayload["functions"].([]map[string]any) {
		if name, _ := function["name"].(string); name == "Actions" {
			function["uid"] = "content-entity:builtin-actions"
		}
	}
	for _, function := range actionsPayload["functions"].([]map[string]any) {
		if name, _ := function["name"].(string); name == "GetActionInstance" {
			function["uid"] = "content-entity:get-action-instance"
		}
	}

	envelopes := []facts.Envelope{
		{
			FactKind: "repository",
			Payload: map[string]any{
				"repo_id": "repo-go",
			},
		},
		{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":          "repo-go",
				"relative_path":    "internal/terraform/node.go",
				"parsed_file_data": callerPayload,
			},
		},
		{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":          "repo-go",
				"relative_path":    "internal/terraform/eval_context_builtin.go",
				"parsed_file_data": contextPayload,
			},
		},
		{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":          "repo-go",
				"relative_path":    "internal/actions/actions.go",
				"parsed_file_data": actionsPayload,
			},
		},
	}

	_, rows := ExtractRows(envelopes)
	assertCodeCallRow(t, rows, "content-entity:execute", "content-entity:get-action-instance")
	assertGoInterfaceReceiverChainGolden(t, rows)
}

func TestExtractCodeCallRowsSkipsGoMethodReturnChainWithoutReceiverTypeProof(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactKind: "repository",
			Payload: map[string]any{
				"repo_id": "repo-go",
			},
		},
		{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-go",
				"relative_path": "internal/terraform/node.go",
				"parsed_file_data": map[string]any{
					"path": "internal/terraform/node.go",
					"functions": []any{
						map[string]any{"name": "Execute", "line_number": 20, "end_line": 70, "uid": "content-entity:execute"},
					},
					"function_calls": []any{
						map[string]any{
							"name":        "GetActionInstance",
							"full_name":   "external.Actions().GetActionInstance",
							"line_number": 40,
							"lang":        "go",
						},
					},
				},
			},
		},
		{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-go",
				"relative_path": "internal/terraform/eval_context_builtin.go",
				"parsed_file_data": map[string]any{
					"path": "internal/terraform/eval_context_builtin.go",
					"functions": []any{
						map[string]any{
							"name":          "Actions",
							"class_context": "BuiltinEvalContext",
							"return_type":   "Actions",
							"line_number":   665,
							"end_line":      667,
							"uid":           "content-entity:builtin-actions",
						},
					},
				},
			},
		},
		{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-go",
				"relative_path": "internal/actions/actions.go",
				"parsed_file_data": map[string]any{
					"path": "internal/actions/actions.go",
					"functions": []any{
						map[string]any{
							"name":          "GetActionInstance",
							"class_context": "Actions",
							"line_number":   49,
							"end_line":      60,
							"uid":           "content-entity:get-action-instance",
						},
					},
				},
			},
		},
	}

	_, rows := ExtractRows(envelopes)
	if len(rows) != 0 {
		t.Fatalf("rows = %#v, want no unproven method-return chain edge", rows)
	}
}

func TestExtractCodeCallRowsResolvesGoPackageQualifiedConstructor(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	callerPath := filepath.Join(repoRoot, "internal", "terraform", "context_walk.go")
	calleePath := filepath.Join(repoRoot, "internal", "actions", "actions.go")
	if err := os.MkdirAll(filepath.Dir(callerPath), 0o700); err != nil {
		t.Fatalf("MkdirAll(%q) error = %v, want nil", filepath.Dir(callerPath), err)
	}
	if err := os.MkdirAll(filepath.Dir(calleePath), 0o700); err != nil {
		t.Fatalf("MkdirAll(%q) error = %v, want nil", filepath.Dir(calleePath), err)
	}
	if err := os.WriteFile(callerPath, []byte(`package terraform

import acts "github.com/hashicorp/terraform/internal/actions"

func configureContext() {
	_ = acts.NewActions()
}
`), 0o600); err != nil {
		t.Fatalf("WriteFile(%q) error = %v, want nil", callerPath, err)
	}
	if err := os.WriteFile(calleePath, []byte(`package actions

type Actions struct{}

func NewActions() *Actions {
	return &Actions{}
}
`), 0o600); err != nil {
		t.Fatalf("WriteFile(%q) error = %v, want nil", calleePath, err)
	}

	engine := newRecordedParserEngine(t)
	callerPayload, err := engine.ParsePath(repoRoot, callerPath, false, recordedParseOptions{})
	if err != nil {
		t.Fatalf("ParsePath(%q) error = %v, want nil", callerPath, err)
	}
	calleePayload, err := engine.ParsePath(repoRoot, calleePath, false, recordedParseOptions{})
	if err != nil {
		t.Fatalf("ParsePath(%q) error = %v, want nil", calleePath, err)
	}
	for _, function := range callerPayload["functions"].([]map[string]any) {
		if name, _ := function["name"].(string); name == "configureContext" {
			function["uid"] = "content-entity:configure-context"
		}
	}
	for _, function := range calleePayload["functions"].([]map[string]any) {
		if name, _ := function["name"].(string); name == "NewActions" {
			function["uid"] = "content-entity:new-actions"
		}
	}

	envelopes := []facts.Envelope{
		{
			FactKind: "repository",
			Payload: map[string]any{
				"repo_id": "repo-go",
			},
		},
		{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":          "repo-go",
				"relative_path":    "internal/terraform/context_walk.go",
				"parsed_file_data": callerPayload,
			},
		},
		{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":          "repo-go",
				"relative_path":    "internal/actions/actions.go",
				"parsed_file_data": calleePayload,
			},
		},
	}

	_, rows := ExtractRows(envelopes)
	assertCodeCallRow(t, rows, "content-entity:configure-context", "content-entity:new-actions")
}

type goGoldenGraph struct {
	SchemaVersion string         `json:"schema_version"`
	Nodes         []goGoldenNode `json:"nodes"`
	Edges         []goGoldenEdge `json:"edges"`
}

type goGoldenNode struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
	Path string `json:"path,omitempty"`
	Line int    `json:"line,omitempty"`
}

type goGoldenEdge struct {
	SourceID string `json:"source_id"`
	TargetID string `json:"target_id"`
	Type     string `json:"type"`
}

const goGoldenGraphSchemaVersion = "parser_golden_graph.v1"

func assertGoInterfaceReceiverChainGolden(t *testing.T, rows []map[string]any) {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join("testdata", "go_interface_receiver_chain.json"))
	if err != nil {
		t.Fatalf("ReadFile(go_interface_receiver_chain.json) error = %v, want nil", err)
	}
	var want goGoldenGraph
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatalf("Unmarshal(go_interface_receiver_chain.json) error = %v, want nil", err)
	}
	if want.SchemaVersion != goGoldenGraphSchemaVersion {
		t.Fatalf("go_interface_receiver_chain.json schema_version = %q, want %q", want.SchemaVersion, goGoldenGraphSchemaVersion)
	}
	seenNodes := make(map[string]struct{}, len(want.Nodes))
	for _, n := range want.Nodes {
		if n.ID == "" {
			t.Fatalf("go_interface_receiver_chain.json node missing id: %+v", n)
		}
		if _, dup := seenNodes[n.ID]; dup {
			t.Fatalf("go_interface_receiver_chain.json duplicate node id %q", n.ID)
		}
		seenNodes[n.ID] = struct{}{}
	}
	got := goGoldenGraph{
		SchemaVersion: goGoldenGraphSchemaVersion,
		Nodes: []goGoldenNode{
			{
				ID:   "content-entity:execute",
				Kind: "function",
				Name: "Execute",
				Path: "internal/terraform/node.go",
				Line: 7,
			},
			{
				ID:   "content-entity:get-action-instance",
				Kind: "function",
				Name: "GetActionInstance",
				Path: "internal/actions/actions.go",
				Line: 5,
			},
		},
		Edges: goInterfaceReceiverChainGoldenEdges(rows),
	}
	// Compare both nodes and edges deterministically (order-pinned) after schema
	// and duplicate-ID validation above.
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Go interface receiver chain golden drift:\ngot  = %#v\nwant = %#v", got, want)
	}
}

func goInterfaceReceiverChainGoldenEdges(rows []map[string]any) []goGoldenEdge {
	edges := make([]goGoldenEdge, 0, 1)
	for _, row := range rows {
		if payloadcore.AnyToString(row["caller_entity_id"]) != "content-entity:execute" ||
			payloadcore.AnyToString(row["callee_entity_id"]) != "content-entity:get-action-instance" {
			continue
		}
		relationshipType := payloadcore.AnyToString(row["relationship_type"])
		if relationshipType == "" {
			relationshipType = "CALLS"
		}
		edges = append(edges, goGoldenEdge{
			SourceID: "content-entity:execute",
			TargetID: "content-entity:get-action-instance",
			Type:     relationshipType,
		})
	}
	return edges
}
