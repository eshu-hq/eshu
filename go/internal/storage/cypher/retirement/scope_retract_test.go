// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/graph"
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

func TestScopeRetirementRetractNeverUsesDetachDeleteOrUnanchoredScan(t *testing.T) {
	t.Parallel()

	for _, label := range ScopeRetirementRetractLabels() {
		edgeDel := ScopeRetirementDeleteLabelEdgesCypher(label)
		if strings.Contains(strings.ToUpper(edgeDel), "DETACH DELETE") {
			t.Fatalf("edge delete for %s uses DETACH DELETE: %s", label, edgeDel)
		}
		if strings.Contains(edgeDel, "MATCH ()-[") {
			t.Fatalf("edge delete for %s uses unanchored scan: %s", label, edgeDel)
		}
		if !strings.Contains(edgeDel, "(n:"+label+" {scope_id: $scope_id})") {
			t.Fatalf("edge delete for %s missing indexed scope_id anchor: %s", label, edgeDel)
		}

		edgeCount := ScopeRetirementCountLabelEdgesCypher(label)
		if strings.Contains(edgeCount, "MATCH ()-[") {
			t.Fatalf("edge count for %s uses unanchored scan: %s", label, edgeCount)
		}
		if !strings.Contains(edgeCount, "(n:"+label+" {scope_id: $scope_id})") {
			t.Fatalf("edge count for %s missing indexed scope_id anchor: %s", label, edgeCount)
		}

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

	for _, imgLabel := range scopeRetirementSBOMImageLabels {
		del := ScopeRetirementDeleteSBOMComponentEdgesCypher(imgLabel)
		if strings.Contains(strings.ToUpper(del), "DETACH DELETE") {
			t.Fatalf("SBOM component delete for %s uses DETACH DELETE: %s", imgLabel, del)
		}
		if !strings.Contains(del, "(s:SBOMDocument {scope_id: $scope_id})") {
			t.Fatalf("SBOM component delete for %s missing SBOMDocument anchor: %s", imgLabel, del)
		}
	}
}

func TestScopeRetirementRetractLabelsAllHaveScopeIDIndexes(t *testing.T) {
	t.Parallel()

	stmts, err := graph.SchemaStatementsForBackend(graph.SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("SchemaStatementsForBackend: %v", err)
	}
	for _, label := range ScopeRetirementRetractLabels() {
		indexed := false
		for _, stmt := range stmts {
			if strings.Contains(stmt, ":"+label+")") && strings.Contains(stmt, ".scope_id") {
				indexed = true
				break
			}
		}
		if !indexed {
			t.Errorf("ScopeRetirementRetractLabels contains %q without a backing Neo4j scope_id index or constraint", label)
		}
	}
}

func TestRetractStandaloneScopeBatchesEdgesBeforeNodes(t *testing.T) {
	t.Parallel()

	pkgEdgeDel := ScopeRetirementDeleteLabelEdgesCypher("Package")
	sbomCompDel := ScopeRetirementDeleteSBOMComponentEdgesCypher("ContainerImage")
	pkgDel := ScopeRetirementDeleteOrphanNodesCypher("Package")
	pkgDemote := ScopeRetirementDemoteSharedNodesCypher("Package")
	runner := &fakeScopeRetractRunner{
		counts: map[string][]int64{
			pkgEdgeDel:  {2, 1},
			sbomCompDel: {1},
			pkgDel:      {2, 0},
			pkgDemote:   {1},
		},
	}
	res, err := RetractStandaloneScope(context.Background(), runner, "pkg-registry://npm/acme", 2)
	if err != nil {
		t.Fatalf("RetractStandaloneScope: %v", err)
	}
	if res.RelationshipsDeleted != 4 || res.NodesDeleted != 2 || res.NodesDemoted != 1 || res.StepCursor != "complete" {
		t.Fatalf("unexpected result: %+v", res)
	}
	// Verify every edge delete query runs before any node delete or demote query.
	seenNodePhase := false
	for _, q := range runner.queries {
		if strings.Contains(q, "DELETE n") || strings.Contains(q, "REMOVE n.scope_id") {
			seenNodePhase = true
		}
		if seenNodePhase && strings.Contains(q, "DELETE r") {
			t.Fatalf("edge delete ran after node phase: %s", q)
		}
	}
}

func TestPreviewStandaloneScopeGraphReadOnly(t *testing.T) {
	t.Parallel()

	runner := &fakeScopeRetractRunner{
		counts: map[string][]int64{
			ScopeRetirementCountLabelEdgesCypher("Package"):                {3},
			ScopeRetirementCountSBOMComponentEdgesCypher("ContainerImage"): {1},
			ScopeRetirementCountLabelNodesCypher("Package"):                {2},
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
		if strings.Contains(q, "MATCH ()-[") {
			t.Fatalf("preview query used unanchored scan: %s", q)
		}
	}
}
