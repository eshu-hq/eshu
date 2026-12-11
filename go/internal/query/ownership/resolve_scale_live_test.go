// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package ownership

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
)

type liveOwnershipGraph struct {
	driver neo4jdriver.DriverWithContext
	calls  *atomic.Int64
}

func (g liveOwnershipGraph) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	if g.calls != nil {
		g.calls.Add(1)
	}
	session := g.driver.NewSession(ctx, neo4jdriver.SessionConfig{DatabaseName: "neo4j", AccessMode: neo4jdriver.AccessModeRead})
	defer func() { _ = session.Close(ctx) }()
	result, err := session.Run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	records, err := result.Collect(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(records))
	for _, rec := range records {
		out = append(out, rec.AsMap())
	}
	return out, nil
}

func (g liveOwnershipGraph) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := g.Run(ctx, cypher, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func (g liveOwnershipGraph) write(t *testing.T, cypher string, params map[string]any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	session := g.driver.NewSession(ctx, neo4jdriver.SessionConfig{DatabaseName: "neo4j", AccessMode: neo4jdriver.AccessModeWrite})
	defer func() { _ = session.Close(ctx) }()
	result, err := session.Run(ctx, cypher, params)
	if err != nil {
		t.Fatalf("write failed: %v\ncypher:\n%s", err, cypher)
	}
	if _, err := result.Consume(ctx); err != nil {
		t.Fatalf("consume write failed: %v", err)
	}
}

func (g liveOwnershipGraph) profile(t *testing.T, cypher string, params map[string]any) (int64, []string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	session := g.driver.NewSession(ctx, neo4jdriver.SessionConfig{DatabaseName: "neo4j", AccessMode: neo4jdriver.AccessModeRead})
	defer func() { _ = session.Close(ctx) }()
	result, err := session.Run(ctx, "PROFILE "+cypher, params)
	if err != nil {
		t.Fatalf("PROFILE query failed: %v\ncypher:\n%s", err, cypher)
	}
	records, err := result.Collect(ctx)
	if err != nil {
		t.Fatalf("collect PROFILE records: %v", err)
	}
	summary, err := result.Consume(ctx)
	if err != nil {
		t.Fatalf("consume PROFILE summary: %v", err)
	}
	profile := summary.Profile()
	if profile == nil {
		t.Fatalf("Neo4j returned nil PROFILE plan")
	}
	var hits int64
	var ops []string
	var walk func(p neo4jdriver.ProfiledPlan)
	walk = func(p neo4jdriver.ProfiledPlan) {
		if p == nil {
			return
		}
		hits += p.DbHits()
		ops = append(ops, p.Operator())
		for _, child := range p.Children() {
			walk(child)
		}
	}
	walk(profile)
	return hits, ops, len(records)
}

func openLiveOwnershipGraph(t *testing.T) liveOwnershipGraph {
	t.Helper()
	uri := strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	if uri == "" {
		t.Fatal("ESHU_NEO4J_URI must point to a disposable Neo4j store")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	driver, err := neo4jdriver.NewDriverWithContext(uri, neo4jdriver.NoAuth())
	if err != nil {
		t.Fatalf("open Neo4j driver: %v", err)
	}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	if err := driver.VerifyConnectivity(ctx); err != nil {
		t.Fatalf("verify Neo4j connectivity: %v", err)
	}
	g := liveOwnershipGraph{driver: driver, calls: &atomic.Int64{}}
	stmts, err := graph.SchemaStatementsForBackend(graph.SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("load Neo4j schema statements: %v", err)
	}
	for _, stmt := range stmts {
		if strings.Contains(stmt, ":CloudResource)") ||
			strings.Contains(stmt, ":OciRegistryRepository)") ||
			strings.Contains(stmt, ":TerraformStateResource)") ||
			strings.Contains(stmt, ":ContainerImage)") ||
			strings.Contains(stmt, ":Repository)") ||
			strings.Contains(stmt, ":CodeownerTeam)") {
			g.write(t, stmt, nil)
		}
	}
	return g
}

func measureLiveLatencies(t *testing.T, warmups, runs int, fn func()) (p50, p95 time.Duration) {
	t.Helper()
	for i := 0; i < warmups; i++ {
		fn()
	}
	samples := make([]time.Duration, 0, runs)
	for i := 0; i < runs; i++ {
		start := time.Now()
		fn()
		samples = append(samples, time.Since(start))
	}
	slices.Sort(samples)
	p50 = samples[(len(samples)-1)/2]
	p95Idx := int(float64(len(samples)-1) * 0.95)
	p95 = samples[p95Idx]
	return p50, p95
}

// TestOwnershipResolveLiveScaleAndProfile proves scaled live Neo4j behavior for
// POST /api/v0/ownership/resolve (#12463) over 520 repositories and a 100-item
// batch covering exact provenance (Terraform state match, backend,
// owning_repo_id, BUILT_FROM, direct repository selector), #12462 derived
// DERIVED_OWNED_BY edges (CloudResource + OciRegistryRepository), no-CODEOWNERS
// repositories, ambiguous ownership conflicts, and scoped ungranted redaction.
func TestOwnershipResolveLiveScaleAndProfile(t *testing.T) {
	g := openLiveOwnershipGraph(t)
	runPrefix := fmt.Sprintf("live12463-%d", time.Now().UnixNano())
	repoPrefix := "repository:" + runPrefix + "-"
	teamPrefix := "@acme/" + runPrefix + "-"
	uidPrefix := "uid:" + runPrefix + ":"

	cleanup := func() {
		for _, q := range []struct{ c, p string }{
			{`MATCH (n:CloudResource) WHERE n.uid STARTS WITH $p DETACH DELETE n`, uidPrefix},
			{`MATCH (n:OciRegistryRepository) WHERE n.uid STARTS WITH $p DETACH DELETE n`, "oci-registry://" + runPrefix + "."},
			{`MATCH (n:TerraformStateResource) WHERE n.uid STARTS WITH $p DETACH DELETE n`, uidPrefix},
			{`MATCH (n:TerraformResource) WHERE n.repo_id STARTS WITH $p DETACH DELETE n`, repoPrefix},
			{`MATCH (n:TerraformBackend) WHERE n.uid STARTS WITH $p DETACH DELETE n`, uidPrefix},
			{`MATCH (n:ContainerImage) WHERE n.uid STARTS WITH $p DETACH DELETE n`, uidPrefix},
			{`MATCH (r:Repository) WHERE r.id STARTS WITH $p DETACH DELETE r`, repoPrefix},
			{`MATCH (t:CodeownerTeam) WHERE t.ref STARTS WITH $p DETACH DELETE t`, teamPrefix},
		} {
			g.write(t, q.c, map[string]any{"p": q.p})
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	const (
		totalRepos = 520
		teamCount  = 10
		p95Budget  = 1000 * time.Millisecond
	)

	// Seed 10 teams.
	teamRows := make([]map[string]any, 0, teamCount)
	for i := 0; i < teamCount; i++ {
		teamRows = append(teamRows, map[string]any{"ref": fmt.Sprintf("%steam-%02d", teamPrefix, i)})
	}
	g.write(t, `UNWIND $rows AS row MERGE (:CodeownerTeam {ref: row.ref})`, map[string]any{"rows": teamRows})

	// Seed 520 repositories (repos 0..499 carry CODEOWNERS catch-all + override; repos 500..519 have NO CODEOWNERS).
	repoRows := make([]map[string]any, 0, totalRepos)
	for i := 0; i < totalRepos; i++ {
		id := fmt.Sprintf("%s%04d", repoPrefix, i)
		name := fmt.Sprintf("%s-svc-%04d", runPrefix, i)
		slug := fmt.Sprintf("acme/%s", name)
		repoRows = append(repoRows, map[string]any{
			"id": id, "name": name, "path": "/repos/" + slug,
			"local_path": "/workspace/" + slug, "remote_url": "https://github.com/" + slug + ".git", "repo_slug": slug,
		})
	}
	for start := 0; start < len(repoRows); start += 200 {
		end := min(start+200, len(repoRows))
		g.write(t, `UNWIND $rows AS row
MERGE (r:Repository {id: row.id})
SET r.name = row.name, r.path = row.path, r.local_path = row.local_path,
    r.remote_url = row.remote_url, r.repo_slug = row.repo_slug`, map[string]any{"rows": repoRows[start:end]})
	}

	edgeRows := make([]map[string]any, 0, 500*3)
	for i := 0; i < 500; i++ {
		repoID := fmt.Sprintf("%s%04d", repoPrefix, i)
		edgeRows = append(edgeRows,
			map[string]any{"repo_id": repoID, "team_ref": fmt.Sprintf("%steam-%02d", teamPrefix, i%teamCount), "pattern": "*", "source_path": ".github/CODEOWNERS", "order_index": 0},
			map[string]any{"repo_id": repoID, "team_ref": fmt.Sprintf("%steam-%02d", teamPrefix, (i+1)%teamCount), "pattern": "*", "source_path": ".github/CODEOWNERS", "order_index": 0},
			map[string]any{"repo_id": repoID, "team_ref": fmt.Sprintf("%steam-%02d", teamPrefix, (i+2)%teamCount), "pattern": "infra/*", "source_path": ".github/CODEOWNERS", "order_index": 3},
		)
	}
	for start := 0; start < len(edgeRows); start += 500 {
		end := min(start+500, len(edgeRows))
		g.write(t, `UNWIND $rows AS row
MATCH (r:Repository {id: row.repo_id})
MATCH (t:CodeownerTeam {ref: row.team_ref})
CREATE (r)-[:DECLARES_CODEOWNER {pattern: row.pattern, source_path: row.source_path, order_index: row.order_index}]->(t)`, map[string]any{"rows": edgeRows[start:end]})
	}

	// Cleanup and seed schema + 520 repos (0..499 with CODEOWNERS, 500..519 without) + 100-item batch.
	// 0..24 Tier 1a TF state, 25..44 Tier 2 owning_repo_id, 45..59 Tier 3 BUILT_FROM,
	// 60..79 Tier 6 DERIVED_OWNED_BY CloudResource, 80..84 Tier 6 OCI, 85..89 Tier 5 repo selector,
	// 90..94 ambiguous Tier 1a, 95..99 ungranted cross-tenant (repos 515..519).
	selectors := make([]string, 0, MaxResources)

	// 0..24: Tier 1a exact Terraform state match.
	t1Rows := make([]map[string]any, 0, 25)
	for i := 0; i < 25; i++ {
		arn := fmt.Sprintf("arn:aws:ecr:us-east-1:123456789012:repository/%s-t1-%02d", runPrefix, i)
		selectors = append(selectors, arn)
		t1Rows = append(t1Rows, map[string]any{
			"uid": fmt.Sprintf("%st1-%02d", uidPrefix, i), "arn": arn,
			"name": fmt.Sprintf("%s-t1-%02d", runPrefix, i), "st_uid": fmt.Sprintf("%sst-%02d", uidPrefix, i),
			"repo_id": fmt.Sprintf("%s%04d", repoPrefix, i),
		})
	}
	g.write(t, `UNWIND $rows AS row
CREATE (c:CloudResource {uid: row.uid, arn: row.arn, resource_id: row.name, name: row.name, resource_type: 'aws_ecr_repository'})
CREATE (s:TerraformStateResource {uid: row.st_uid, name: row.name})
CREATE (t:TerraformResource {repo_id: row.repo_id, name: row.name, path: 'main.tf', line_number: 1})
CREATE (s)-[:APPLIED_AS]->(c)
CREATE (t)-[:MATCHES_STATE]->(s)`, map[string]any{"rows": t1Rows})

	// 25..44: Tier 2 owning_repo_id (25..34 with CODEOWNERS, 35..44 pointing to repos 500..509 with NO CODEOWNERS).
	t2Rows := make([]map[string]any, 0, 20)
	for i := 0; i < 20; i++ {
		repoIdx := 25 + i
		if i >= 10 {
			repoIdx = 500 + (i - 10)
		}
		arn := fmt.Sprintf("arn:aws:s3:::%s-t2-%02d", runPrefix, i)
		selectors = append(selectors, arn)
		t2Rows = append(t2Rows, map[string]any{
			"uid": fmt.Sprintf("%st2-%02d", uidPrefix, i), "arn": arn,
			"name": fmt.Sprintf("%s-t2-%02d", runPrefix, i), "repo_id": fmt.Sprintf("%s%04d", repoPrefix, repoIdx),
		})
	}
	g.write(t, `UNWIND $rows AS row
CREATE (:CloudResource {uid: row.uid, arn: row.arn, resource_id: row.name, name: row.name, resource_type: 'aws_s3_bucket', owning_repo_id: row.repo_id})`, map[string]any{"rows": t2Rows})

	// 45..59: Tier 3 Lambda -> ContainerImage -> BUILT_FROM.
	t3Rows := make([]map[string]any, 0, 15)
	for i := 0; i < 15; i++ {
		arn := fmt.Sprintf("arn:aws:lambda:us-east-1:123456789012:function:%s-t3-%02d", runPrefix, i)
		selectors = append(selectors, arn)
		t3Rows = append(t3Rows, map[string]any{
			"uid": fmt.Sprintf("%st3-%02d", uidPrefix, i), "arn": arn,
			"name": fmt.Sprintf("%s-t3-%02d", runPrefix, i), "img_uid": fmt.Sprintf("%simg-%02d", uidPrefix, i),
			"repo_id": fmt.Sprintf("%s%04d", repoPrefix, 45+i),
		})
	}
	g.write(t, `UNWIND $rows AS row
MATCH (r:Repository {id: row.repo_id})
CREATE (c:CloudResource {uid: row.uid, arn: row.arn, resource_id: row.name, name: row.name, resource_type: 'aws_lambda_function'})
CREATE (img:ContainerImage {uid: row.img_uid, digest: row.img_uid})
CREATE (c)-[:AWS_lambda_function_uses_image]->(img)
CREATE (img)-[:BUILT_FROM]->(r)`, map[string]any{"rows": t3Rows})

	// 60..79: Tier 6 DERIVED_OWNED_BY on CloudResource.
	t6Rows := make([]map[string]any, 0, 20)
	for i := 0; i < 20; i++ {
		arn := fmt.Sprintf("arn:aws:ecr:us-east-1:123456789012:repository/%s-t6-%02d", runPrefix, i)
		selectors = append(selectors, arn)
		t6Rows = append(t6Rows, map[string]any{
			"uid": fmt.Sprintf("%st6-%02d", uidPrefix, i), "arn": arn,
			"name": fmt.Sprintf("%s-t6-%02d", runPrefix, i), "repo_id": fmt.Sprintf("%s%04d", repoPrefix, 60+i),
		})
	}
	g.write(t, fmt.Sprintf(`UNWIND $rows AS row
MATCH (r:Repository {id: row.repo_id})
CREATE (c:CloudResource {uid: row.uid, arn: row.arn, resource_id: row.name, name: row.name, resource_type: 'aws_ecr_repository'})
CREATE (c)-[:%s {scope_id: 'aws-live', evidence_source: 'reducer/cloud-resource-ownership', source_confidence: 'derived', match_basis: 'workflow_ecr_build_push_target', evidence_kinds: ['github_actions_workflow']}]->(r)`, string(edgetype.DerivedOwnedBy)), map[string]any{"rows": t6Rows})

	// 80..84: Tier 6 DERIVED_OWNED_BY on OciRegistryRepository.
	ociRows := make([]map[string]any, 0, 5)
	for i := 0; i < 5; i++ {
		rawPath := fmt.Sprintf("%s.dkr.ecr.us-east-1.amazonaws.com/oci-%02d", runPrefix, i)
		selectors = append(selectors, rawPath)
		ociRows = append(ociRows, map[string]any{
			"uid": "oci-registry://" + rawPath, "name": fmt.Sprintf("oci-%02d", i), "repo_id": fmt.Sprintf("%s%04d", repoPrefix, 80+i),
		})
	}
	g.write(t, fmt.Sprintf(`UNWIND $rows AS row
MATCH (r:Repository {id: row.repo_id})
CREATE (oci:OciRegistryRepository {uid: row.uid, name: row.name, repository_name: row.name})
CREATE (oci)-[:%s {scope_id: 'aws-live', evidence_source: 'reducer/cloud-resource-ownership', source_confidence: 'derived', match_basis: 'oci_repo_exact_built_from', evidence_kinds: ['container_image_built_from']}]->(r)`, string(edgetype.DerivedOwnedBy)), map[string]any{"rows": ociRows})

	// 85..89: Tier 5 direct Repository selectors.
	for i := 85; i < 90; i++ {
		selectors = append(selectors, fmt.Sprintf("acme/%s-svc-%04d", runPrefix, i))
	}

	// 90..94: Ambiguous Tier 1a multi-repo conflicts.
	ambRows := make([]map[string]any, 0, 5)
	for i := 0; i < 5; i++ {
		arn := fmt.Sprintf("arn:aws:ecr:us-east-1:123456789012:repository/%s-amb-%02d", runPrefix, i)
		selectors = append(selectors, arn)
		ambRows = append(ambRows, map[string]any{
			"uid": fmt.Sprintf("%samb-%02d", uidPrefix, i), "arn": arn,
			"name": fmt.Sprintf("%s-amb-%02d", runPrefix, i), "st_uid": fmt.Sprintf("%sst-amb-%02d", uidPrefix, i),
			"repo_id1": fmt.Sprintf("%s%04d", repoPrefix, 90+i), "repo_id2": fmt.Sprintf("%s%04d", repoPrefix, 190+i),
		})
	}
	g.write(t, `UNWIND $rows AS row
CREATE (c:CloudResource {uid: row.uid, arn: row.arn, resource_id: row.name, name: row.name, resource_type: 'aws_ecr_repository'})
CREATE (s:TerraformStateResource {uid: row.st_uid, name: row.name})
CREATE (t1:TerraformResource {repo_id: row.repo_id1, name: row.name, path: 'a.tf', line_number: 1})
CREATE (t2:TerraformResource {repo_id: row.repo_id2, name: row.name, path: 'b.tf', line_number: 1})
CREATE (s)-[:APPLIED_AS]->(c)
CREATE (t1)-[:MATCHES_STATE]->(s)
CREATE (t2)-[:MATCHES_STATE]->(s)`, map[string]any{"rows": ambRows})

	// 95..99: Cross-tenant ungranted resources owned by repos 515..519.
	secretRows := make([]map[string]any, 0, 5)
	for i := 0; i < 5; i++ {
		arn := fmt.Sprintf("arn:aws:ecr:us-east-1:123456789012:repository/%s-secret-%02d", runPrefix, i)
		selectors = append(selectors, arn)
		secretRows = append(secretRows, map[string]any{
			"uid": fmt.Sprintf("%ssec-%02d", uidPrefix, i), "arn": arn,
			"name": fmt.Sprintf("%s-secret-%02d", runPrefix, i), "repo_id": fmt.Sprintf("%s%04d", repoPrefix, 515+i),
		})
	}
	g.write(t, `UNWIND $rows AS row
CREATE (:CloudResource {uid: row.uid, arn: row.arn, resource_id: row.name, name: row.name, resource_type: 'aws_ecr_repository', owning_repo_id: row.repo_id})`, map[string]any{"rows": secretRows})

	assertNoScan := func(leg string, ops []string) {
		for _, op := range ops {
			if strings.Contains(op, "NodeIndexScan") || strings.Contains(op, "NodeByLabelScan") || strings.Contains(op, "AllNodesScan") {
				t.Fatalf("%s planned unindexed scan operator %q (ops=%v)", leg, op, ops)
			}
		}
	}

	// Verify PROFILE plans for Leg 1, Leg 2, and Leg 4 (must use index seeks, zero NodeIndexScan/NodeByLabelScan/AllNodesScan).
	lookupKeys, _ := buildAnchorLookupKeys(selectors)
	l1Cypher, l1Params := AnchorCloudResourcesCypher(lookupKeys, anchorBranchLimit, anchorTotalLimit)
	l1Hits, l1Ops, l1Rows := g.profile(t, l1Cypher, l1Params)
	assertNoScan("Leg 1", l1Ops)
	t.Logf("PROFILE leg1_anchor rows=%d db_hits=%d ops=%v", l1Rows, l1Hits, l1Ops)

	// Include representative Tier 1a, Tier 2, Tier 3, AND Tier 6 (DERIVED_OWNED_BY) CloudResource UIDs in Leg 2 PROFILE.
	cloudUIDs := make([]string, 0, 80)
	for _, spec := range []struct {
		tag string
		n   int
	}{{"t1", 25}, {"t2", 20}, {"t3", 15}, {"t6", 20}} {
		for i := 0; i < spec.n; i++ {
			cloudUIDs = append(cloudUIDs, fmt.Sprintf("%s%s-%02d", uidPrefix, spec.tag, i))
		}
	}
	ociUIDs := make([]string, 0, 5)
	for i := 0; i < 5; i++ {
		ociUIDs = append(ociUIDs, fmt.Sprintf("oci-registry://%s.dkr.ecr.us-east-1.amazonaws.com/oci-%02d", runPrefix, i))
	}
	l2Cypher, l2Params := CloudResourceProvenanceCypher(cloudUIDs, ociUIDs, provenanceRowLimit)
	l2Hits, l2Ops, l2Rows := g.profile(t, l2Cypher, l2Params)
	assertNoScan("Leg 2", l2Ops)
	t.Logf("PROFILE leg2_provenance rows=%d db_hits=%d ops=%v", l2Rows, l2Hits, l2Ops)

	sampleRepoIDs := make([]string, 0, 90)
	for i := 0; i < 90; i++ {
		sampleRepoIDs = append(sampleRepoIDs, fmt.Sprintf("%s%04d", repoPrefix, i))
	}
	l4Cypher, l4Params := HydrateRepositoriesCodeownersCypher(sampleRepoIDs, codeownersHydrationEdgeCap+1)
	l4Hits, l4Ops, l4Rows := g.profile(t, l4Cypher, l4Params)
	assertNoScan("Leg 4", l4Ops)
	t.Logf("PROFILE leg4_codeowners rows=%d db_hits=%d ops=%v", l4Rows, l4Hits, l4Ops)

	// Measure Before (100 sequential single-resource HTTP resolve calls) vs After (1 batched 100-resource call).
	mux := http.NewServeMux()
	(&Handler{Neo4j: g}).Mount(mux)

	runHTTP := func(reqSelectors []string, ctx context.Context) ResolveResponse {
		raw, _ := json.Marshal(ResolveRequest{Resources: reqSelectors})
		req := httptest.NewRequest(http.MethodPost, "/api/v0/ownership/resolve", bytes.NewReader(raw))
		if ctx != nil {
			req = req.WithContext(ctx)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("HTTP status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		var resp ResolveResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		return resp
	}

	g.calls.Store(0)
	beforeStart := time.Now()
	for _, sel := range selectors {
		_ = runHTTP([]string{sel}, nil)
	}
	beforeDur := time.Since(beforeStart)
	beforeQueries := g.calls.Load()

	// After: 1 batched 100-item call (verify counts, precedence, no-CODEOWNERS, ambiguity, <=5 graph queries, p95 <= 1s).
	g.calls.Store(0)
	batchResp := runHTTP(selectors, nil)
	afterQueries := g.calls.Load()
	if afterQueries > 5 {
		t.Fatalf("100-item batch issued %d graph queries, want <= 5", afterQueries)
	}
	if batchResp.Count != MaxResources || batchResp.ResolvedCount != 95 || batchResp.AmbiguousCount != 5 || batchResp.UnresolvedCount != 0 {
		t.Fatalf("unscoped batch counts = %+v, want 100/95/5/0", batchResp)
	}
	if batchResp.Results[35].Status != StatusResolved || batchResp.Results[35].HasCodeowners {
		t.Fatalf("no-CODEOWNERS repo result = %+v, want resolved with has_codeowners=false", batchResp.Results[35])
	}
	if batchResp.Results[60].Confidence != ConfidenceDerived || batchResp.Results[60].MatchBasis != "workflow_ecr_build_push_target" {
		t.Fatalf("derived CloudResource result = %+v", batchResp.Results[60])
	}
	if batchResp.Results[80].Confidence != ConfidenceDerived || batchResp.Results[80].MatchBasis != "oci_repo_exact_built_from" {
		t.Fatalf("derived OCI result = %+v", batchResp.Results[80])
	}

	afterP50, afterP95 := measureLiveLatencies(t, 2, 10, func() {
		_ = runHTTP(selectors, nil)
	})
	if afterP95 > p95Budget {
		t.Fatalf("100-item batch p95=%s exceeded budget %s", afterP95, p95Budget)
	}
	t.Logf("SCALED_PERF resolve_100_batch repos=%d before_seq_100=%s before_queries=%d after_p50=%s after_p95=%s after_queries=%d",
		totalRepos, beforeDur, beforeQueries, afterP50, afterP95, afterQueries)

	// Scoped personal-token verification on live Neo4j: grant repos 0..514 (excluding 515..519).
	granted := make([]string, 0, 515)
	for i := 0; i < 515; i++ {
		granted = append(granted, fmt.Sprintf("%s%04d", repoPrefix, i))
	}
	scopedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode: auth.AuthModeScoped, TenantID: "tenant-live", WorkspaceID: "tenant-live",
		SubjectClass: "team", SubjectIDHash: "sha256:live", PolicyRevisionHash: "sha256:policy",
		AllowedRepositoryIDs: granted,
	})
	scopedResp := runHTTP(selectors, scopedCtx)
	if scopedResp.Count != MaxResources || scopedResp.ResolvedCount != 90 || scopedResp.AmbiguousCount != 5 || scopedResp.UnresolvedCount != 5 {
		t.Fatalf("scoped batch counts = %+v, want 100/90/5/5", scopedResp)
	}
	for i := 95; i < 100; i++ {
		item := scopedResp.Results[i]
		if item.Status != StatusUnresolved || item.Reason != ReasonNotFound || item.Resource != nil || item.RepositoryID != "" || item.RepoSlug != "" {
			t.Fatalf("ungranted item[%d] leaked cross-tenant metadata: %+v", i, item)
		}
	}
}
