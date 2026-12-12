// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

// F5 (#12644): measured timings for the repository blast-radius and
// change-surface assembly paths the GitOps/Crossplane traversal added, at
// hub scale: one anchor repository with 200 impacted repositories, the
// fan-out an ArgoCD control repository or shared XRD owner produces.

var blastRadiusBenchmarkResult []map[string]any

// hubScaleBlastRows builds the merged three-branch row set for a 200-repo
// hub: every impacted repository arrives from the incoming read (hop 2),
// the outgoing hub read (hop 1), and — for the first half — the Crossplane
// claim read, so mergeBlastRadiusRows exercises its min-hop dedup across
// branches exactly as production assembles it.
func hubScaleBlastRows() []map[string]any {
	rows := make([]map[string]any, 0, 500)
	for i := range 200 {
		repo := fmt.Sprintf("app-%03d", i)
		rows = append(rows, map[string]any{"repo": repo, "repo_id": "repo-" + repo, "hops": int64(2)})
	}
	for i := range 200 {
		repo := fmt.Sprintf("app-%03d", i)
		rows = append(rows, map[string]any{"repo": repo, "repo_id": "repo-" + repo, "hops": int64(1)})
	}
	for i := range 100 {
		repo := fmt.Sprintf("app-%03d", i)
		rows = append(rows, map[string]any{"repo": repo, "repo_id": "repo-" + repo, "hops": int64(1), "claim": "db-claim"})
	}
	return rows
}

func BenchmarkMergeBlastRadiusRowsHubScale(b *testing.B) {
	rows := hubScaleBlastRows()
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		blastRadiusBenchmarkResult = mergeBlastRadiusRows(rows)
	}
	if got := len(blastRadiusBenchmarkResult); got != 200 {
		b.Fatalf("merged rows = %d, want 200 deduped repositories", got)
	}
}

// BenchmarkBlastRadiusRepositoryAffectedHubScale measures the full
// repository assembly: the incoming, outgoing, and Crossplane reads merged
// by blastRadiusRepositoryAffected, including anchor exclusion and the
// min-hop dedup, over a fake graph serving hub-scale row sets per branch.
func BenchmarkBlastRadiusRepositoryAffectedHubScale(b *testing.B) {
	freshRows := func(from, to int, hops int64, claim string) []map[string]any {
		rows := make([]map[string]any, 0, to-from)
		for i := from; i < to; i++ {
			repo := fmt.Sprintf("app-%03d", i)
			row := map[string]any{"repo": repo, "repo_id": "repo-" + repo, "hops": hops}
			if claim != "" {
				row["claim"] = claim
			}
			rows = append(rows, row)
		}
		return rows
	}
	handler := &Handler{Neo4j: graph.FakeGraphReader{
		RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "SATISFIED_BY"):
				return freshRows(0, 100, 1, "db-claim"), nil
			case strings.Contains(cypher, "<-[:"):
				return freshRows(0, 200, 2, ""), nil
			default:
				return freshRows(0, 200, 1, ""), nil
			}
		},
	}}
	access := querycontract.RepositoryAccessFilter{AllScopes: true}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		rows, err := handler.blastRadiusRepositoryAffected(ctx, "hub-gitops", 201, access)
		if err != nil {
			b.Fatal(err)
		}
		blastRadiusBenchmarkResult = rows
	}
	if got := len(blastRadiusBenchmarkResult); got != 200 {
		b.Fatalf("affected rows = %d, want 200 deduped repositories", got)
	}
}

// hubScaleChangeSurfaceRows builds 400 traversal rows at hub scale: half
// admissible single-edge paths and half F7 sibling-bounce paths
// (app -CORRELATES_DEPLOYABLE_UNIT-> hub -DEPLOYS_FROM-> sibling), so the
// branch filter pays for whole-path validation on every row.
func hubScaleChangeSurfaceRows() []map[string]any {
	row := func(id string, relTypes ...string) map[string]any {
		rels := make([]any, 0, len(relTypes))
		for _, relType := range relTypes {
			rels = append(rels, map[string]any{"type": relType, "properties": map[string]any{"reason": "bench"}})
		}
		return map[string]any{
			"id": id, "name": id, "labels": []any{"Repository"}, "repo_id": id, "depth": int64(len(relTypes)), "rels": rels,
		}
	}
	rows := make([]map[string]any, 0, 400)
	for i := range 200 {
		rows = append(rows, row(fmt.Sprintf("repository:app-%03d", i), "CORRELATES_DEPLOYABLE_UNIT"))
	}
	for i := range 200 {
		rows = append(rows, row(fmt.Sprintf("repository:sibling-%03d", i), "CORRELATES_DEPLOYABLE_UNIT", "DEPLOYS_FROM"))
	}
	return rows
}

func BenchmarkChangeSurfaceFilterTraversalRowsHubScale(b *testing.B) {
	rows := hubScaleChangeSurfaceRows()
	access := querycontract.RepositoryAccessFilter{AllScopes: true}
	for _, branch := range []struct {
		name     string
		consumer bool
		want     int
	}{
		{name: "consumer_branch", consumer: true, want: 200},
		{name: "outgoing_branch", consumer: false, want: 0},
	} {
		b.Run(branch.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				blastRadiusBenchmarkResult = changeSurfaceFilterTraversalRows(rows, "", access, branch.consumer)
			}
			if got := len(blastRadiusBenchmarkResult); got != branch.want {
				b.Fatalf("filtered rows = %d, want %d", got, branch.want)
			}
		})
	}
}

// BenchmarkChangeSurfaceFilterCrossplaneRowsHubScale measures the
// Crossplane consumer dedup and provenance rewrite when each of 200
// consumer repositories holds two claims (400 raw rows in, 200 out).
func BenchmarkChangeSurfaceFilterCrossplaneRowsHubScale(b *testing.B) {
	rows := make([]map[string]any, 0, 400)
	for i := range 200 {
		id := fmt.Sprintf("repository:tenant-%03d", i)
		for range 2 {
			rows = append(rows, map[string]any{
				"id": id, "name": id, "labels": []any{"Repository"}, "repo_id": id, "depth": int64(1),
				"rels": []any{
					map[string]any{"type": "REPO_CONTAINS", "properties": map[string]any{}},
					map[string]any{"type": "SATISFIED_BY", "properties": map[string]any{"reason": "bench"}},
				},
			})
		}
	}
	access := querycontract.RepositoryAccessFilter{AllScopes: true}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		blastRadiusBenchmarkResult = changeSurfaceFilterCrossplaneRows(rows, "", access)
	}
	if got := len(blastRadiusBenchmarkResult); got != 200 {
		b.Fatalf("filtered rows = %d, want 200 deduped consumer repositories", got)
	}
}
