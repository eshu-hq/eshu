// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// recordingClusterGraph is a GraphQuery fake that answers the DEPENDS_ON
// cardinality probe and the edge pre-pass separately and records which
// statements ran, so tests can prove the edge scan is skipped or executed.
type recordingClusterGraph struct {
	edgeCount int64
	countErr  error
	edges     []map[string]any
	edgeErr   error
	ran       []string
}

func (g *recordingClusterGraph) Run(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
	g.ran = append(g.ran, cypher)
	if strings.Contains(cypher, "count(r)") {
		if g.countErr != nil {
			return nil, g.countErr
		}
		return []map[string]any{{"edge_count": g.edgeCount}}, nil
	}
	if g.edgeErr != nil {
		return nil, g.edgeErr
	}
	return dependencyEdgeRowsForRead(cypher, g.edges), nil
}

func (g *recordingClusterGraph) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := g.Run(ctx, cypher, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func (g *recordingClusterGraph) ranEdgeScan() bool {
	for _, c := range g.ran {
		if strings.Contains(c, "RETURN s.id AS source_id") {
			return true
		}
	}
	return false
}

// TestLoadRepositoryDependencyEdgesSkipsEdgeScanWhenNoEdges proves that
// when the graph holds zero DEPENDS_ON relationships the Repository-anchored
// edge scan does not run. On NornicDB that scan expands every Repository's
// full adjacency even when no DEPENDS_ON edge exists (seconds at hundreds of
// repositories), while the bare relationship-type count is answered from the
// type index. Zero edges means the cluster map is empty by definition, so the
// skip is exact, not a heuristic.
func TestLoadRepositoryDependencyEdgesSkipsEdgeScanWhenNoEdges(t *testing.T) {
	t.Parallel()

	graph := &recordingClusterGraph{edgeCount: 0}
	result := loadRepositoryDependencyEdges(context.Background(), graph, querycontract.RepositoryAccessFilter{AllScopes: true})

	if graph.ranEdgeScan() {
		t.Fatalf("edge scan ran with zero DEPENDS_ON edges; statements: %v", graph.ran)
	}
	if len(result.Edges) != 0 {
		t.Fatalf("edges = %v, want empty", buildRepositoryDependencyClusters(result.Edges))
	}
	if !result.Skipped {
		t.Fatalf("skipped = false, want true when edge count is zero")
	}
}

// TestLoadRepositoryDependencyEdgesRunsEdgeScanWhenEdgesExist proves the
// probe never hides real edges: a nonzero count runs the unchanged edge scan
// and clusters are built from its rows.
func TestLoadRepositoryDependencyEdgesRunsEdgeScanWhenEdgesExist(t *testing.T) {
	t.Parallel()

	graph := &recordingClusterGraph{
		edgeCount: 2,
		edges: []map[string]any{
			{"source_id": "repository:a", "target_id": "repository:b"},
			{"source_id": "repository:b", "target_id": "repository:c"},
		},
	}
	result := loadRepositoryDependencyEdges(context.Background(), graph, querycontract.RepositoryAccessFilter{AllScopes: true})

	if !graph.ranEdgeScan() {
		t.Fatalf("edge scan did not run with %d edges", graph.edgeCount)
	}
	if result.Skipped {
		t.Fatalf("skipped = true, want false when edges exist")
	}
	for _, id := range []string{"repository:a", "repository:b", "repository:c"} {
		if got := buildRepositoryDependencyClusters(result.Edges)[id]; got.HubID != "repository:b" || got.Size != 3 {
			t.Errorf("cluster[%s] = %#v, want hub repository:b size 3", id, got)
		}
	}
}

// TestLoadRepositoryDependencyEdgesCountErrorStillRunsEdgeScan proves the
// probe is only an optimization: if the cardinality probe fails, the edge scan
// still runs so cluster evidence is not silently dropped, and the probe error
// is surfaced on the result for telemetry.
func TestLoadRepositoryDependencyEdgesCountErrorStillRunsEdgeScan(t *testing.T) {
	t.Parallel()

	graph := &recordingClusterGraph{
		countErr: errors.New("probe failed"),
		edges:    []map[string]any{{"source_id": "repository:a", "target_id": "repository:b"}},
	}
	result := loadRepositoryDependencyEdges(context.Background(), graph, querycontract.RepositoryAccessFilter{AllScopes: true})

	if !graph.ranEdgeScan() {
		t.Fatalf("edge scan did not run after probe error")
	}
	if got := buildRepositoryDependencyClusters(result.Edges)["repository:a"]; got.HubID != "repository:b" || got.Size != 2 {
		t.Fatalf("clusters = %v, want a/b clustered", buildRepositoryDependencyClusters(result.Edges))
	}
	if result.ProbeErr == nil {
		t.Fatalf("probeErr = nil, want the probe failure surfaced")
	}
}

// TestLoadRepositoryDependencyEdgesScopedCallerSkipsUnscopedProbe proves a
// scoped caller never issues the unscoped cardinality probe: every statement
// on the repository list path must carry the caller's grant predicate.
func TestLoadRepositoryDependencyEdgesScopedCallerSkipsUnscopedProbe(t *testing.T) {
	t.Parallel()

	graph := &recordingClusterGraph{edgeCount: 0}
	access := querycontract.RepositoryAccessFilter{AllowedRepositoryIDs: []string{"repo-a"}}
	if !access.Scoped() {
		t.Fatalf("test setup: access filter is not scoped")
	}
	loadRepositoryDependencyEdges(context.Background(), graph, access)

	for _, stmt := range graph.ran {
		if strings.Contains(stmt, "count(r)") {
			t.Fatalf("scoped caller issued unscoped probe: %s", stmt)
		}
	}
	if !graph.ranEdgeScan() {
		t.Fatalf("scoped caller did not run the scoped edge scan")
	}
}

// TestDependencyEdgeCountRejectsUnreadableProbe proves only a present,
// recognized, non-negative integer counts as a known probe result: a missing
// column, an unknown value type or a negative count must not be mistaken for
// "no edges" or for a count that fits the bound.
func TestDependencyEdgeCountRejectsUnreadableProbe(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		row       map[string]any
		wantCount int64
		wantKnown bool
	}{
		{"int64 zero", map[string]any{"edge_count": int64(0)}, 0, true},
		{"int zero", map[string]any{"edge_count": 0}, 0, true},
		{"int32", map[string]any{"edge_count": int32(4)}, 4, true},
		{"float zero", map[string]any{"edge_count": float64(0)}, 0, true},
		{"nonzero", map[string]any{"edge_count": int64(3)}, 3, true},
		{"negative", map[string]any{"edge_count": int64(-1)}, -1, false},
		{"missing column", map[string]any{}, 0, false},
		{"nil value", map[string]any{"edge_count": nil}, 0, false},
		{"unknown type", map[string]any{"edge_count": "0"}, 0, false},
	}
	for _, tc := range cases {
		count, known := dependencyEdgeCount(tc.row)
		if known != tc.wantKnown || (known && count != tc.wantCount) {
			t.Errorf("%s: dependencyEdgeCount = (%d, %v), want (%d, %v)", tc.name, count, known, tc.wantCount, tc.wantKnown)
		}
	}
}

// TestLoadRepositoryDependencyEdgesSurfacesEdgeScanError proves an edge
// scan failure is reported on the result instead of being swallowed, while the
// list still degrades to non-cluster grouping.
func TestLoadRepositoryDependencyEdgesSurfacesEdgeScanError(t *testing.T) {
	t.Parallel()

	graph := &recordingClusterGraph{edgeCount: 1, edgeErr: errors.New("scan failed")}
	result := loadRepositoryDependencyEdges(context.Background(), graph, querycontract.RepositoryAccessFilter{AllScopes: true})

	if len(result.Edges) != 0 {
		t.Fatalf("clusters = %v, want empty after scan error", result.Edges)
	}
	if result.Err == nil {
		t.Fatalf("edgeErr = nil, want the scan failure surfaced")
	}
}

// TestLoadRepositoryDependencyEdgesSkipIsNotDegraded proves a probe-proven
// empty edge set is complete evidence, not a degraded read: is_dependency is
// false for every repository and no dependency_marker_evidence_incomplete
// disclosure is added (#6786 F1 contract), because zero DEPENDS_ON edges
// means no repository is a dependency target.
func TestLoadRepositoryDependencyEdgesSkipIsNotDegraded(t *testing.T) {
	t.Parallel()

	graph := &recordingClusterGraph{edgeCount: 0}
	result := loadRepositoryDependencyEdges(context.Background(), graph, querycontract.RepositoryAccessFilter{AllScopes: true})

	if !result.Skipped {
		t.Fatalf("Skipped = false, want true when edge count is zero")
	}
	if got := repositoryDependencyTargetSet(result.Edges); len(got) != 0 {
		t.Fatalf("dependency targets = %v, want none", got)
	}
	if logRepositoryDependencyEdgesDegradation(context.Background(), nil, "catalog_list", result) {
		t.Fatalf("skipped read reported degraded; want complete evidence")
	}
}
