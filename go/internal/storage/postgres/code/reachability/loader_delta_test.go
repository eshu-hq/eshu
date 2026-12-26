// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reachabilitystore

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/codeintel"
)

func TestNormalizeRepoRelativePath(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		raw       string
		repoPaths []string
		want      string
	}{
		{
			name:      "absolute_unix_path_under_repo",
			raw:       "/workspace/repos/app/src/caller.go",
			repoPaths: []string{"/workspace/repos/app"},
			want:      "src/caller.go",
		},
		{
			name:      "repo_path_with_trailing_slash",
			raw:       "/workspace/repos/app/src/sub/../callee.go",
			repoPaths: []string{"/workspace/repos/app/"},
			want:      "src/callee.go",
		},
		{
			name:      "already_relative_with_dot_slash",
			raw:       "./src//caller.go",
			repoPaths: []string{"/workspace/repos/app"},
			want:      "src/caller.go",
		},
		{
			name:      "windows_separators",
			raw:       `src\pkg\caller.go`,
			repoPaths: []string{"/workspace/repos/app"},
			want:      "src/pkg/caller.go",
		},
		{
			name:      "cross_repo_absolute_path_preserved_cleanly",
			raw:       "/workspace/repos/other/lib/util.go",
			repoPaths: []string{"/workspace/repos/app"},
			want:      "/workspace/repos/other/lib/util.go",
		},
		{
			name:      "multiple_checkout_roots_longest_match",
			raw:       "/tmp/worker-2/repo/pkg/a.go",
			repoPaths: []string{"/tmp/worker-1/repo", "/tmp/worker-2/repo"},
			want:      "pkg/a.go",
		},
		{
			name:      "empty_path",
			raw:       "  ",
			repoPaths: []string{"/workspace/repos/app"},
			want:      "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := normalizeRepoRelativePath(tc.raw, tc.repoPaths...); got != tc.want {
				t.Fatalf("normalizeRepoRelativePath(%q, %v) = %q, want %q", tc.raw, tc.repoPaths, got, tc.want)
			}
		})
	}
}

func TestFoldDeltaReachabilityChainAndReconcileTargets(t *testing.T) {
	t.Parallel()

	// Base full F has edges in a.go, b.go (deleted in D1), c.go (unchanged caller
	// targeting moved callee in m.go and deleted callee in b.go), x.go (cross-repo
	// callee), and inh.go (inheritance edge whose parent is deleted).
	baseEdges := []deltaReachabilityEdge{
		{
			sourceEntityID:   "e:a:main",
			targetEntityID:   "e:a:old_helper",
			relationshipType: "CALLS",
			resolutionMethod: "scip",
			sourceFile:       "src/a.go",
			calleeFile:       "src/a.go",
		},
		{
			sourceEntityID:   "e:b:dead_caller",
			targetEntityID:   "e:x:live_target",
			relationshipType: "CALLS",
			resolutionMethod: "scip",
			sourceFile:       "src/b.go",
			calleeFile:       "src/x.go",
		},
		{
			sourceEntityID:   "e:c:caller",
			targetEntityID:   "e:m:moved_old",
			relationshipType: "CALLS",
			resolutionMethod: "scip",
			sourceFile:       "src/c.go",
			calleeFile:       "src/m.go",
			calleeSymbol:     "scip-go gomod app/m/Run().",
			calleeEntityType: "Function",
			fullName:         "m.Run",
		},
		{
			sourceEntityID:   "e:c:caller_name",
			targetEntityID:   "e:m:name_moved_old",
			relationshipType: "CALLS",
			resolutionMethod: "import_exact",
			sourceFile:       "src/c.go",
			calleeFile:       "src/m.go",
			calleeEntityType: "Function",
			fullName:         "pkg.Compute",
		},
		{
			sourceEntityID:   "e:c:caller_deleted_target",
			targetEntityID:   "e:b:deleted_fn",
			relationshipType: "CALLS",
			resolutionMethod: "scip",
			sourceFile:       "src/c.go",
			calleeFile:       "src/b.go",
			calleeSymbol:     "scip-go gomod app/b/Gone().",
		},
		{
			sourceEntityID:   "e:c:caller_cross_repo",
			targetEntityID:   "e:other_repo:util",
			relationshipType: "CALLS",
			resolutionMethod: "scip",
			sourceFile:       "src/c.go",
			calleeFile:       "src/b.go", // same relative name as deleted file in this repo, but target is live!
		},
		{
			sourceEntityID:   "e:c:caller_ambiguous",
			targetEntityID:   "e:m:ambig_old",
			relationshipType: "CALLS",
			resolutionMethod: "import_exact",
			sourceFile:       "src/c.go",
			calleeFile:       "src/m.go",
			calleeEntityType: "Function",
			fullName:         "Dup",
		},
		{
			sourceEntityID:   "e:inh:child",
			targetEntityID:   "e:inh:deleted_parent",
			relationshipType: "INHERITS",
			resolutionMethod: "ast",
			sourceFile:       "src/inh.go",
		},
		{
			sourceEntityID:   "e:inh:child_live",
			targetEntityID:   "e:inh:live_parent",
			relationshipType: "INHERITS",
			resolutionMethod: "ast",
			sourceFile:       "src/inh.go",
		},
	}

	steps := []deltaFoldStep{
		{
			changed: setOf("src/a.go", "src/m.go"),
			deleted: setOf("src/b.go"),
			edges: []deltaReachabilityEdge{
				{
					sourceEntityID:   "e:a:main",
					targetEntityID:   "e:a:new_helper",
					relationshipType: "CALLS",
					resolutionMethod: "scip",
					sourceFile:       "src/a.go",
					calleeFile:       "src/a.go",
				},
			},
		},
	}

	folded := foldDeltaReachabilityChain(baseEdges, steps)
	liveTargets := map[string]struct{}{
		"e:a:new_helper":    {},
		"e:other_repo:util": {},
		"e:inh:live_parent": {},
	}
	modifiedEntities := []deltaLiveEntity{
		{
			entityID:     "e:m:moved_new",
			relativePath: "src/m.go",
			entityName:   "Run",
			entityType:   "Function",
			scipSymbol:   "scip-go gomod app/m/Run().",
		},
		{
			entityID:     "e:m:name_moved_new",
			relativePath: "src/m.go",
			entityName:   "Compute",
			entityType:   "Function",
		},
		{
			entityID:     "e:m:dup_1",
			relativePath: "src/m.go",
			entityName:   "Dup",
			entityType:   "Function",
		},
		{
			entityID:     "e:m:dup_2",
			relativePath: "src/m.go",
			entityName:   "Dup",
			entityType:   "Function",
		},
	}

	got := reconcileAndFinalizeDeltaEdges(folded.edges, liveTargets, folded.netDeleted, folded.allModified, modifiedEntities)
	want := []codeintel.CodeReachabilityEdge{
		{
			SourceEntityID:   "e:a:main",
			TargetEntityID:   "e:a:new_helper",
			RelationshipType: "CALLS",
			ResolutionMethod: "scip",
		},
		{
			SourceEntityID:   "e:c:caller",
			TargetEntityID:   "e:m:moved_new",
			RelationshipType: "CALLS",
			ResolutionMethod: "scip",
		},
		{
			SourceEntityID:   "e:c:caller_cross_repo",
			TargetEntityID:   "e:other_repo:util",
			RelationshipType: "CALLS",
			ResolutionMethod: "scip",
		},
		{
			SourceEntityID:   "e:c:caller_name",
			TargetEntityID:   "e:m:name_moved_new",
			RelationshipType: "CALLS",
			ResolutionMethod: "import_exact",
		},
		{
			SourceEntityID:   "e:inh:child_live",
			TargetEntityID:   "e:inh:live_parent",
			RelationshipType: "INHERITS",
			ResolutionMethod: "ast",
		},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("reconcileAndFinalizeDeltaEdges() =\n%+v\nwant:\n%+v", got, want)
	}
}

func TestFoldDeltaReachabilityChainDeleteThenReadd(t *testing.T) {
	t.Parallel()

	baseEdges := []deltaReachabilityEdge{
		{
			sourceEntityID:   "e:c:caller",
			targetEntityID:   "e:b:v1",
			relationshipType: "CALLS",
			resolutionMethod: "scip",
			sourceFile:       "src/c.go",
			calleeFile:       "src/b.go",
			calleeSymbol:     "scip-go gomod app/b/Fn().",
		},
	}
	steps := []deltaFoldStep{
		{deleted: setOf("src/b.go")},
		{changed: setOf("src/b.go")},
	}

	folded := foldDeltaReachabilityChain(baseEdges, steps)
	if _, stillDeleted := folded.netDeleted["src/b.go"]; stillDeleted {
		t.Fatalf("src/b.go should not remain in netDeleted after re-add")
	}
	if _, mod := folded.allModified["src/b.go"]; !mod {
		t.Fatalf("src/b.go should be in allModified after re-add")
	}
	got := reconcileAndFinalizeDeltaEdges(
		folded.edges,
		map[string]struct{}{},
		folded.netDeleted,
		folded.allModified,
		[]deltaLiveEntity{{
			entityID:     "e:b:v2",
			relativePath: "src/b.go",
			entityName:   "Fn",
			entityType:   "Function",
			scipSymbol:   "scip-go gomod app/b/Fn().",
		}},
	)
	want := []codeintel.CodeReachabilityEdge{{
		SourceEntityID:   "e:c:caller",
		TargetEntityID:   "e:b:v2",
		RelationshipType: "CALLS",
		ResolutionMethod: "scip",
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func setOf(items ...string) map[string]struct{} {
	out := make(map[string]struct{}, len(items))
	for _, item := range items {
		out[item] = struct{}{}
	}
	return out
}

func TestTrailingEntityName(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"greet":            "greet",
		"mb.helper":        "helper",
		"Demo.Basic.greet": "greet",
		"$this->factory->createService()->log.info": "info",
		"Pkg::Sub::Build()":                         "Build",
		"  ":                                        "",
	}
	for input, want := range cases {
		if got := trailingEntityName(input); got != want {
			t.Fatalf("trailingEntityName(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestDeltaDeduplicationPrefersStrongerResolutionMethod(t *testing.T) {
	t.Parallel()
	edges := []deltaReachabilityEdge{
		{
			sourceEntityID:   "e:a",
			targetEntityID:   "e:b",
			relationshipType: "CALLS",
			resolutionMethod: "heuristic",
		},
		{
			sourceEntityID:   "e:a",
			targetEntityID:   "e:b",
			relationshipType: "CALLS",
			resolutionMethod: "scip",
		},
	}
	got := reconcileAndFinalizeDeltaEdges(edges, setOf("e:b"), nil, nil, nil)
	want := []codeintel.CodeReachabilityEdge{{
		SourceEntityID:   "e:a",
		TargetEntityID:   "e:b",
		RelationshipType: "CALLS",
		ResolutionMethod: "scip",
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestDeltaRetentionHashIDFormat(t *testing.T) {
	t.Parallel()
	got := deltaRetentionHashID("scope", "scope-1")
	if len(got) != 64 {
		t.Fatalf("hash length = %d, want 64 hex chars", len(got))
	}
	if got == deltaRetentionHashID("generation", "scope-1") {
		t.Fatalf("distinct kinds produced identical hash %q", got)
	}
}
