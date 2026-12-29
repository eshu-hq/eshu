// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workloadinstance

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
)

type recordingProvenanceGraph struct {
	calls []struct {
		cypher string
		params map[string]any
	}
	responses []struct {
		contains string
		rows     []map[string]any
		err      error
	}
}

func (g *recordingProvenanceGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	g.calls = append(g.calls, struct {
		cypher string
		params map[string]any
	}{cypher: cypher, params: params})
	for _, r := range g.responses {
		if strings.Contains(cypher, r.contains) {
			return r.rows, r.err
		}
	}
	return nil, nil
}

type recordedCypherWrite struct {
	cypher string
	params map[string]any
}

type recordingCypherWriter struct {
	calls []recordedCypherWrite
	err   error
}

func (e *recordingCypherWriter) Execute(_ context.Context, stmt contractwrite.Statement) error {
	e.calls = append(e.calls, recordedCypherWrite{cypher: stmt.Cypher, params: stmt.Parameters})
	return e.err
}

func TestGraphProvenanceWorkloadLookupCombinesImageAppliedAndExistingEnvs(t *testing.T) {
	t.Parallel()

	graph := &recordingProvenanceGraph{
		responses: []struct {
			contains string
			rows     []map[string]any
			err      error
		}{
			{
				contains: "-[:RUNS_IMAGE]->",
				rows: []map[string]any{{
					"target_cloud_uid":   "svc-ecs-1",
					"res_workload_id":    "workload:repo-app:api",
					"res_workload_name":  "api",
					"res_workload_kind":  "service",
					"res_classification": "service",
					"res_repo_id":        "repo-app",
				}},
			},
			{
				contains: "-[:AWS_lambda_function_uses_image]->",
				rows: []map[string]any{{
					"target_cloud_uid":   "fn-lambda-1",
					"res_workload_id":    "workload:repo-fn:worker",
					"res_workload_name":  "worker",
					"res_workload_kind":  "service",
					"res_classification": "service",
					"res_repo_id":        "repo-fn",
				}},
			},
			{
				contains: "MATCHES_STATE",
				rows: []map[string]any{
					{
						"target_cloud_uid":       "svc-ecs-1",
						"res_workload_id":        "workload:repo-app:api",
						"res_workload_name":      "api",
						"res_workload_kind":      "service",
						"res_classification":     "service",
						"res_repo_id":            "repo-app",
						"res_config_environment": "prod",
					},
					{
						"target_cloud_uid":       "svc-ambig-2",
						"res_workload_id":        "workload:repo-a:svc",
						"res_workload_name":      "svc",
						"res_repo_id":            "repo-a",
						"res_config_environment": "staging",
					},
					{
						"target_cloud_uid":       "svc-ambig-2",
						"res_workload_id":        "workload:repo-b:svc",
						"res_workload_name":      "svc",
						"res_repo_id":            "repo-b",
						"res_config_environment": "prod",
					},
				},
			},
			{
				contains: "INSTANCE_OF",
				rows: []map[string]any{
					{"res_workload_id": "workload:repo-fn:worker", "res_environment": "prod"},
					{"res_workload_id": "workload:repo-app:api", "res_environment": "prod", "res_evidence_source": ProvenanceEvidenceSource},
					{"res_workload_id": "workload:repo-app:api", "res_environment": "staging", "res_evidence_source": "reducer/workloads"},
				},
			},
		},
	}

	lookup := GraphProvenanceWorkloadLookup{Graph: graph}
	got, err := lookup.LookupProvenanceWorkloads(context.Background(), []ProvenanceTarget{
		{CloudResourceUID: "svc-ecs-1", ImageAnchorUIDs: []string{"task-ecs-1"}},
		{CloudResourceUID: "fn-lambda-1", ImageAnchorUIDs: []string{"fn-lambda-1"}},
		{CloudResourceUID: "svc-ambig-2"},
	})
	if err != nil {
		t.Fatalf("LookupProvenanceWorkloads() error = %v", err)
	}
	if len(got["svc-ecs-1"]) != 1 {
		t.Fatalf("svc-ecs-1 candidates = %+v, want 1", got["svc-ecs-1"])
	}
	ecsCand := got["svc-ecs-1"][0]
	if ecsCand.Source != ProvenanceSourceImageAndApplied || ecsCand.ConfigEnvironment != "prod" {
		t.Fatalf("ecsCand = %+v, want Source=image_and_applied ConfigEnvironment=prod", ecsCand)
	}
	if !reflect.DeepEqual(ecsCand.ExistingEnvironments, []string{"prod", "staging"}) {
		t.Fatalf("ecsCand.ExistingEnvironments = %v, want [prod staging]", ecsCand.ExistingEnvironments)
	}
	if !reflect.DeepEqual(ecsCand.ProvenanceEnvironments, []string{"prod"}) {
		t.Fatalf("ecsCand.ProvenanceEnvironments = %v, want [prod]", ecsCand.ProvenanceEnvironments)
	}
	fnCand := got["fn-lambda-1"][0]
	if fnCand.Source != ProvenanceSourceImageBuiltFrom || !reflect.DeepEqual(fnCand.ExistingEnvironments, []string{"prod"}) {
		t.Fatalf("fnCand = %+v, want ExistingEnvironments=[prod]", fnCand)
	}
	if len(fnCand.ProvenanceEnvironments) != 0 {
		t.Fatalf("fnCand.ProvenanceEnvironments = %v, want empty for non-provenance instance", fnCand.ProvenanceEnvironments)
	}
	if len(got["svc-ambig-2"]) != 2 {
		t.Fatalf("svc-ambig-2 candidates = %d, want 2 (deterministic ambiguity preserved)", len(got["svc-ambig-2"]))
	}
	var sawAppliedAsParam bool
	for _, call := range graph.calls {
		if strings.Contains(call.cypher, "MATCHES_STATE") {
			sawAppliedAsParam = true
			if gotType, _ := call.params["applied_as_edge_type"].(string); gotType != string(edgetype.AppliedAs) {
				t.Fatalf("applied_as_edge_type = %q, want %q", gotType, string(edgetype.AppliedAs))
			}
		}
	}
	if !sawAppliedAsParam {
		t.Fatal("expected MATCHES_STATE query call with applied_as_edge_type parameter")
	}
}

func TestGraphProvenanceWorkloadLookupFailsClosedOnError(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("neo4j timeout")
	graph := &recordingProvenanceGraph{
		responses: []struct {
			contains string
			rows     []map[string]any
			err      error
		}{{contains: "MATCHES_STATE", err: wantErr}},
	}
	lookup := GraphProvenanceWorkloadLookup{Graph: graph}
	if _, err := lookup.LookupProvenanceWorkloads(context.Background(), []ProvenanceTarget{{CloudResourceUID: "cr-1"}}); !errors.Is(err, wantErr) {
		t.Fatalf("error = %v, want wrapping %v", err, wantErr)
	}
}

func TestCypherProvenanceInstanceWriterWritesNodesAndRetractsSafely(t *testing.T) {
	t.Parallel()

	exec := &recordingCypherWriter{}
	graph := &recordingProvenanceGraph{
		responses: []struct {
			contains string
			rows     []map[string]any
			err      error
		}{{
			contains: "RETURN DISTINCT i.id AS res_instance_id",
			rows:     []map[string]any{{"res_instance_id": "workload-instance:repo-app:api:prod"}},
		}},
	}
	writer := CypherProvenanceInstanceWriter{Executor: exec, Graph: graph, BatchSize: 1}
	rows := []ProvenanceInstanceRow{
		{
			InstanceID:     "workload-instance:repo-app:api:prod",
			WorkloadID:     "workload:repo-app:api",
			WorkloadName:   "api",
			WorkloadKind:   "service",
			Classification: "service",
			Environment:    "prod",
			RepoID:         "repo-app",
			Provenance:     string(ProvenanceSourceImageBuiltFrom),
		},
		// Duplicate instance_id deduplicates deterministically.
		{
			InstanceID:  "workload-instance:repo-app:api:prod",
			WorkloadID:  "workload:repo-app:api",
			Environment: "prod",
		},
	}

	if err := writer.WriteWorkloadInstances(context.Background(), rows, "scope-aws-1", "gen-1", ProvenanceEvidenceSource); err != nil {
		t.Fatalf("WriteWorkloadInstances() error = %v", err)
	}
	if len(exec.calls) != 2 {
		t.Fatalf("write calls = %d, want 2 (node MERGE + INSTANCE_OF MERGE)", len(exec.calls))
	}
	if !strings.Contains(exec.calls[0].cypher, "ON CREATE SET i.type") {
		t.Fatalf("node write must use ON CREATE SET to avoid clobbering existing WorkloadInstances:\n%s", exec.calls[0].cypher)
	}
	if !strings.Contains(exec.calls[1].cypher, "WHERE i.evidence_source = row.evidence_source") {
		t.Fatalf("INSTANCE_OF edge write must guard node ownership:\n%s", exec.calls[1].cypher)
	}

	candidates, err := writer.FindRetractCandidateInstanceIDs(context.Background(), []string{"scope-aws-1"}, "reducer/workload-cloud-relationship", ProvenanceEvidenceSource)
	if err != nil {
		t.Fatalf("FindRetractCandidateInstanceIDs() error = %v", err)
	}
	if err := writer.RetractWorkloadInstances(context.Background(), []string{"scope-aws-1"}, candidates, "gen-2", ProvenanceEvidenceSource); err != nil {
		t.Fatalf("RetractWorkloadInstances() error = %v", err)
	}
	if len(exec.calls) != 3 {
		t.Fatalf("total calls = %d, want 3", len(exec.calls))
	}
	retractCall := exec.calls[2]
	if !strings.Contains(retractCall.cypher, "MATCH (i:WorkloadInstance {id: instance_id})") ||
		!strings.Contains(retractCall.cypher, "WHERE i.evidence_source = $evidence_source") ||
		!strings.Contains(retractCall.cypher, "NOT (i)-[:USES|RUNS_ON|DEPLOYMENT_SOURCE]-()") ||
		!strings.Contains(retractCall.cypher, "DETACH DELETE i") {
		t.Fatalf("retract cypher shape invalid:\n%s", retractCall.cypher)
	}
	if gotIDs, _ := retractCall.params["instance_ids"].([]string); !reflect.DeepEqual(gotIDs, []string{"workload-instance:repo-app:api:prod"}) {
		t.Fatalf("retract instance_ids = %v, want [workload-instance:repo-app:api:prod]", retractCall.params["instance_ids"])
	}
}

func TestCypherProvenanceInstanceWriterRetractMustBeIndexedAndOrphanSafe(t *testing.T) {
	t.Parallel()

	// F-03: retract must anchor on indexed WorkloadInstance.id ($instance_ids)
	// and never DETACH DELETE a node still referenced by runtime edges or other scopes.
	if strings.Contains(retractProvenanceWorkloadInstancesCypher, "MATCH (i:WorkloadInstance)\nWHERE i.scope_id IN $scope_ids") {
		t.Fatalf("retract cypher performs unindexed label scan + cross-scope DETACH DELETE:\n%s", retractProvenanceWorkloadInstancesCypher)
	}
	if !strings.Contains(retractProvenanceWorkloadInstancesCypher, "{id: instance_id}") {
		t.Fatalf("retract cypher must anchor on indexed WorkloadInstance.id:\n%s", retractProvenanceWorkloadInstancesCypher)
	}
	if !strings.Contains(retractProvenanceWorkloadInstancesCypher, "NOT (i)-[:USES|RUNS_ON|DEPLOYMENT_SOURCE]-()") {
		t.Fatalf("retract cypher must preserve nodes with remaining runtime edges:\n%s", retractProvenanceWorkloadInstancesCypher)
	}
}

func TestCypherProvenanceInstanceWriterFindCandidatesMustAnchorOnEvidenceSourceIndex(t *testing.T) {
	t.Parallel()

	if strings.Contains(findProvenanceRetractCandidateIDsCypher, "MATCH (i:WorkloadInstance)-[r:USES]->(:CloudResource)") {
		t.Fatalf("find-candidates cypher performs unindexed WorkloadInstance/CloudResource scan:\n%s", findProvenanceRetractCandidateIDsCypher)
	}
	if !strings.Contains(findProvenanceRetractCandidateIDsCypher, "MATCH (i:WorkloadInstance {evidence_source: $instance_evidence_source})") {
		t.Fatalf("find-candidates cypher must anchor on indexed WorkloadInstance.evidence_source:\n%s", findProvenanceRetractCandidateIDsCypher)
	}
	if !strings.Contains(findProvenanceRetractCandidateIDsCypher, "WHERE EXISTS {") ||
		!strings.Contains(findProvenanceRetractCandidateIDsCypher, "MATCH (i)-[r:USES]->(:CloudResource)") {
		t.Fatalf("find-candidates cypher must filter via bounded EXISTS USES traversal from anchored i:\n%s", findProvenanceRetractCandidateIDsCypher)
	}
}

type simWorkloadInstanceNode struct {
	id                 string
	evidenceSource     string
	scopeID            string
	provenanceScopeIDs []string
	usesScopes         map[string]int
	otherRuntimeEdges  int
}

type simProvenanceGraph struct {
	mu    sync.Mutex
	nodes map[string]*simWorkloadInstanceNode
}

func (g *simProvenanceGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !strings.Contains(cypher, "MATCH (i:WorkloadInstance {evidence_source: $instance_evidence_source})") ||
		!strings.Contains(cypher, "MATCH (i)-[r:USES]->(:CloudResource)") {
		return nil, nil
	}
	scopeSet := map[string]struct{}{}
	for _, s := range params["scope_ids"].([]string) {
		scopeSet[s] = struct{}{}
	}
	instSrc, _ := params["instance_evidence_source"].(string)
	var rows []map[string]any
	for _, node := range g.nodes {
		if node.evidenceSource != instSrc {
			continue
		}
		for s, cnt := range node.usesScopes {
			if _, ok := scopeSet[s]; ok && cnt > 0 {
				rows = append(rows, map[string]any{"res_instance_id": node.id})
				break
			}
		}
	}
	return rows, nil
}

func (g *simProvenanceGraph) Execute(_ context.Context, stmt contractwrite.Statement) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case strings.Contains(stmt.Cypher, "MERGE (i:WorkloadInstance {id: row.instance_id})"):
		for _, row := range stmt.Parameters["rows"].([]map[string]any) {
			id := row["instance_id"].(string)
			scopeID := row["scope_id"].(string)
			evSrc := row["evidence_source"].(string)
			node, exists := g.nodes[id]
			if !exists {
				node = &simWorkloadInstanceNode{
					id:                 id,
					evidenceSource:     evSrc,
					scopeID:            scopeID,
					provenanceScopeIDs: []string{scopeID},
					usesScopes:         map[string]int{},
				}
				g.nodes[id] = node
				continue
			}
			if node.evidenceSource == evSrc {
				seen := false
				for _, s := range node.provenanceScopeIDs {
					if s == scopeID {
						seen = true
						break
					}
				}
				if !seen {
					node.provenanceScopeIDs = append(node.provenanceScopeIDs, scopeID)
				}
			}
		}
	case strings.Contains(stmt.Cypher, "DETACH DELETE i"):
		if !strings.Contains(stmt.Cypher, "{id: instance_id}") {
			return errors.New("unindexed retract rejected")
		}
		scopeSet := map[string]struct{}{}
		for _, s := range stmt.Parameters["scope_ids"].([]string) {
			scopeSet[s] = struct{}{}
		}
		evSrc := stmt.Parameters["evidence_source"].(string)
		for _, id := range stmt.Parameters["instance_ids"].([]string) {
			node, ok := g.nodes[id]
			if !ok || node.evidenceSource != evSrc {
				continue
			}
			if len(node.provenanceScopeIDs) == 0 && node.scopeID != "" {
				node.provenanceScopeIDs = []string{node.scopeID}
			}
			kept := make([]string, 0, len(node.provenanceScopeIDs))
			for _, s := range node.provenanceScopeIDs {
				if _, rm := scopeSet[s]; !rm {
					kept = append(kept, s)
				}
			}
			node.provenanceScopeIDs = kept
			totalUSES := 0
			for _, c := range node.usesScopes {
				totalUSES += c
			}
			if len(node.provenanceScopeIDs) == 0 && totalUSES == 0 && node.otherRuntimeEdges == 0 {
				delete(g.nodes, id)
			}
		}
	}
	return nil
}

func (g *simProvenanceGraph) addUses(id, scopeID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if node, ok := g.nodes[id]; ok {
		node.usesScopes[scopeID]++
	}
}

func (g *simProvenanceGraph) retractUses(scopeID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, node := range g.nodes {
		delete(node.usesScopes, scopeID)
	}
}

func TestCypherProvenanceInstanceWriterCrossScopeContentionAndOrphanGC(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	sharedID := "workload-instance:repo-app:api:prod"
	workloadsOwnedID := "workload-instance:repo-app:worker:prod"
	sim := &simProvenanceGraph{
		nodes: map[string]*simWorkloadInstanceNode{
			workloadsOwnedID: {
				id:                 workloadsOwnedID,
				evidenceSource:     "reducer/workloads",
				scopeID:            "aws:111:us-east-1:ecs",
				provenanceScopeIDs: []string{"aws:111:us-east-1:ecs"},
				usesScopes:         map[string]int{"aws:111:us-east-1:ecs": 1},
			},
		},
	}
	writer := CypherProvenanceInstanceWriter{Executor: sim, Graph: sim}
	row := ProvenanceInstanceRow{
		InstanceID: sharedID, WorkloadID: "workload:repo-app:api", Environment: "prod",
	}

	scopeA := "aws:111:us-east-1:ecs"
	scopeB := "aws:111:us-east-1:lambda"

	// Scope A and Scope B both materialize the shared instance and write USES edges.
	if err := writer.WriteWorkloadInstances(ctx, []ProvenanceInstanceRow{row}, scopeA, "gen-a1", ProvenanceEvidenceSource); err != nil {
		t.Fatalf("WriteWorkloadInstances(scopeA) error = %v", err)
	}
	sim.addUses(sharedID, scopeA)
	if err := writer.WriteWorkloadInstances(ctx, []ProvenanceInstanceRow{row}, scopeB, "gen-b1", ProvenanceEvidenceSource); err != nil {
		t.Fatalf("WriteWorkloadInstances(scopeB) error = %v", err)
	}
	sim.addUses(sharedID, scopeB)

	// Concurrently: Scope A retracts (gen-a2 empty) while Scope B re-commits (gen-b2 still using sharedID),
	// exercising both orders including Scope A retracting between Scope B's WriteWorkloadInstances and addUses.
	var wg sync.WaitGroup
	wg.Add(2)
	errs := make(chan error, 4)
	go func() {
		defer wg.Done()
		cands, err := writer.FindRetractCandidateInstanceIDs(ctx, []string{scopeA}, "reducer/workload-cloud-relationship", ProvenanceEvidenceSource)
		if err != nil {
			errs <- err
			return
		}
		sim.retractUses(scopeA)
		if err := writer.RetractWorkloadInstances(ctx, []string{scopeA}, cands, "gen-a2", ProvenanceEvidenceSource); err != nil {
			errs <- err
		}
	}()
	go func() {
		defer wg.Done()
		sim.retractUses(scopeB)
		if err := writer.WriteWorkloadInstances(ctx, []ProvenanceInstanceRow{row}, scopeB, "gen-b2", ProvenanceEvidenceSource); err != nil {
			errs <- err
			return
		}
		sim.addUses(sharedID, scopeB)
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent contention error = %v", err)
	}

	sim.mu.Lock()
	sharedNode, sharedExists := sim.nodes[sharedID]
	var scopeBUsecnt int
	if sharedExists {
		scopeBUsecnt = sharedNode.usesScopes[scopeB]
	}
	sim.mu.Unlock()
	if !sharedExists || scopeBUsecnt != 1 {
		t.Fatalf("after Scope A retract, shared node must survive with Scope B USES edge: exists=%v scopeBUsecnt=%d", sharedExists, scopeBUsecnt)
	}

	// Scope B finally retracts too -> shared provenance instance is garbage-collected,
	// while reducer/workloads node remains untouched even if targeted explicitly.
	candsB, err := writer.FindRetractCandidateInstanceIDs(ctx, []string{scopeB}, "reducer/workload-cloud-relationship", ProvenanceEvidenceSource)
	if err != nil {
		t.Fatalf("FindRetractCandidateInstanceIDs(scopeB) error = %v", err)
	}
	sort.Strings(candsB)
	sim.retractUses(scopeB)
	if err := writer.RetractWorkloadInstances(ctx, []string{scopeB}, append(candsB, workloadsOwnedID), "gen-b3", ProvenanceEvidenceSource); err != nil {
		t.Fatalf("RetractWorkloadInstances(scopeB) error = %v", err)
	}

	sim.mu.Lock()
	_, sharedStillThere := sim.nodes[sharedID]
	_, workloadsStillThere := sim.nodes[workloadsOwnedID]
	sim.mu.Unlock()
	if sharedStillThere {
		t.Fatalf("shared provenance node %s should have been deleted once all scopes retracted", sharedID)
	}
	if !workloadsStillThere {
		t.Fatalf("reducer/workloads node %s must never be deleted by provenance retract", workloadsOwnedID)
	}
}
