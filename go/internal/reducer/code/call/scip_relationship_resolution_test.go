// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package call

import (
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu-sdk/runtimecontract/codeprovenance"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/call/shared"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	canonicalnode "github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"
)

func TestSCIPCodeCallRowsHonorRelationshipTypeAndDedupParity(t *testing.T) {
	t.Parallel()

	callerPath := "/repo/app/main.go"
	calleePath := "/repo/app/service.go"
	envelopes := []facts.Envelope{
		{FactKind: "file", Payload: map[string]any{
			"repo_id":       "repo-scip-rel",
			"relative_path": "app/main.go",
			"parsed_file_data": map[string]any{
				"path": callerPath,
				"functions": []any{
					map[string]any{"name": "main", "line_number": 1, "end_line": 10, "uid": "uid:main"},
				},
				"function_calls_scip": []any{
					map[string]any{
						"caller_file":       callerPath,
						"caller_line":       1,
						"callee_file":       calleePath,
						"callee_line":       1,
						"ref_line":          5,
						"relationship_type": "CALLS",
						"resolution_method": "scip",
					},
					map[string]any{
						"caller_file":       callerPath,
						"caller_line":       1,
						"callee_file":       calleePath,
						"callee_line":       1,
						"ref_line":          5,
						"relationship_type": "REFERENCES",
						"resolution_method": "scip",
					},
				},
			},
		}},
		{FactKind: "file", Payload: map[string]any{
			"repo_id":       "repo-scip-rel",
			"relative_path": "app/service.go",
			"parsed_file_data": map[string]any{
				"path": calleePath,
				"functions": []any{
					map[string]any{"name": "Serve", "line_number": 1, "end_line": 10, "uid": "uid:serve"},
				},
			},
		}},
	}

	_, rows := ExtractRows(envelopes)
	if len(rows) != 2 {
		t.Fatalf("len(rows) = %d, want 2 (CALLS and REFERENCES on same ref_line must not collide); rows=%#v", len(rows), rows)
	}

	seenRel := map[string]string{}
	for _, row := range rows {
		relType := payloadcore.AnyToString(row["relationship_type"])
		if relType == "" {
			relType = "CALLS"
		}
		seenRel[relType] = payloadcore.AnyToString(row["resolution_method"])
	}
	if got := seenRel["CALLS"]; got != codeprovenance.MethodSCIP {
		t.Errorf("CALLS resolution_method = %q, want %q", got, codeprovenance.MethodSCIP)
	}
	if got := seenRel["REFERENCES"]; got != codeprovenance.MethodSCIP {
		t.Errorf("REFERENCES resolution_method = %q, want %q", got, codeprovenance.MethodSCIP)
	}
}

func TestSCIPCodeCallRowsHonorExplicitValidResolutionMethodOverSymbolFallback(t *testing.T) {
	t.Parallel()

	callerPath := "/repo/app/main.go"
	calleePath := "/repo/app/worker.go"
	sym := "scip-go gomod example.com/app v0.0.0 app/Run()."
	envelopes := []facts.Envelope{
		{FactKind: "file", Payload: map[string]any{
			"repo_id":       "repo-gotypes",
			"relative_path": "app/main.go",
			"parsed_file_data": map[string]any{
				"path": callerPath,
				"functions": []any{
					map[string]any{"name": "main", "line_number": 1, "end_line": 15, "uid": "uid:main"},
				},
				"function_calls_scip": []any{
					// Direct file:line match with explicit compiler_type_check method (go/types).
					map[string]any{
						"caller_file":       callerPath,
						"caller_line":       1,
						"callee_file":       calleePath,
						"callee_line":       1,
						"ref_line":          4,
						"relationship_type": "CALLS",
						"resolution_method": codeprovenance.MethodCompilerTypeCheck,
					},
					// Symbol fallback match with explicit compiler_type_check method must NOT be overwritten to scip.
					map[string]any{
						"caller_file":       callerPath,
						"caller_line":       1,
						"callee_symbol":     sym,
						"ref_line":          6,
						"relationship_type": "REFERENCES",
						"resolution_method": codeprovenance.MethodCompilerTypeCheck,
					},
					// Invalid resolution_method must fall back safely to scip.
					map[string]any{
						"caller_file":       callerPath,
						"caller_line":       1,
						"callee_file":       calleePath,
						"callee_line":       1,
						"ref_line":          8,
						"relationship_type": "CALLS",
						"resolution_method": "not_a_real_method",
					},
					// MethodUnspecified is valid for readers but unclassified; fresh rows must default to scip.
					map[string]any{
						"caller_file":       callerPath,
						"caller_line":       1,
						"callee_file":       calleePath,
						"callee_line":       1,
						"ref_line":          10,
						"relationship_type": "CALLS",
						"resolution_method": codeprovenance.MethodUnspecified,
					},
					// Direct file:line match with explicit declared method (historical go/types compatibility).
					map[string]any{
						"caller_file":       callerPath,
						"caller_line":       1,
						"callee_file":       calleePath,
						"callee_line":       1,
						"ref_line":          12,
						"relationship_type": "CALLS",
						"resolution_method": codeprovenance.MethodDeclared,
					},
					// Symbol fallback match with explicit declared method must survive without SCIP overwrite.
					map[string]any{
						"caller_file":       callerPath,
						"caller_line":       1,
						"callee_symbol":     sym,
						"ref_line":          14,
						"relationship_type": "CALLS",
						"resolution_method": codeprovenance.MethodDeclared,
					},
				},
			},
		}},
		{FactKind: "file", Payload: map[string]any{
			"repo_id":       "repo-gotypes",
			"relative_path": "app/worker.go",
			"parsed_file_data": map[string]any{
				"path": calleePath,
				"functions": []any{
					map[string]any{
						"name":        "Run",
						"line_number": 1,
						"end_line":    10,
						"uid":         "uid:run",
						"scip_symbol": sym,
					},
				},
			},
		}},
	}

	_, rows := ExtractRows(envelopes)
	if len(rows) != 6 {
		t.Fatalf("len(rows) = %d, want 6; rows=%#v", len(rows), rows)
	}

	byRefLine := map[int]map[string]any{}
	for _, row := range rows {
		byRefLine[shared.PayloadInt(row["ref_line"])] = row
	}

	if got := payloadcore.AnyToString(byRefLine[4]["resolution_method"]); got != codeprovenance.MethodCompilerTypeCheck {
		t.Errorf("line 4 resolution_method = %q, want %q", got, codeprovenance.MethodCompilerTypeCheck)
	}
	if got := payloadcore.AnyToString(byRefLine[6]["resolution_method"]); got != codeprovenance.MethodCompilerTypeCheck {
		t.Errorf("line 6 (symbol fallback) resolution_method = %q, want %q", got, codeprovenance.MethodCompilerTypeCheck)
	}
	if got := payloadcore.AnyToString(byRefLine[6]["relationship_type"]); got != "REFERENCES" {
		t.Errorf("line 6 relationship_type = %q, want REFERENCES", got)
	}
	if got := payloadcore.AnyToString(byRefLine[8]["resolution_method"]); got != codeprovenance.MethodSCIP {
		t.Errorf("line 8 (invalid method fallback) resolution_method = %q, want %q", got, codeprovenance.MethodSCIP)
	}
	if got := payloadcore.AnyToString(byRefLine[10]["resolution_method"]); got != codeprovenance.MethodSCIP {
		t.Errorf("line 10 (unspecified method fallback) resolution_method = %q, want %q", got, codeprovenance.MethodSCIP)
	}
	if got := payloadcore.AnyToString(byRefLine[12]["resolution_method"]); got != codeprovenance.MethodDeclared {
		t.Errorf("line 12 (explicit declared direct) resolution_method = %q, want %q", got, codeprovenance.MethodDeclared)
	}
	if got := payloadcore.AnyToString(byRefLine[14]["resolution_method"]); got != codeprovenance.MethodDeclared {
		t.Errorf("line 14 (explicit declared symbol fallback) resolution_method = %q, want %q", got, codeprovenance.MethodDeclared)
	}
}

func BenchmarkExtractSCIPCodeCallRows(b *testing.B) {
	const fileCount = 50
	const edgesPerFile = 20
	envelopes := make([]facts.Envelope, 0, fileCount)
	for i := 0; i < fileCount; i++ {
		path := fmt.Sprintf("/repo/pkg/file_%02d.go", i)
		nextPath := fmt.Sprintf("/repo/pkg/file_%02d.go", (i+1)%fileCount)
		edges := make([]any, 0, edgesPerFile)
		for j := 0; j < edgesPerFile; j++ {
			relType := "CALLS"
			if j%2 == 1 {
				relType = "REFERENCES"
			}
			edges = append(edges, map[string]any{
				"caller_file":       path,
				"caller_line":       1,
				"callee_file":       nextPath,
				"callee_line":       1,
				"ref_line":          j + 2,
				"relationship_type": relType,
				"resolution_method": codeprovenance.MethodDeclared,
			})
		}
		envelopes = append(envelopes, facts.Envelope{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-bench-scip",
				"relative_path": fmt.Sprintf("pkg/file_%02d.go", i),
				"parsed_file_data": map[string]any{
					"path": path,
					"functions": []any{
						map[string]any{"name": fmt.Sprintf("Fn%02d", i), "line_number": 1, "end_line": 40, "uid": fmt.Sprintf("uid:fn%02d", i)},
					},
					"function_calls_scip": edges,
				},
			},
		})
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, rows := ExtractRows(envelopes)
		if len(rows) == 0 {
			b.Fatal("expected rows")
		}
	}
}

func TestSCIPCodeCallReplayIdempotencyAndMetadataReservation(t *testing.T) {
	t.Parallel()

	callerPath := "/repo/app/main.go"
	calleePath := "/repo/app/svc.go"
	edgeCALLS := map[string]any{
		"caller_file": callerPath, "caller_line": 1,
		"callee_file": calleePath, "callee_line": 1,
		"ref_line": 4, "relationship_type": "CALLS",
		"resolution_method": codeprovenance.MethodSCIP,
	}
	edgeREFS := map[string]any{
		"caller_file": callerPath, "caller_line": 1,
		"callee_file": calleePath, "callee_line": 1,
		"ref_line": 4, "relationship_type": "REFERENCES",
		"resolution_method": codeprovenance.MethodDeclared,
	}
	edgeBad := map[string]any{
		"caller_file": callerPath, "caller_line": 1,
		"callee_file": calleePath, "callee_line": 1,
		"ref_line": 6, "relationship_type": "CALLS",
		"resolution_method": codeprovenance.MethodUnspecified,
	}

	buildEnvelopes := func(edges []any) []facts.Envelope {
		return []facts.Envelope{
			{FactKind: "file", Payload: map[string]any{
				"repo_id": "repo-replay", "relative_path": "app/main.go",
				"parsed_file_data": map[string]any{
					"path":                callerPath,
					"functions":           []any{map[string]any{"name": "main", "line_number": 1, "end_line": 10, "uid": "uid:main"}},
					"function_calls_scip": edges,
				},
			}},
			{FactKind: "file", Payload: map[string]any{
				"repo_id": "repo-replay", "relative_path": "app/svc.go",
				"parsed_file_data": map[string]any{
					"path":      calleePath,
					"functions": []any{map[string]any{"name": "Serve", "line_number": 1, "end_line": 10, "uid": "uid:serve"}},
				},
			}},
		}
	}

	// Single emission and re-emitted duplicate edges must converge to the exact same 3 rows.
	_, once := ExtractRows(buildEnvelopes([]any{edgeCALLS, edgeREFS, edgeBad}))
	_, replayed := ExtractRows(buildEnvelopes([]any{edgeCALLS, edgeCALLS, edgeREFS, edgeREFS, edgeBad, edgeBad}))
	if len(once) != 3 || len(replayed) != 3 {
		t.Fatalf("replay convergence failed: once=%d replayed=%d, want 3 each", len(once), len(replayed))
	}

	// Reserved exact-resolution metadata keys must never leak onto Neo4j entity properties.
	props := canonicalnode.EntityMetadataProperties(map[string]any{
		"entity_metadata": map[string]any{
			"exact_resolution_covered":                 true,
			"exact_resolution_source":                  "scip+go_types",
			"scope_exactness_blockers":                 []string{"reflection_or_dynamic_dispatch"},
			"implemented_interfaces_resolution_method": "scip",
			"scip_symbol":                              "scip-go gomod example.com/app v0.0.0 app/Serve().",
		},
	})
	for _, reserved := range []string{
		"exact_resolution_covered",
		"exact_resolution_source",
		"scope_exactness_blockers",
		"implemented_interfaces_resolution_method",
	} {
		if _, leaked := props[reserved]; leaked {
			t.Errorf("reserved exact metadata key %q leaked into Neo4j properties", reserved)
		}
	}
	if props["scip_symbol"] != "scip-go gomod example.com/app v0.0.0 app/Serve()." {
		t.Errorf("non-reserved property scip_symbol = %v, want preserved", props["scip_symbol"])
	}
}
