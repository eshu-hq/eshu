// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package inheritance

import (
	"testing"

	"github.com/eshu-hq/eshu-sdk/runtimecontract/codeprovenance"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestExtractInheritanceRowsImplementsHonorsResolutionMethodMetadata(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactKind: "content_entity",
			Payload: map[string]any{
				"repo_id":     "repo-go-impl",
				"entity_id":   "content-entity:iface",
				"entity_type": "Interface",
				"entity_name": "Runner",
				"file_path":   "/src/runner.go",
				"language":    "go",
				"start_line":  1,
				"end_line":    5,
			},
		},
		{
			FactKind: "content_entity",
			Payload: map[string]any{
				"repo_id":     "repo-go-impl",
				"entity_id":   "content-entity:scip-impl",
				"entity_type": "Struct",
				"entity_name": "SCIPWorker",
				"file_path":   "/src/scip_worker.go",
				"language":    "go",
				"start_line":  1,
				"end_line":    20,
				"entity_metadata": map[string]any{
					"implemented_interfaces":                   []any{"Runner"},
					"implemented_interfaces_resolution_method": codeprovenance.MethodSCIP,
				},
			},
		},
		{
			FactKind: "content_entity",
			Payload: map[string]any{
				"repo_id":     "repo-go-impl",
				"entity_id":   "content-entity:gotypes-impl",
				"entity_type": "Struct",
				"entity_name": "GoTypesWorker",
				"file_path":   "/src/gotypes_worker.go",
				"language":    "go",
				"start_line":  1,
				"end_line":    20,
				"entity_metadata": map[string]any{
					"implemented_interfaces":                   []any{"Runner"},
					"implemented_interfaces_resolution_method": codeprovenance.MethodCompilerTypeCheck,
				},
			},
		},
		{
			FactKind: "content_entity",
			Payload: map[string]any{
				"repo_id":     "repo-go-impl",
				"entity_id":   "content-entity:invalid-impl",
				"entity_type": "Struct",
				"entity_name": "InvalidWorker",
				"file_path":   "/src/invalid_worker.go",
				"language":    "go",
				"start_line":  1,
				"end_line":    20,
				"entity_metadata": map[string]any{
					"implemented_interfaces":                   []any{"Runner"},
					"implemented_interfaces_resolution_method": "bogus_method",
				},
			},
		},
		{
			FactKind: "content_entity",
			Payload: map[string]any{
				"repo_id":     "repo-go-impl",
				"entity_id":   "content-entity:unspecified-impl",
				"entity_type": "Struct",
				"entity_name": "UnspecifiedWorker",
				"file_path":   "/src/unspecified_worker.go",
				"language":    "go",
				"start_line":  1,
				"end_line":    20,
				"entity_metadata": map[string]any{
					"implemented_interfaces":                   []any{"Runner"},
					"implemented_interfaces_resolution_method": codeprovenance.MethodUnspecified,
				},
			},
		},
	}

	_, rows := ExtractRows(envelopes)
	methodsByChild := map[string]string{}
	for _, row := range rows {
		if row["relationship_type"] == "IMPLEMENTS" {
			childID, _ := row["child_entity_id"].(string)
			method, _ := row["resolution_method"].(string)
			methodsByChild[childID] = method
		}
	}

	if got, want := methodsByChild["content-entity:scip-impl"], codeprovenance.MethodSCIP; got != want {
		t.Errorf("scip-impl IMPLEMENTS resolution_method = %q, want %q", got, want)
	}
	if got, want := methodsByChild["content-entity:gotypes-impl"], codeprovenance.MethodCompilerTypeCheck; got != want {
		t.Errorf("gotypes-impl IMPLEMENTS resolution_method = %q, want %q", got, want)
	}
	if got, want := methodsByChild["content-entity:invalid-impl"], codeprovenance.MethodDeclared; got != want {
		t.Errorf("invalid-impl IMPLEMENTS resolution_method = %q, want %q", got, want)
	}
	if got, want := methodsByChild["content-entity:unspecified-impl"], codeprovenance.MethodDeclared; got != want {
		t.Errorf("unspecified-impl IMPLEMENTS resolution_method = %q, want %q", got, want)
	}
}
