// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package topology

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/graph"
	k8squery "github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// profileAnchorKinds names one live kind per topology anchor label, so the
// proof plans every statement GraphTopologyReader can run.
var profileAnchorKinds = map[string]string{
	"Deployment": "p-w", "Namespace": "p-ns", "Service": "p-svc", "Ingress": "p-ing",
	"HTTPRoute": "p-route", "Node": "p-node", "PersistentVolumeClaim": "p-pvc",
	"Secret": "p-sec", "ExternalSecret": "p-es", "Application": "p-app",
}

// profileSeed builds a topology where every hop has a neighbor.
const profileSeed = `
MERGE (ns:KubernetesNamespace {uid: 'p-ns'}) SET ns.cluster_id = 'p-c', ns.namespace = 'payments', ns.name = 'payments'
MERGE (w:KubernetesWorkload {uid: 'p-w'}) SET w.cluster_id = 'p-c', w.namespace = 'payments', w.name = 'web'
MERGE (pod:KubernetesWorkload {uid: 'p-pod'}) SET pod.cluster_id = 'p-c', pod.namespace = 'payments', pod.name = 'web-1'
MERGE (svc:KubernetesService {uid: 'p-svc'}) SET svc.cluster_id = 'p-c', svc.namespace = 'payments'
MERGE (ing:KubernetesIngress {uid: 'p-ing'}) SET ing.cluster_id = 'p-c', ing.namespace = 'payments'
MERGE (route:KubernetesGatewayRoute {uid: 'p-route'}) SET route.cluster_id = 'p-c', route.namespace = 'payments'
MERGE (node:KubernetesNode {uid: 'p-node'}) SET node.cluster_id = 'p-c'
MERGE (pvc:KubernetesPVC {uid: 'p-pvc'}) SET pvc.cluster_id = 'p-c', pvc.namespace = 'payments'
MERGE (sec:KubernetesSecret {uid: 'p-sec'}) SET sec.cluster_id = 'p-c', sec.namespace = 'payments'
MERGE (es:KubernetesExternalSecret {uid: 'p-es'}) SET es.cluster_id = 'p-c', es.namespace = 'payments'
MERGE (app:KubernetesGitOpsApplication {uid: 'p-app'}) SET app.cluster_id = 'p-c', app.namespace = 'argocd'
MERGE (cr:CloudResource {uid: 'p-cr'})
MERGE (dns:DNSRecord {uid: 'p-dns'})
MERGE (repo:Repository {id: 'p-repo'})
MERGE (wi:WorkloadInstance {id: 'p-wi'})
MERGE (sa:SecretsIAMServiceAccount {uid: 'p-sa'})
MERGE (img:ContainerImage {uid: 'p-img'})
MERGE (w)-[:OWNS_WORKLOAD {evidence_source: 'p', resolution_method: 'p'}]->(pod)
MERGE (svc)-[:SELECTS_POD {evidence_source: 'p', resolution_method: 'p'}]->(w)
MERGE (ing)-[:ROUTES_TO_SERVICE {evidence_source: 'p', resolution_method: 'p'}]->(svc)
MERGE (route)-[:ROUTES_TO_SERVICE {evidence_source: 'p', resolution_method: 'p'}]->(svc)
MERGE (svc)-[:EXPOSED_VIA {evidence_source: 'p', resolution_method: 'p'}]->(cr)
MERGE (ing)-[:EXPOSED_VIA {evidence_source: 'p', resolution_method: 'p'}]->(dns)
MERGE (svc)-[:EXPOSED_VIA {evidence_source: 'p', resolution_method: 'p'}]->(dns)
MERGE (route)-[:USES_SECRET_REF {evidence_source: 'p', resolution_method: 'p'}]->(sec)
MERGE (w)-[:SCHEDULED_ON {evidence_source: 'p', resolution_method: 'p'}]->(node)
MERGE (node)-[:BACKED_BY {evidence_source: 'p', resolution_method: 'p'}]->(cr)
MERGE (w)-[:MOUNTS_PVC {evidence_source: 'p', resolution_method: 'p'}]->(pvc)
MERGE (pvc)-[:BACKED_BY {evidence_source: 'p', resolution_method: 'p'}]->(cr)
MERGE (w)-[:USES_SECRET_REF {evidence_source: 'p', resolution_method: 'p'}]->(sec)
MERGE (es)-[:MATERIALIZES_SECRET {evidence_source: 'p', resolution_method: 'p'}]->(sec)
MERGE (es)-[:READS_REMOTE_SECRET {evidence_source: 'p', resolution_method: 'p'}]->(cr)
MERGE (w)-[:SECRETS_IAM_USES_SERVICE_ACCOUNT {evidence_source: 'p', resolution_method: 'p'}]->(sa)
MERGE (app)-[:SYNCS_RESOURCE {evidence_source: 'p', resolution_method: 'p'}]->(w)
MERGE (app)-[:DEPLOYS_FROM {evidence_source: 'p', resolution_method: 'p'}]->(repo)
MERGE (w)-[:BINDS_LIVE_WORKLOAD {evidence_source: 'p', resolution_method: 'p'}]->(wi)
MERGE (w)-[:RUNS_IMAGE {evidence_source: 'p', resolution_method: 'p'}]->(img)`

// profileNoise adds many same-label nodes in another cluster, so a label
// scan is never the cheaper plan.
const profileNoise = `
UNWIND range(1, $n) AS i
MERGE (ns:KubernetesNamespace {uid: 'p-noise-ns-' + toString(i)}) SET ns.cluster_id = 'p-noise', ns.namespace = 'ns-' + toString(i)
MERGE (w:KubernetesWorkload {uid: 'p-noise-w-' + toString(i)}) SET w.cluster_id = 'p-noise', w.namespace = 'ns-' + toString(i % 20)
MERGE (s:KubernetesService {uid: 'p-noise-s-' + toString(i)}) SET s.cluster_id = 'p-noise', s.namespace = 'ns-' + toString(i % 20)
MERGE (a:KubernetesGitOpsApplication {uid: 'p-noise-a-' + toString(i)}) SET a.cluster_id = 'p-noise'
MERGE (r:Repository {id: 'p-noise-r-' + toString(i)})
MERGE (c:CloudResource {uid: 'p-noise-cr-' + toString(i)})
MERGE (d:DNSRecord {uid: 'p-noise-dns-' + toString(i)})
MERGE (s)-[:SELECTS_POD]->(w)
MERGE (s)-[:EXPOSED_VIA]->(c)
MERGE (s)-[:EXPOSED_VIA]->(d)
MERGE (a)-[:SYNCS_RESOURCE]->(w)
MERGE (a)-[:DEPLOYS_FROM]->(r)`

// TestKubernetesTopologyReaderProfileLive plans, on live Neo4j, every
// statement GraphTopologyReader runs, both repo binding statements and every
// CloudResource and DNSRecord target binding statement, and
// requires each to start from an index seek and never scan a whole label.
// A positive control then reads the seeded neighborhood through the
// production reader.
func TestKubernetesTopologyReaderProfileLive(t *testing.T) {
	ctx := context.Background()
	runner := openLiveRunner(t)
	if err := graph.EnsureSchema(ctx, runner, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("graph.EnsureSchema: %v", err)
	}
	cleanup := func() {
		_ = runner.Execute(context.Background(), sourcecypher.Statement{
			Cypher: `MATCH (n) WHERE n.uid STARTS WITH 'p-' OR n.id STARTS WITH 'p-' DETACH DELETE n`,
		})
	}
	t.Cleanup(cleanup)
	cleanup()
	if err := runner.Execute(ctx, sourcecypher.Statement{Cypher: profileSeed}); err != nil {
		t.Fatalf("seed topology: %v", err)
	}
	if err := runner.Execute(ctx, sourcecypher.Statement{Cypher: profileNoise, Parameters: map[string]any{"n": 400}}); err != nil {
		t.Fatalf("seed noise: %v", err)
	}
	// A constraint created moments ago carries zero-row statistics, and the
	// planner then scans the whole uid index instead of seeking it. A running
	// graph re-samples through db.index_sampling.* and replans through
	// dbms.cypher.statistics_divergence_threshold; resample here so the plan
	// is the one a populated graph gets.
	if err := runner.Execute(ctx, sourcecypher.Statement{Cypher: "CALL db.prepareForReplanning()"}); err != nil {
		t.Fatalf("refresh planner statistics: %v", err)
	}

	type plan struct {
		name   string
		cypher string
		params map[string]any
	}
	var plans []plan
	grants := map[string]k8squery.ResourceGrant{
		"unscoped": {AllScopes: true},
		"scoped":   {AllowedScopeIDs: []string{"p-scope"}, AllowedRepositoryIDs: []string{"p-repo"}},
	}
	withGrant := func(name, cypher string, params map[string]any) {
		for mode, grant := range grants {
			copied := make(map[string]any, len(params))
			for k, v := range params {
				copied[k] = v
			}
			plans = append(plans, plan{name + " " + mode, cypher, k8squery.TopologyGrantParams(grant, copied)})
		}
	}
	for kind, uid := range profileAnchorKinds {
		label, ok := k8squery.GraphLabelForKind(kind)
		if !ok {
			t.Fatalf("kind %s has no graph label", kind)
		}
		statements := k8squery.TopologyCypherFor(label)
		if len(statements) == 0 {
			t.Fatalf("label %s has no topology statements", label)
		}
		for i, stmt := range statements {
			withGrant(fmt.Sprintf("%s hop %d", label, i), stmt, map[string]any{"uid": uid, "limit": 26})
			requireWithheldSkippedUnscoped(t, runner, label, i, stmt, uid)
		}
	}
	for i, stmt := range k8squery.RepoBindingCypher() {
		withGrant(fmt.Sprintf("repo binding %d", i), stmt, map[string]any{"repo_id": "p-repo", "limit": 501})
	}
	targetUIDs := map[string]string{"CloudResource": "p-cr", "DNSRecord": "p-dns"}
	for label, uid := range targetUIDs {
		for i, stmt := range k8squery.TargetBindingCypherFor(label) {
			withGrant(fmt.Sprintf("%s target binding %d", label, i), stmt, map[string]any{"uid": uid, "limit": 501})
		}
	}

	for _, p := range plans {
		ops := runner.profileOps(t, p.cypher, p.params)
		t.Logf("PROFILE %s: %s", p.name, ops)
		if !strings.Contains(ops, "NodeUniqueIndexSeek") && !strings.Contains(ops, "NodeIndexSeek") {
			t.Errorf("%s does not anchor on an index seek: %s\n%s", p.name, ops, p.cypher)
		}
		for _, scan := range []string{"AllNodesScan", "NodeByLabelScan", "CartesianProduct"} {
			if strings.Contains(ops, scan) {
				t.Errorf("%s plans %s: %s\n%s", p.name, scan, ops, p.cypher)
			}
		}
	}

	reader := k8squery.GraphTopologyReader{Graph: liveGraphQuery{runner}}
	all := k8squery.ResourceGrant{AllScopes: true}
	read, err := reader.ReadTopology(ctx, "KubernetesWorkload", "p-w", all, 26)
	if err != nil {
		t.Fatalf("ReadTopology: %v", err)
	}
	seen := map[string]bool{}
	for _, n := range read.Neighbors {
		seen[n.ID] = true
	}
	for _, want := range []string{"p-ns", "p-pod", "p-svc", "p-ing", "p-route", "p-node", "p-pvc", "p-sec", "p-es", "p-cr", "p-dns", "p-sa", "p-app", "p-repo", "p-wi", "p-img"} {
		if !seen[want] {
			t.Errorf("ReadTopology(p-w) missing neighbor %s; got %v", want, seen)
		}
	}
	binding, err := reader.BindRepoLiveObjects(ctx, "p-repo", all, 500)
	if err != nil {
		t.Fatalf("BindRepoLiveObjects: %v", err)
	}
	if len(binding.Keys) != 2 || binding.Truncated {
		t.Fatalf("BindRepoLiveObjects(p-repo) = %+v, want the application and its synced workload", binding)
	}
	for label, want := range map[string]map[string]bool{
		"CloudResource": {"p-node": true, "p-pvc": true, "p-svc": true, "p-es": true},
		"DNSRecord":     {"p-svc": true, "p-ing": true},
	} {
		target, err := reader.BindTargetLiveObjects(ctx, label, targetUIDs[label], all, 500)
		if err != nil {
			t.Fatalf("BindTargetLiveObjects(%s): %v", label, err)
		}
		got := map[string]bool{}
		for _, k := range target.Keys {
			got[k.ObjectID] = true
		}
		if len(got) != len(want) || target.Truncated {
			t.Fatalf("BindTargetLiveObjects(%s %s) = %+v, want exactly %v", label, targetUIDs[label], target, want)
		}
		for id := range want {
			if !got[id] {
				t.Errorf("BindTargetLiveObjects(%s) missing bridged live object %s; got %v", label, id, got)
			}
		}
	}
}

// requireWithheldSkippedUnscoped pins that an unscoped caller pays nothing
// for the withheld count: the full hop statement costs the same database hits
// as its granted branch alone, so NOT $all_scopes stops the count branch
// before it expands.
func requireWithheldSkippedUnscoped(t *testing.T, runner *liveRunner, label string, hop int, stmt, uid string) {
	t.Helper()
	if strings.HasSuffix(stmt, "RETURN neighbors, 0 AS withheld") {
		return
	}
	split := strings.LastIndex(stmt, "\nCALL {")
	if split <= strings.Index(stmt, "CALL {") {
		t.Fatalf("%s hop %d has no withheld subquery:\n%s", label, hop, stmt)
	}
	params := func() map[string]any {
		return k8squery.TopologyGrantParams(k8squery.ResourceGrant{AllScopes: true}, map[string]any{"uid": uid, "limit": 26})
	}
	full := runner.profileDBHits(t, stmt, params())
	granted := runner.profileDBHits(t, stmt[:split]+"\nRETURN neighbors", params())
	if full != granted {
		t.Errorf("%s hop %d: unscoped withheld branch costs %d db hits (full %d, granted %d)", label, hop, full-granted, full, granted)
	}
}

// profileDBHits returns the total database hits of PROFILE cypher.
func (r *liveRunner) profileDBHits(t *testing.T, cypher string, params map[string]any) int64 {
	t.Helper()
	session := r.driver.NewSession(context.Background(), neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeRead, DatabaseName: r.database})
	defer func() { _ = session.Close(context.Background()) }()
	res, err := session.Run(context.Background(), "PROFILE "+cypher, params)
	if err != nil {
		t.Fatalf("PROFILE %q: %v", cypher, err)
	}
	summary, err := res.Consume(context.Background())
	if err != nil || summary.Profile() == nil {
		t.Fatalf("PROFILE %q: summary=%v err=%v", cypher, summary, err)
	}
	var walk func(p neo4jdriver.ProfiledPlan) int64
	walk = func(p neo4jdriver.ProfiledPlan) int64 {
		hits := p.DbHits()
		for _, child := range p.Children() {
			hits += walk(child)
		}
		return hits
	}
	return walk(summary.Profile())
}

// liveGraphQuery adapts the live Bolt session to the read-only
// querycontract.GraphQuery port GraphTopologyReader takes.
type liveGraphQuery struct{ runner *liveRunner }

func (q liveGraphQuery) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	session := q.runner.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeRead, DatabaseName: q.runner.database})
	defer func() { _ = session.Close(ctx) }()
	res, err := session.Run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	records, err := res.Collect(ctx)
	if err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0, len(records))
	for _, rec := range records {
		rows = append(rows, rec.AsMap())
	}
	return rows, nil
}

func (q liveGraphQuery) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := q.Run(ctx, cypher, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}
