// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package advisory

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher/testkit"

	advisorygroup "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory/group"
)

// advisoryGroupImpactSeedCypher hangs one AFFECTED_BY_IMAGE, one
// AFFECTED_BY_WORKLOAD, and one REFERENCES_ADVISORY edge off the group, the
// #12258 edges that make a plain DELETE of the group fail on Neo4j.
const advisoryGroupImpactSeedCypher = `MERGE (g:AdvisoryGroup {id: $id})
MERGE (img:ContainerImage {digest: $digest}) MERGE (img)-[:AFFECTED_BY_IMAGE]->(g)
MERGE (wl:Workload {id: $workload}) MERGE (wl)-[:AFFECTED_BY_WORKLOAD]->(g)
MERGE (a:SecurityAlert {id: $alert}) MERGE (a)-[:REFERENCES_ADVISORY]->(g)`

// TestBoltAdvisoryGroupDeleteSurvivesImpactAndAlertEdges proves both group
// node deletes succeed on Neo4j with and without edges on the group: the
// edgeless delete once the #12258 impact and alert edges hang off it, the
// empty retract on a group that carries AFFECTED_BY membership plus those
// edges, and the empty retract on a group node with no edge at all. Each
// case asserts the group and every edge on it are gone while the peer
// nodes, which are other writers' truth, survive.
func TestBoltAdvisoryGroupDeleteSurvivesImpactAndAlertEdges(t *testing.T) {
	runner, w := openAdvisoryGroupLive(t)
	ctx := context.Background()
	suffix := fmt.Sprintf("12258-live-%d", time.Now().UnixNano())
	repo := "repository:" + suffix
	for _, tc := range []struct {
		name string
		// impact seeds the AFFECTED_BY_IMAGE, AFFECTED_BY_WORKLOAD, and
		// REFERENCES_ADVISORY edges; member seeds one AFFECTED_BY edge
		// from a present Repository.
		impact, member bool
		group          advisorygroup.Group
	}{
		// Every member repository is absent: the edgeless delete path.
		{name: "edgeless_delete_with_impact_edges", impact: true, group: advisorygroup.Group{
			ID: "CVE-12258-a-" + suffix, CVEIDs: []string{"CVE-12258-a-" + suffix},
			Edges: []advisorygroup.Edge{{RepositoryID: "repository:absent-" + suffix, PackageID: "pkg:npm/a"}},
		}},
		// No membership at all on a group with every edge family: the
		// empty retract path on an edge-bearing node.
		{
			name: "empty_retract_with_member_and_impact_edges", impact: true, member: true,
			group: advisorygroup.Group{ID: "CVE-12258-b-" + suffix},
		},
		// No membership on a node with no edge: the empty retract path on
		// an edgeless node, where the OPTIONAL MATCH binds nothing.
		{
			name:  "empty_retract_on_edgeless_node",
			group: advisorygroup.Group{ID: "CVE-12258-c-" + suffix},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := tc.group.ID
			params := map[string]any{
				"id": id, "digest": "sha256:" + id, "workload": "workload:" + id, "alert": "alert:" + id, "repo": repo,
			}
			advisoryGroupLiveCleanup(t, runner, []string{id}, []string{repo})
			t.Cleanup(func() {
				_ = testkit.BoltWriteStatement(context.Background(), runner,
					`MATCH (n) WHERE n.digest = $digest OR n.id IN [$workload, $alert] DETACH DELETE n`, params)
			})
			seed := `MERGE (g:AdvisoryGroup {id: $id})`
			if tc.impact {
				seed = advisoryGroupImpactSeedCypher
			}
			if err := testkit.BoltWriteStatement(ctx, runner, seed, params); err != nil {
				t.Fatalf("seed group: %v", err)
			}
			if tc.member {
				if err := testkit.BoltWriteStatement(ctx, runner, `MATCH (g:AdvisoryGroup {id: $id})
MERGE (r:Repository {id: $repo}) MERGE (r)-[:AFFECTED_BY {package_id: 'pkg:npm/a'}]->(g)`, params); err != nil {
					t.Fatalf("seed membership: %v", err)
				}
			}
			wantEdges := int64(0)
			if tc.impact {
				wantEdges += 3
			}
			if tc.member {
				wantEdges++
			}
			before, err := testkit.BoltCount(ctx, runner, `MATCH (:AdvisoryGroup {id: $id})-[e]-() RETURN count(e) AS count`, params)
			if err != nil || before != wantEdges {
				t.Fatalf("seeded group edges = %d, %v; want %d", before, err, wantEdges)
			}
			if _, err := w.ReconcileAdvisoryGroup(ctx, tc.group); err != nil {
				t.Fatalf("reconcile: %v", err)
			}
			nodes, err := testkit.BoltCount(ctx, runner, `MATCH (g:AdvisoryGroup {id: $id}) RETURN count(g) AS count`, params)
			if err != nil || nodes != 0 {
				t.Fatalf("group nodes = %d, %v; want the group deleted", nodes, err)
			}
			orphanEdges, err := testkit.BoltCount(ctx, runner, `MATCH (n)-[e:AFFECTED_BY|AFFECTED_BY_IMAGE|AFFECTED_BY_WORKLOAD|REFERENCES_ADVISORY]->()
WHERE n.digest = $digest OR n.id IN [$workload, $alert, $repo] RETURN count(e) AS count`, params)
			if err != nil || orphanEdges != 0 {
				t.Fatalf("edges left on peers = %d, %v; want every group edge detached", orphanEdges, err)
			}
			peers, err := testkit.BoltCount(ctx, runner, `MATCH (n) WHERE n.digest = $digest OR n.id IN [$workload, $alert, $repo] RETURN count(n) AS count`, params)
			wantPeers := int64(0)
			if tc.impact {
				wantPeers += 3
			}
			if tc.member {
				wantPeers++
			}
			if err != nil || peers != wantPeers {
				t.Fatalf("peer nodes = %d, %v; want %d (only the group goes)", peers, err, wantPeers)
			}
		})
	}
}
