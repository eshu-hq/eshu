// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical

import (
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

func buildDeltaBenchFacts(scopeID, genID string, fileCount int, isDelta bool, changed []any) []facts.Envelope {
	at := time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC)
	repoPayload := map[string]any{
		"graph_id":   "repo-bench",
		"graph_kind": "repository",
		"repo_id":    "repo-bench",
		"name":       "repo-bench",
		"path":       "/repos/bench",
	}
	if isDelta {
		repoPayload["delta_generation"] = true
		repoPayload["delta_incremental"] = true
		repoPayload["delta_relative_paths"] = changed
		repoPayload["delta_deleted_relative_paths"] = []any{}
	}
	out := make([]facts.Envelope, 0, 1+fileCount*2)
	out = append(out, facts.Envelope{
		FactID:        genID + ":repo",
		ScopeID:       scopeID,
		GenerationID:  genID,
		FactKind:      "repository",
		StableFactKey: "repository:repo-bench",
		ObservedAt:    at,
		Payload:       repoPayload,
	})
	for i := range fileCount {
		rel := fmt.Sprintf("pkg/mod%02d/file%04d.go", i%20, i)
		out = append(out, facts.Envelope{
			FactID:        fmt.Sprintf("%s:file:%04d", genID, i),
			ScopeID:       scopeID,
			GenerationID:  genID,
			FactKind:      "file",
			StableFactKey: "file:repo-bench:" + rel,
			ObservedAt:    at,
			Payload: map[string]any{
				"graph_id":      "repo-bench:" + rel,
				"graph_kind":    "file",
				"repo_id":       "repo-bench",
				"relative_path": rel,
				"language":      "go",
				"parsed_file_data": map[string]any{
					"path":     "/repos/bench/" + rel,
					"language": "go",
				},
			},
		})
		out = append(out, facts.Envelope{
			FactID:        fmt.Sprintf("%s:entity:%04d", genID, i),
			ScopeID:       scopeID,
			GenerationID:  genID,
			FactKind:      "content_entity",
			StableFactKey: fmt.Sprintf("content_entity:repo-bench:%s:Fn%04d", rel, i),
			ObservedAt:    at,
			Payload: map[string]any{
				"repo_id":       "repo-bench",
				"entity_id":     fmt.Sprintf("ent:%04d", i),
				"relative_path": rel,
				"entity_type":   "Function",
				"entity_name":   fmt.Sprintf("Fn%04d", i),
				"start_line":    1,
				"end_line":      10,
				"language":      "go",
			},
		})
	}
	return out
}

// BenchmarkBuildMaterializationDeltaFastPathVsUnion compares canonical
// materialization cost for a 1-file fast-path delta against a 2,000-file full
// union overlay on the same repository shape.
func BenchmarkBuildMaterializationDeltaFastPathVsUnion(b *testing.B) {
	const scopeID = "git-repository-scope:bench"
	scopeVal := scope.IngestionScope{
		ScopeID:       scopeID,
		SourceSystem:  "git",
		ScopeKind:     scope.KindRepository,
		CollectorKind: scope.CollectorGit,
		PartitionKey:  "repo-bench",
		Metadata:      map[string]string{"repo_id": "repo-bench"},
	}
	at := time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC)

	unionFacts := buildDeltaBenchFacts(scopeID, "gen-delta-union", 2000, true, []any{"pkg/mod00/file0000.go"})
	fastFacts := buildDeltaBenchFacts(scopeID, "gen-delta-fast", 1, true, []any{"pkg/mod00/file0000.go"})

	unionGen := scope.ScopeGeneration{
		GenerationID:               "gen-delta-union",
		ScopeID:                    scopeID,
		ObservedAt:                 at,
		IngestedAt:                 at,
		Status:                     scope.GenerationStatusActive,
		TriggerKind:                scope.TriggerKindSnapshot,
		IsDelta:                    true,
		DeltaUnionBaseGenerationID: "gen-base",
	}
	fastGen := scope.ScopeGeneration{
		GenerationID: "gen-delta-fast",
		ScopeID:      scopeID,
		ObservedAt:   at,
		IngestedAt:   at,
		Status:       scope.GenerationStatusPending,
		TriggerKind:  scope.TriggerKindSnapshot,
		IsDelta:      true,
	}

	b.Run("union_2000_files", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			mat, _, err := BuildMaterialization(scopeVal, unionGen, unionFacts)
			if err != nil {
				b.Fatalf("BuildMaterialization(union) = %v", err)
			}
			if len(mat.Files) != 2000 {
				b.Fatalf("union files = %d, want 2000", len(mat.Files))
			}
		}
	})

	b.Run("fast_path_1_changed_file", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			mat, _, err := BuildMaterialization(scopeVal, fastGen, fastFacts)
			if err != nil {
				b.Fatalf("BuildMaterialization(fast) = %v", err)
			}
			if len(mat.Files) != 1 {
				b.Fatalf("fast files = %d, want 1", len(mat.Files))
			}
		}
	})
}
