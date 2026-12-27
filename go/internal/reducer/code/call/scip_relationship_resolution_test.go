// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package call

import (
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/codeprovenance"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/call/shared"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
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
					// Direct file:line match with explicit declared method (go/types).
					map[string]any{
						"caller_file":       callerPath,
						"caller_line":       1,
						"callee_file":       calleePath,
						"callee_line":       1,
						"ref_line":          4,
						"relationship_type": "CALLS",
						"resolution_method": codeprovenance.MethodDeclared,
					},
					// Symbol fallback match with explicit declared method must NOT be overwritten to scip.
					map[string]any{
						"caller_file":       callerPath,
						"caller_line":       1,
						"callee_symbol":     sym,
						"ref_line":          6,
						"relationship_type": "REFERENCES",
						"resolution_method": codeprovenance.MethodDeclared,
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
	if len(rows) != 4 {
		t.Fatalf("len(rows) = %d, want 4; rows=%#v", len(rows), rows)
	}

	byRefLine := map[int]map[string]any{}
	for _, row := range rows {
		byRefLine[shared.PayloadInt(row["ref_line"])] = row
	}

	if got := payloadcore.AnyToString(byRefLine[4]["resolution_method"]); got != codeprovenance.MethodDeclared {
		t.Errorf("line 4 resolution_method = %q, want %q", got, codeprovenance.MethodDeclared)
	}
	if got := payloadcore.AnyToString(byRefLine[6]["resolution_method"]); got != codeprovenance.MethodDeclared {
		t.Errorf("line 6 (symbol fallback) resolution_method = %q, want %q", got, codeprovenance.MethodDeclared)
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
