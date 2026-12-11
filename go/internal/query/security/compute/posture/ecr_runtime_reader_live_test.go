// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package posture

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/reducer/internetexposure"
	"github.com/eshu-hq/eshu/go/internal/security/exposure"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

type liveNeo4jGraphQuery struct {
	driver   neo4jdriver.DriverWithContext
	database string
}

func (q liveNeo4jGraphQuery) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	res, err := neo4jdriver.ExecuteQuery(ctx, q.driver, cypher, params,
		neo4jdriver.EagerResultTransformer, neo4jdriver.ExecuteQueryWithDatabase(q.database))
	if err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0, len(res.Records))
	for _, rec := range res.Records {
		rows = append(rows, rec.AsMap())
	}
	return rows, nil
}

func (q liveNeo4jGraphQuery) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := q.Run(ctx, cypher, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func collectProfileStats(plan neo4jdriver.ProfiledPlan) (ops map[string]int, totalHits int64, seekDetails []string) {
	ops = map[string]int{}
	var walk func(p neo4jdriver.ProfiledPlan)
	walk = func(p neo4jdriver.ProfiledPlan) {
		if p == nil {
			return
		}
		op := p.Operator()
		if idx := strings.IndexByte(op, '@'); idx >= 0 {
			op = op[:idx]
		}
		if strings.Contains(op, "Scan") || strings.Contains(op, "Seek") {
			seekDetails = append(seekDetails, fmt.Sprintf("%s(hits=%d,rows=%d,%v)", op, p.DbHits(), p.Records(), p.Arguments()["Details"]))
		}
		ops[op]++
		totalHits += p.DbHits()
		for _, child := range p.Children() {
			walk(child)
		}
	}
	walk(plan)
	return ops, totalHits, seekDetails
}

func formatOperators(ops map[string]int) string {
	keys := make([]string, 0, len(ops))
	for k := range ops {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", k, ops[k]))
	}
	return strings.Join(parts, ", ")
}

func profileCypher(ctx context.Context, driver neo4jdriver.DriverWithContext, database, cypher string, params map[string]any) (int, int64, map[string]int, []string, time.Duration, error) {
	start := time.Now()
	res, err := neo4jdriver.ExecuteQuery(ctx, driver, "PROFILE "+cypher, params,
		neo4jdriver.EagerResultTransformer, neo4jdriver.ExecuteQueryWithDatabase(database))
	elapsed := time.Since(start)
	if err != nil {
		return 0, 0, nil, nil, elapsed, err
	}
	ops, hits, details := collectProfileStats(res.Summary.Profile())
	return len(res.Records), hits, ops, details, elapsed, nil
}

// TestLiveNeo4jECRRuntimeReaderProfileAndSemantics verifies indexed Neo4j
// execution plans (NodeIndexSeek with zero NodeByLabelScan/AllNodesScan),
// bounded dbHits at a full 100-digest chunk against a fleet-scale graph (5,000+
// CloudResource nodes, 1,000 OCI nodes, 500 KubernetesWorkloads, plus a 50-ref
// shared base image), and end-to-end ListECRRuntimeReferences decoding & scope
// isolation (#12550).
func TestLiveNeo4jECRRuntimeReaderProfileAndSemantics(t *testing.T) {
	uri := strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	if uri == "" {
		t.Skip("ESHU_NEO4J_URI not set")
	}
	if backend := strings.ToLower(strings.TrimSpace(os.Getenv("ESHU_LIVE_GRAPH_BACKEND"))); backend != "neo4j" {
		t.Skip("live Neo4j PROFILE test requires ESHU_LIVE_GRAPH_BACKEND=neo4j")
	}
	database := strings.TrimSpace(os.Getenv("ESHU_LIVE_GRAPH_DATABASE"))
	if database == "" {
		database = "neo4j"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	driver, err := neo4jdriver.NewDriverWithContext(uri, neo4jdriver.NoAuth())
	if err != nil {
		t.Fatalf("open neo4j driver: %v", err)
	}
	defer func() { _ = driver.Close(ctx) }()

	// Apply canonical Neo4j schema statements (including cloud_resource_running_image_digest).
	stmts, err := graph.SchemaStatementsForBackend(graph.SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("SchemaStatementsForBackend: %v", err)
	}
	for _, stmt := range stmts {
		if _, err := neo4jdriver.ExecuteQuery(ctx, driver, stmt, nil,
			neo4jdriver.EagerResultTransformer, neo4jdriver.ExecuteQueryWithDatabase(database)); err != nil {
			t.Fatalf("apply schema stmt %q: %v", stmt, err)
		}
	}
	if _, err := neo4jdriver.ExecuteQuery(ctx, driver, "CALL db.awaitIndexes(30)", nil,
		neo4jdriver.EagerResultTransformer, neo4jdriver.ExecuteQueryWithDatabase(database)); err != nil {
		t.Fatalf("await indexes: %v", err)
	}

	const prefix = "live-12550:"
	defer func() {
		_, _ = neo4jdriver.ExecuteQuery(context.Background(), driver,
			`MATCH (n) WHERE n.uid STARTS WITH $p DETACH DELETE n`,
			map[string]any{"p": prefix},
			neo4jdriver.EagerResultTransformer, neo4jdriver.ExecuteQueryWithDatabase(database))
	}()

	// Seed fleet-scale cardinality: 5,000 CloudResource noise nodes + 200 ECS/Lambda
	// image-bearing nodes + 50-workload shared base image + 1,000 ContainerImage
	// / Index / Descriptor nodes + 500 KubernetesWorkload nodes.
	seedQueries := []struct {
		cypher string
		params map[string]any
	}{
		{
			cypher: `UNWIND range(1, 5000) AS i
CREATE (:CloudResource {
  uid: $p + 'noise:' + toString(i),
  resource_type: CASE WHEN i % 2 = 0 THEN 'aws_ec2_instance' ELSE 'aws_ecs_task' END,
  scope_id: 'scope-noise',
  running_image_digest: CASE WHEN i % 10 = 0 THEN 'sha256:' + substring(toString(i) + '0000000000000000000000000000000000000000000000000000000000000000', 0, 64) ELSE '' END,
  state: 'RUNNING'
})`,
			params: map[string]any{"p": prefix},
		},
		{
			cypher: `UNWIND range(1, 1000) AS i
WITH i, 'sha256:' + substring(toString(100000 + i) + 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', 0, 64) AS d
CREATE (img:ContainerImage:OciImageManifest {uid: $p + 'img:' + toString(i), digest: d})
FOREACH (_ IN CASE WHEN i <= 150 THEN [1] ELSE [] END |
  CREATE (r:CloudResource {
    uid: $p + 'lambda:' + toString(i),
    resource_type: 'aws_lambda_function',
    scope_id: CASE WHEN i <= 100 THEN 'scope-a' ELSE 'scope-other' END,
    running_image_digest: d,
    running_image_ref: '111111111111.dkr.ecr.us-east-1.amazonaws.com/fn@' + d,
    exposure_tier: CASE WHEN i % 3 = 0 THEN 'PUBLIC-DIRECT+REACHABLE' ELSE 'PRIVATE' END,
    open_internet_ports: CASE WHEN i % 3 = 0 THEN [443] ELSE [] END,
    state: 'Active'
  })-[:AWS_lambda_function_uses_image {scope_id: CASE WHEN i <= 100 THEN 'scope-a' ELSE 'scope-other' END}]->(img)
)
FOREACH (_ IN CASE WHEN i <= 500 THEN [1] ELSE [] END |
  CREATE (w:KubernetesWorkload {uid: $p + 'k8s:' + toString(i)})
  CREATE (w)-[:RUNS_IMAGE {
    scope_id: CASE WHEN i <= 80 THEN 'scope-a' ELSE 'scope-other' END,
    evidence_source: 'reducer/kubernetes-correlation',
    resolution_mode: 'digest',
    source_digest: d
  }]->(img)
)`,
			params: map[string]any{"p": prefix},
		},
		{
			// Worst-case shared base image (digest #1) referenced by 50 ECS tasks across scope-a.
			cypher: `MATCH (img:ContainerImage {uid: $p + 'img:1'})
UNWIND range(1, 50) AS j
CREATE (t:CloudResource {
  uid: $p + 'shared-ecs:' + toString(j),
  resource_type: 'aws_ecs_task',
  scope_id: 'scope-a',
  running_image_digest: img.digest,
  running_image_ref: '111111111111.dkr.ecr.us-east-1.amazonaws.com/base@' + img.digest,
  exposure_tier: 'PUBLIC-VIA-LB+REACHABLE',
  open_internet_ports: [80, 443],
  state: 'RUNNING'
})-[:RUNS_IMAGE {scope_id: 'scope-a'}]->(img)`,
			params: map[string]any{"p": prefix},
		},
	}
	for _, sq := range seedQueries {
		if _, err := neo4jdriver.ExecuteQuery(ctx, driver, sq.cypher, sq.params,
			neo4jdriver.EagerResultTransformer, neo4jdriver.ExecuteQueryWithDatabase(database)); err != nil {
			t.Fatalf("seed graph: %v", err)
		}
	}

	// Build a full 100-digest chunk: 90 present in scope-a + 10 unused digests.
	digests := make([]string, 0, ecrRuntimeDigestChunkSize)
	for i := 1; i <= 90; i++ {
		d := fmt.Sprintf("sha256:%s", fmt.Sprintf("%d%s", 100000+i, strings.Repeat("a", 64))[:64])
		digests = append(digests, d)
	}
	for i := 1; i <= 10; i++ {
		digests = append(digests, fmt.Sprintf("sha256:%064x", 900000+i))
	}

	params := map[string]any{
		"digests":         digests,
		"scope_ids":       []string{"scope-a"},
		"scoped":          true,
		"resource_types":  []string{ecrRuntimeCloudResourceType, "aws_lambda_function"},
		"evidence_source": ecrRuntimeK8sEvidenceSource,
		"resolution_mode": ecrRuntimeK8sResolutionMode,
		"limit":           ecrRuntimeMaxRowsPerQuery,
	}

	// 1. PROFILE with cloud_resource_running_image_digest index PRESENT.
	cloudRowsWithIdx, cloudHitsWithIdx, cloudOpsWithIdx, cloudDetails, cloudDurWithIdx, err := profileCypher(ctx, driver, database, ecrRuntimeCloudCypher, params)
	if err != nil {
		t.Fatalf("PROFILE cloud (with index): %v", err)
	}
	k8sRows, k8sHits, k8sOps, k8sDetails, k8sDur, err := profileCypher(ctx, driver, database, ecrRuntimeKubernetesCypher, params)
	if err != nil {
		t.Fatalf("PROFILE k8s: %v", err)
	}
	t.Logf("PROFILE_WITH_INDEX cloud: rows=%d dbHits=%d elapsed=%s ops=[%s] seeks=%v", cloudRowsWithIdx, cloudHitsWithIdx, cloudDurWithIdx, formatOperators(cloudOpsWithIdx), cloudDetails)
	t.Logf("PROFILE_WITH_INDEX k8s:   rows=%d dbHits=%d elapsed=%s ops=[%s] seeks=%v", k8sRows, k8sHits, k8sDur, formatOperators(k8sOps), k8sDetails)

	for name, ops := range map[string]map[string]int{"cloud": cloudOpsWithIdx, "k8s": k8sOps} {
		for _, forbidden := range []string{"AllNodesScan", "NodeByLabelScan", "NodeIndexScan"} {
			if ops[forbidden] > 0 {
				t.Fatalf("%s PROFILE used forbidden operator %s: %s", name, forbidden, formatOperators(ops))
			}
		}
		if ops["NodeIndexSeek"] == 0 {
			t.Fatalf("%s PROFILE expected NodeIndexSeek, got %s", name, formatOperators(ops))
		}
	}
	if cloudHitsWithIdx > 5000 {
		t.Fatalf("cloud PROFILE dbHits = %d exceeds stop threshold 5000", cloudHitsWithIdx)
	}
	if k8sHits > 2000 {
		t.Fatalf("k8s PROFILE dbHits = %d exceeds stop threshold 2000", k8sHits)
	}

	// 2. End-to-end ListECRRuntimeReferences semantic + scope check.
	reader := NewGraphECRRuntimeReferenceReader(liveNeo4jGraphQuery{driver: driver, database: database}, nil)
	got, err := reader.ListECRRuntimeReferences(ctx, []string{"scope-a"}, digests)
	if err != nil {
		t.Fatalf("ListECRRuntimeReferences: %v", err)
	}
	if len(got[digests[0]]) != 52 { // 1 lambda + 50 shared ECS tasks + 1 k8s workload
		t.Fatalf("shared base image refs = %d, want 52", len(got[digests[0]]))
	}
	// Digest #95 is unused (index 94).
	unusedAssess := exposure.DeriveECRImageExposure(exposure.ECRImageExposureInput{
		ImageUID: "img-unused", ImageDigest: digests[94], References: got[digests[94]],
	})
	if unusedAssess.Tier != internetexposure.ExposureTierUnusedInRuntime || unusedAssess.Ambiguous {
		t.Fatalf("unused digest assessment = %+v, want UNUSED_IN_RUNTIME", unusedAssess)
	}
	// Digest #85 has only a Lambda ref in scope-a (k8s scope-a ends at #80) -> non-ambiguous PRIVATE.
	lambdaOnlyAssess := exposure.DeriveECRImageExposure(exposure.ECRImageExposureInput{
		ImageUID: "img-85", ImageDigest: digests[84], References: got[digests[84]],
	})
	if lambdaOnlyAssess.Tier != internetexposure.ExposureTierPrivate || lambdaOnlyAssess.Ambiguous {
		t.Fatalf("lambda-only digest assessment = %+v, want PRIVATE non-ambiguous", lambdaOnlyAssess)
	}

	// 3. Before-vs-after comparison: drop cloud_resource_running_image_digest, PROFILE, then restore it.
	if _, err := neo4jdriver.ExecuteQuery(ctx, driver, "DROP INDEX cloud_resource_running_image_digest IF EXISTS", nil,
		neo4jdriver.EagerResultTransformer, neo4jdriver.ExecuteQueryWithDatabase(database)); err != nil {
		t.Fatalf("drop index for before-baseline: %v", err)
	}
	defer func() {
		_, _ = neo4jdriver.ExecuteQuery(context.Background(), driver,
			"CREATE INDEX cloud_resource_running_image_digest IF NOT EXISTS FOR (r:CloudResource) ON (r.running_image_digest)", nil,
			neo4jdriver.EagerResultTransformer, neo4jdriver.ExecuteQueryWithDatabase(database))
	}()
	cloudRowsNoIdx, cloudHitsNoIdx, cloudOpsNoIdx, noIdxDetails, cloudDurNoIdx, err := profileCypher(ctx, driver, database, ecrRuntimeCloudCypher, params)
	if err != nil {
		t.Fatalf("PROFILE cloud (without index): %v", err)
	}
	t.Logf("PROFILE_WITHOUT_INDEX cloud: rows=%d dbHits=%d elapsed=%s ops=[%s] seeks=%v", cloudRowsNoIdx, cloudHitsNoIdx, cloudDurNoIdx, formatOperators(cloudOpsNoIdx), noIdxDetails)
	if cloudHitsWithIdx >= cloudHitsNoIdx {
		t.Fatalf("expected index to reduce dbHits: with=%d without=%d", cloudHitsWithIdx, cloudHitsNoIdx)
	}
}
