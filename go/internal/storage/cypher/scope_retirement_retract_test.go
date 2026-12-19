// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

import (
	"context"
	"strings"
	"testing"
)

type fakeScopeRetractRunner struct {
	queries []string
	counts  map[string][]int64
}

func (f *fakeScopeRetractRunner) Run(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
	f.queries = append(f.queries, cypher)
	key := "deleted"
	if strings.Contains(cypher, "AS demoted") {
		key = "demoted"
	} else if strings.Contains(cypher, "AS total") {
		key = "total"
	}
	if f.counts != nil {
		if seq := f.counts[cypher]; len(seq) > 0 {
			v := seq[0]
			f.counts[cypher] = seq[1:]
			return []map[string]any{{key: v}}, nil
		}
	}
	return []map[string]any{{key: int64(0)}}, nil
}

func TestScopeRetirementRetractNeverUsesDetachDelete(t *testing.T) {
	t.Parallel()

	if strings.Contains(strings.ToUpper(ScopeRetirementDeleteEdgesCypher), "DETACH DELETE") {
		t.Fatal("edge retract statement uses DETACH DELETE")
	}
	for _, label := range ScopeRetirementRetractLabels() {
		del := ScopeRetirementDeleteOrphanNodesCypher(label)
		if strings.Contains(strings.ToUpper(del), "DETACH DELETE") {
			t.Fatalf("orphan delete for %s uses DETACH DELETE: %s", label, del)
		}
		if !strings.Contains(del, "WHERE NOT (n)--()") {
			t.Fatalf("orphan delete for %s missing zero-degree guard: %s", label, del)
		}
		demote := ScopeRetirementDemoteSharedNodesCypher(label)
		if strings.Contains(strings.ToUpper(demote), "DELETE") {
			t.Fatalf("demote for %s must not DELETE: %s", label, demote)
		}
		if !strings.Contains(demote, "REMOVE n.scope_id, n.generation_id") {
			t.Fatalf("demote for %s missing REMOVE n.scope_id, n.generation_id: %s", label, demote)
		}
	}
}

func TestRetractStandaloneScopeBatchesEdgesBeforeNodes(t *testing.T) {
	t.Parallel()

	pkgDel := ScopeRetirementDeleteOrphanNodesCypher("Package")
	pkgDemote := ScopeRetirementDemoteSharedNodesCypher("Package")
	runner := &fakeScopeRetractRunner{
		counts: map[string][]int64{
			ScopeRetirementDeleteEdgesCypher: {2, 1},
			pkgDel:                           {2, 0},
			pkgDemote:                        {1},
		},
	}
	res, err := RetractStandaloneScope(context.Background(), runner, "pkg-registry://npm/acme", 2)
	if err != nil {
		t.Fatalf("RetractStandaloneScope: %v", err)
	}
	if res.RelationshipsDeleted != 3 || res.NodesDeleted != 2 || res.NodesDemoted != 1 || res.StepCursor != "complete" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if len(runner.queries) < 3 || runner.queries[0] != ScopeRetirementDeleteEdgesCypher || runner.queries[1] != ScopeRetirementDeleteEdgesCypher {
		t.Fatalf("expected edges deleted in two batches first, got leading queries: %v", runner.queries[:min(3, len(runner.queries))])
	}
}

func TestPreviewStandaloneScopeGraphReadOnly(t *testing.T) {
	t.Parallel()

	runner := &fakeScopeRetractRunner{
		counts: map[string][]int64{
			ScopeRetirementCountEdgesCypher:                 {4},
			ScopeRetirementCountLabelNodesCypher("Package"): {2},
		},
	}
	counts, err := PreviewStandaloneScopeGraph(context.Background(), runner, "pkg-registry://npm/acme")
	if err != nil {
		t.Fatalf("PreviewStandaloneScopeGraph: %v", err)
	}
	if counts.Relationships != 4 || counts.Nodes != 2 {
		t.Fatalf("counts = %+v, want {Nodes:2 Relationships:4}", counts)
	}
	for _, q := range runner.queries {
		upper := strings.ToUpper(q)
		if strings.Contains(upper, "DELETE") || strings.Contains(upper, "REMOVE") || strings.Contains(upper, "SET ") {
			t.Fatalf("preview query mutated graph: %s", q)
		}
	}
}
