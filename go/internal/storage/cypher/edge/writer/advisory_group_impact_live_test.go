// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package writer

import (
	"context"
	"fmt"
	"testing"
	"time"

	advisorygroup "github.com/eshu-hq/eshu/go/internal/reducer/advisory/group"
)

// TestBoltAdvisoryGroupDeleteSurvivesImpactAndAlertEdges proves the group
// node deletes still succeed on Neo4j once the #12258 AFFECTED_BY_IMAGE,
// AFFECTED_BY_WORKLOAD, and REFERENCES_ADVISORY edges hang off the group: a
// plain DELETE of a node that still has relationships fails the statement.
func TestBoltAdvisoryGroupDeleteSurvivesImpactAndAlertEdges(t *testing.T) {
	runner, w := openAdvisoryGroupLive(t)
	ctx := context.Background()
	suffix := fmt.Sprintf("12258-live-%d", time.Now().UnixNano())
	repo := "repository:" + suffix
	for _, tc := range []struct {
		name  string
		group advisorygroup.Group
	}{
		// Every member repository is absent: the edgeless delete path.
		{"edgeless", advisorygroup.Group{
			ID: "CVE-12258-a-" + suffix, CVEIDs: []string{"CVE-12258-a-" + suffix},
			Edges: []advisorygroup.Edge{{RepositoryID: "repository:absent-" + suffix, PackageID: "pkg:npm/a"}},
		}},
		// No membership at all: the empty retract path.
		{"empty", advisorygroup.Group{ID: "CVE-12258-b-" + suffix}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := tc.group.ID
			advisoryGroupLiveCleanup(t, runner, []string{id}, []string{repo})
			if err := boltWriteStatement(ctx, runner, `MERGE (g:AdvisoryGroup {id: $id})
MERGE (img:ContainerImage {digest: $digest}) MERGE (img)-[:AFFECTED_BY_IMAGE]->(g)
MERGE (wl:Workload {id: $workload}) MERGE (wl)-[:AFFECTED_BY_WORKLOAD]->(g)
MERGE (a:SecurityAlert {id: $alert}) MERGE (a)-[:REFERENCES_ADVISORY]->(g)`, map[string]any{
				"id": id, "digest": "sha256:" + id, "workload": "workload:" + id, "alert": "alert:" + id,
			}); err != nil {
				t.Fatalf("seed: %v", err)
			}
			t.Cleanup(func() {
				_ = boltWriteStatement(context.Background(), runner,
					`MATCH (n) WHERE n.digest = $digest OR n.id IN [$workload, $alert] DETACH DELETE n`,
					map[string]any{"digest": "sha256:" + id, "workload": "workload:" + id, "alert": "alert:" + id})
			})
			if _, err := w.ReconcileAdvisoryGroup(ctx, tc.group); err != nil {
				t.Fatalf("reconcile: %v", err)
			}
			nodes, err := boltCount(ctx, runner, `MATCH (g:AdvisoryGroup {id: $id}) RETURN count(g) AS count`, map[string]any{"id": id})
			if err != nil || nodes != 0 {
				t.Fatalf("group nodes = %d, %v; want the group deleted", nodes, err)
			}
		})
	}
}
