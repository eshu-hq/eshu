// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/impact"
	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/impact/reverse"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/service"
	docgraph "github.com/eshu-hq/eshu/go/internal/reducer/documentation/graphmodel"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	canonicalnode "github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"
	awsiamcypher "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/iam"
	docwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/document"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

// TestLiveByIdImpactAnchorReads is the backend-required proof for #5286 and #7252. It seeds
// a CloudResource -> Workload -> Repository chain on a live graph, captures the
// OLD label-disjunction/map-comprehension shapes (which corrupt on the pinned
// build), and asserts the shipped trace-resource-to-code and
// explain-dependency-path handlers return the correct paths and hop provenance.
//
//	Run: ESHU_OCI_PROVE_LIVE=1 ESHU_NEO4J_URI=bolt://localhost:17687 \
//		go test ./internal/query -run TestLiveByIdImpactAnchorReads -count=1 -v
//	Neo4j: ESHU_OCI_PROVE_LIVE=1 ESHU_LIVE_GRAPH_DATABASE=neo4j \
//		ESHU_NEO4J_URI=bolt://localhost:27951 go test ./internal/query \
//		-run TestLiveByIdImpactAnchorReads -count=1 -v
func TestLiveByIdImpactAnchorReads(t *testing.T) {
	if strings.TrimSpace(os.Getenv("ESHU_OCI_PROVE_LIVE")) == "" {
		t.Skip("set ESHU_OCI_PROVE_LIVE=1 to run the live by-id impact-anchor proof")
	}
	uri := strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	if uri == "" {
		t.Fatal("ESHU_NEO4J_URI is required (e.g. bolt://localhost:17687)")
	}
	database := strings.TrimSpace(os.Getenv("ESHU_LIVE_GRAPH_DATABASE"))
	if database == "" {
		database = "nornic"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	driver, err := neo4jdriver.NewDriverWithContext(uri, neo4jdriver.NoAuth())
	if err != nil {
		t.Fatalf("open driver: %v", err)
	}
	defer func() { _ = driver.Close(context.Background()) }()
	write := func(cypher string, params map[string]any) {
		s := driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeWrite, DatabaseName: database})
		defer func() { _ = s.Close(ctx) }()
		if _, err := s.Run(ctx, cypher, params); err != nil {
			t.Fatalf("seed write failed: %v\ncypher=%s", err, cypher)
		}
	}
	reader := NewNeo4jReader(driver, database)
	handler := &ImpactHandler{Neo4j: reader, Profile: ProfileLocalAuthoritative}

	const (
		srcID = "impact5286:src"
		midID = "impact5286:mid"
		tgtID = "impact5286:tgt"
	)
	cleanup := func() {
		for _, id := range []string{srcID, midID, tgtID} {
			write(`MATCH (n {id:$id}) DETACH DELETE n`, map[string]any{"id": id})
		}
	}
	cleanup()
	defer cleanup()
	write(`CREATE (s:CloudResource {id:$s, uid:$s, name:'src'})
	       CREATE (m:Workload {id:$m, name:'mid'})
	       CREATE (t:Repository {id:$t, name:'tgt'})
	       CREATE (s)-[:DEPENDS_ON {confidence:0.9, reason:'a'}]->(m)
	       CREATE (m)-[:DEPENDS_ON {confidence:0.8, reason:'b'}]->(t)`,
		map[string]any{"s": srcID, "m": midID, "t": tgtID})
	mux := http.NewServeMux()
	handler.Mount(mux)
	firstReq := httptest.NewRequest(http.MethodPost, "/api/v0/impact/explain-dependency-path",
		bytes.NewBufferString(`{"source":"`+srcID+`","target":"`+srcID+`"}`))
	firstRec := httptest.NewRecorder()
	firstStarted := time.Now()
	mux.ServeHTTP(firstRec, firstReq)
	t.Logf("first equal-endpoint request after fixture setup=%s", time.Since(firstStarted))
	if firstRec.Code != http.StatusBadRequest {
		t.Fatalf("first equal-endpoint status = %d, body = %s; want 400", firstRec.Code, firstRec.Body.String())
	}

	// Capture the old label-disjunction anchor for NornicDB evidence. Neo4j
	// matches the label disjunction, so this is diagnostic rather than asserted.
	oldAnchor, _ := reader.Run(ctx, "MATCH (n:"+deployment.ImpactAnchorLabelDisjunction+") WHERE n.id = $id RETURN n.id AS id", map[string]any{"id": srcID})
	t.Logf("label-disjunction anchor rows on %s: %d", database, len(oldAnchor))

	post := func(path, body string) map[string]any {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
		req.Header.Set("Accept", EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d, body=%s", path, rec.Code, rec.Body.String())
		}
		var env ResponseEnvelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("%s decode: %v", path, err)
		}
		data, _ := env.Data.(map[string]any)
		b, _ := json.MarshalIndent(data, "", "  ")
		t.Logf("\n=== %s ===\n%s", path, b)
		return data
	}

	// trace-resource-to-code: src -> tgt (Repository) at depth 2 with 2 hops.
	trace := post("/api/v0/impact/trace-resource-to-code", `{"start":"`+srcID+`","max_depth":8,"limit":50}`)
	if start, _ := trace["start"].(map[string]any); StringVal(start, "id") != srcID {
		t.Errorf("trace start = %#v, want %s", trace["start"], srcID)
	}
	paths, _ := trace["paths"].([]any)
	if len(paths) != 1 {
		t.Fatalf("trace paths = %#v, want 1 (the tgt Repository)", trace["paths"])
	}
	p0, _ := paths[0].(map[string]any)
	if StringVal(p0, "repo_id") != tgtID || IntVal(p0, "depth") != 2 {
		t.Errorf("trace path = %#v, want repo_id=%s depth=2", p0, tgtID)
	}
	hops, _ := p0["hops"].([]any)
	if len(hops) != 2 {
		t.Fatalf("trace hops = %#v, want 2 (OLD map-comprehension mangled these to empty)", p0["hops"])
	}

	// Name resolution: callers may pass the node name, not the canonical id. The
	// start seed is named "src"; tracing by name must resolve to the same node.
	traceByName := post("/api/v0/impact/trace-resource-to-code", `{"start":"src","limit":50}`)
	if start, _ := traceByName["start"].(map[string]any); StringVal(start, "id") != srcID {
		t.Errorf("trace by name start = %#v, want resolved to %s", traceByName["start"], srcID)
	}
	if c, _ := traceByName["count"].(float64); c != 1 {
		t.Errorf("trace by name count = %v, want 1", traceByName["count"])
	}

	// explain-dependency-path: src -> tgt, shortest path length 2, 2 hops.
	explain := post("/api/v0/impact/explain-dependency-path", `{"source":"`+srcID+`","target":"`+tgtID+`"}`)
	pathInfo, ok := explain["path"].(map[string]any)
	if !ok {
		t.Fatalf("explain missing path: %#v", explain)
	}
	if IntVal(pathInfo, "depth") != 2 {
		t.Errorf("explain depth = %v, want 2", pathInfo["depth"])
	}
	ehops, _ := pathInfo["hops"].([]any)
	if len(ehops) != 2 {
		t.Fatalf("explain hops = %#v, want 2 with from/to endpoints", pathInfo["hops"])
	}
	h0, _ := ehops[0].(map[string]any)
	if StringVal(h0, "from_id") != srcID || StringVal(h0, "to_id") != midID || h0["type"] != "DEPENDS_ON" {
		t.Errorf("explain hop0 = %#v, want src->mid DEPENDS_ON (OLD shape mangled endpoints)", h0)
	}
	if _, ok := explain["confidence"].(float64); !ok {
		t.Errorf("explain missing aggregate confidence: %#v", explain)
	}

	// Equal canonical endpoints, including an ID/name pair, are a client error
	// after both anchors resolve; Neo4j shortestPath raises if it sees that pair.
	for _, tc := range []struct {
		body   string
		detail string
	}{
		{body: `{"source":"` + srcID + `","target":"` + srcID + `"}`, detail: "source and target must differ"},
		{body: `{"source":"src","target":"` + srcID + `"}`, detail: "source and target resolve to the same entity"},
	} {
		durations := make([]time.Duration, 0, 11)
		for range 11 {
			req := httptest.NewRequest(http.MethodPost, "/api/v0/impact/explain-dependency-path", bytes.NewBufferString(tc.body))
			rec := httptest.NewRecorder()
			started := time.Now()
			mux.ServeHTTP(rec, req)
			durations = append(durations, time.Since(started))
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), tc.detail) {
				t.Fatalf("equal endpoints: status = %d, body = %s; want 400 with same-entity detail", rec.Code, rec.Body.String())
			}
		}
		warm := slices.Clone(durations[1:])
		slices.Sort(warm)
		t.Logf("equal-endpoint request first=%s warm_p95=%s (10 warm calls)", durations[0], warm[9])
	}

	// One physical node can be returned under either label by the resolver.
	// The ID/name alias must still avoid Neo4j's same-node shortestPath error.
	write(`MATCH (s:CloudResource {id:$s}) SET s:Workload`, map[string]any{"s": srcID})
	multiReq := httptest.NewRequest(http.MethodPost, "/api/v0/impact/explain-dependency-path",
		bytes.NewBufferString(`{"source":"src","target":"`+srcID+`"}`))
	multiRec := httptest.NewRecorder()
	multiStarted := time.Now()
	mux.ServeHTTP(multiRec, multiReq)
	t.Logf("multi-label equal-endpoint request=%s", time.Since(multiStarted))
	if multiRec.Code != http.StatusBadRequest || !strings.Contains(multiRec.Body.String(), "source and target resolve to the same entity") {
		t.Fatalf("multi-label equal endpoints: status = %d, body = %s; want 400", multiRec.Code, multiRec.Body.String())
	}
}

type liveCypherExec struct {
	driver   neo4jdriver.DriverWithContext
	database string
}

func (e *liveCypherExec) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
	s := e.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeWrite, DatabaseName: e.database})
	defer func() { _ = s.Close(ctx) }()
	res, err := s.Run(ctx, stmt.Cypher, stmt.Parameters)
	if err != nil {
		return err
	}
	_, err = res.Consume(ctx)
	return err
}

func (e *liveCypherExec) ExecuteCountedWrite(ctx context.Context, stmt sourcecypher.Statement) (int64, error) {
	s := e.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeWrite, DatabaseName: e.database})
	defer func() { _ = s.Close(ctx) }()
	res, err := s.Run(ctx, stmt.Cypher, stmt.Parameters)
	if err != nil {
		return 0, err
	}
	recs, err := res.Collect(ctx)
	if err != nil {
		return 0, err
	}
	if _, err := res.Consume(ctx); err != nil {
		return 0, err
	}
	if len(recs) == 0 {
		return 0, nil
	}
	v, ok := recs[0].Get(sourcecypher.MatchedCountColumn)
	if !ok {
		return 0, nil
	}
	n, _ := v.(int64)
	return n, nil
}

func collectNeo4jPlanOperators(plan neo4jdriver.Plan, out *[]string) {
	if plan == nil {
		return
	}
	*out = append(*out, plan.Operator())
	for _, child := range plan.Children() {
		collectNeo4jPlanOperators(child, out)
	}
}

// TestLiveKnowledgeVaultNeo4jTraversalsAndExplain proves F3, F4, and F5 LIVE
// against Neo4j 5 using the real production schema, DocumentGraphWriter,
// BatchCanonicalDocumentationRepositoryURLEdgeCypher, and SecretsIAMGraphWriter.
func TestLiveKnowledgeVaultNeo4jTraversalsAndExplain(t *testing.T) {
	if strings.TrimSpace(os.Getenv("ESHU_OCI_PROVE_LIVE")) == "" {
		t.Skip("set ESHU_OCI_PROVE_LIVE=1 to run the live Neo4j 5 knowledge/Vault proof")
	}
	uri := strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	if uri == "" {
		t.Fatal("ESHU_NEO4J_URI is required")
	}
	database := strings.TrimSpace(os.Getenv("ESHU_LIVE_GRAPH_DATABASE"))
	if database == "" {
		database = "neo4j"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	driver, err := neo4jdriver.NewDriverWithContext(uri, neo4jdriver.NoAuth())
	if err != nil {
		t.Fatalf("open neo4j driver: %v", err)
	}
	defer func() { _ = driver.Close(context.Background()) }()

	exec := &liveCypherExec{driver: driver, database: database}
	stmts, err := graph.SchemaStatementsForBackend(graph.SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("SchemaStatementsForBackend: %v", err)
	}
	for _, stmt := range stmts {
		if err := exec.Execute(ctx, sourcecypher.Statement{Cypher: stmt}); err != nil {
			t.Fatalf("apply schema %q: %v", stmt, err)
		}
	}

	const (
		repoID       = "repo:live:g5-checkout"
		repoURL      = "https://github.com/acme/g5-checkout"
		wlID         = "wl:live:g5-checkout"
		instID       = "inst:live:g5-checkout"
		k8sUID       = "k8s:live:g5-deploy-checkout"
		wiUID        = "workitem:live:g5:PLAT-101"
		docScope     = "scope:live:g5-docs"
		vaultScope   = "scope:live:g5-vault"
		docSecID     = "doc-live-g5-sec"
		docWIID      = "doc-live-g5-wi"
		saDirectUID  = "sa:live:g5-direct"
		saIRSAUID    = "sa:live:g5-irsa"
		cloudIRSAUID = "cloud:live:g5-irsa-role"
		cloudAppUID  = "cloud:live:g5-app-role"
		vrK8sUID     = "vr:live:g5-k8s"
		vrIRSAUID    = "vr:live:g5-irsa"
		vrCloudUID   = "vr:live:g5-cloud"
		vpUID        = "vp:live:g5-shared"
		spK8sUID     = "sp:live:g5-k8s"
		spIRSAUID    = "sp:live:g5-irsa"
		spCloudUID   = "sp:live:g5-cloud"
	)

	cleanup := func() {
		_ = exec.Execute(ctx, sourcecypher.Statement{
			Cypher: `MATCH (n)
WHERE n.id IN $ids OR n.uid IN $uids OR n.scope_id IN $scopes
DETACH DELETE n`,
			Parameters: map[string]any{
				"ids":    []string{repoID, wlID, instID},
				"uids":   []string{k8sUID, wiUID, cloudIRSAUID, cloudAppUID, docgraph.DocumentUID(docSecID), docgraph.DocumentUID(docWIID), docgraph.SectionUID(docSecID, "sec-1")},
				"scopes": []string{docScope, vaultScope},
			},
		})
	}
	cleanup()
	defer cleanup()

	// Seed core repository, workload, workload instance, K8s workload, cloud principals, and WorkItem.
	if err := exec.Execute(ctx, sourcecypher.Statement{
		Cypher: `
CREATE (r:Repository {id: $repo_id, name: 'g5-checkout', normalized_remote_url: $repo_url})
CREATE (w:Workload {id: $wl_id, name: 'checkout-svc', repo_id: $repo_id})
CREATE (inst:WorkloadInstance {id: $inst_id, name: 'checkout-prod', repo_id: $repo_id})
CREATE (k:KubernetesWorkload {uid: $k8s_uid, name: 'checkout-deploy', repo_id: $repo_id})
CREATE (ci:CloudResource {uid: $cloud_irsa_uid, id: $cloud_irsa_uid, name: 'irsa-role', repo_id: $repo_id})
CREATE (ca:CloudResource {uid: $cloud_app_uid, id: $cloud_app_uid, name: 'app-role', repo_id: $repo_id})
CREATE (wi:WorkItem {uid: $wi_uid, work_item_key: 'PLAT-101', project_key: 'PLAT', issue_type: 'Story', status: 'In Progress', summary: 'Checkout Vault', scope_id: 'scope:live:g5-jira'})
CREATE (r)-[:DEFINES]->(w)
CREATE (inst)-[:INSTANCE_OF]->(w)
CREATE (k)-[:BINDS_LIVE_WORKLOAD]->(inst)
CREATE (inst)-[:USES]->(ca)
CREATE (wi)-[:LINKED_TO_REPO]->(r)`,
		Parameters: map[string]any{
			"repo_id":        repoID,
			"repo_url":       repoURL,
			"wl_id":          wlID,
			"inst_id":        instID,
			"k8s_uid":        k8sUID,
			"cloud_irsa_uid": cloudIRSAUID,
			"cloud_app_uid":  cloudAppUID,
			"wi_uid":         wiUID,
		},
	}); err != nil {
		t.Fatalf("seed core nodes: %v", err)
	}

	// F3: Seed real DocumentationDocument nodes via production WriteDocumentGraph
	// + real DocumentationSection -[:DOCUMENTS_REPO]-> Repository via BatchCanonicalDocumentationRepositoryURLEdgeCypher.
	fence := docgraph.Fence{GenerationID: "gen-live-g5", Token: 1, ObservedAt: time.Date(2026, 4, 10, 12, 0, 0, 0, time.UTC)}
	if _, err := docwriter.NewDocumentGraphWriter(exec, 10).WriteDocumentGraph(ctx, docgraph.Write{
		ScopeID:      docScope,
		GenerationID: "gen-live-g5",
		Documents: []docgraph.Document{
			{
				UID: docgraph.DocumentUID(docSecID), DocumentID: docSecID, SourceURL: "https://wiki.example/g5-checkout",
				Fence: fence,
				Properties: map[string]any{
					"name": "Checkout Runbook", "document_id": docSecID, "title": "Checkout Runbook",
					"document_type": "runbook", "source_system": "confluence", "space_key": "OPS",
					"referenced_work_item_keys": []string{},
				},
			},
			{
				UID: docgraph.DocumentUID(docWIID), DocumentID: docWIID, SourceURL: "https://wiki.example/g5-plat-101",
				ReferencedWorkItemKeys: []string{"PLAT-101"},
				Fence:                  fence,
				Properties: map[string]any{
					"name": "PLAT-101 ADR", "document_id": docWIID, "title": "PLAT-101 ADR",
					"document_type": "adr", "source_system": "confluence", "space_key": "PLAT",
					"referenced_work_item_keys": []string{"PLAT-101"},
				},
			},
		},
	}); err != nil {
		t.Fatalf("WriteDocumentGraph: %v", err)
	}
	if err := exec.Execute(ctx, sourcecypher.Statement{
		Cypher: canonicalnode.BatchCanonicalDocumentationRepositoryURLEdgeCypher,
		Parameters: map[string]any{
			"rows": []map[string]any{{
				"target_entity_id": repoURL,
				"section_uid":      docgraph.SectionUID(docSecID, "sec-1"),
				"scope_id":         docScope,
				"document_id":      docSecID,
				"section_id":       "sec-1",
				"heading_text":     "Deployment",
				"section_anchor":   "deployment",
				"excerpt_hash":     "sha256:ex1",
				"evidence_source":  "reducer/documentation",
				"link_id":          "link-1",
			}},
		},
	}); err != nil {
		t.Fatalf("BatchCanonicalDocumentationRepositoryURLEdgeCypher: %v", err)
	}

	// F4: Seed real SecretsIAM* nodes & edges via production SecretsIAMGraphWriter
	// covering direct K8s SA, K8s IRSA cloud-bridge, and direct CloudResource -> Vault.
	iamW := awsiamcypher.NewSecretsIAMGraphWriter(exec, 10)
	baseMeta := func(uid string) map[string]any {
		return map[string]any{"uid": uid, "scope_id": vaultScope, "generation_id": "gen-live-g5", "evidence_source": "reducer/secrets-iam", "confidence": "exact"}
	}
	if err := iamW.WriteServiceAccountNodes(ctx, []map[string]any{baseMeta(saDirectUID), baseMeta(saIRSAUID)}); err != nil {
		t.Fatalf("WriteServiceAccountNodes: %v", err)
	}
	roleRow := func(uid, mount string) map[string]any {
		m := baseMeta(uid)
		m["vault_mount_join_key"] = mount
		return m
	}
	if err := iamW.WriteVaultAuthRoleNodes(ctx, []map[string]any{
		roleRow(vrK8sUID, "mnt-k8s"), roleRow(vrIRSAUID, "mnt-aws-irsa"), roleRow(vrCloudUID, "mnt-aws-cloud"),
	}); err != nil {
		t.Fatalf("WriteVaultAuthRoleNodes: %v", err)
	}
	if err := iamW.WriteVaultPolicyNodes(ctx, []map[string]any{baseMeta(vpUID)}); err != nil {
		t.Fatalf("WriteVaultPolicyNodes: %v", err)
	}
	spRow := func(uid, fp string) map[string]any {
		m := baseMeta(uid)
		m["vault_mount_join_key"] = "mnt-kv"
		m["kv_path_fingerprint"] = fp
		return m
	}
	if err := iamW.WriteSecretMetadataPathNodes(ctx, []map[string]any{
		spRow(spK8sUID, "fp-k8s"), spRow(spIRSAUID, "fp-irsa"), spRow(spCloudUID, "fp-cloud"),
	}); err != nil {
		t.Fatalf("WriteSecretMetadataPathNodes: %v", err)
	}
	if err := iamW.WriteUsesServiceAccountEdges(ctx, []map[string]any{
		{"workload_uid": k8sUID, "service_account_uid": saDirectUID, "scope_id": vaultScope, "generation_id": "gen-live-g5", "evidence_source": "reducer/secrets-iam", "confidence": "exact", "evidence_fact_ids": []string{"f1"}},
		{"workload_uid": k8sUID, "service_account_uid": saIRSAUID, "scope_id": vaultScope, "generation_id": "gen-live-g5", "evidence_source": "reducer/secrets-iam", "confidence": "exact", "evidence_fact_ids": []string{"f2"}},
	}); err != nil {
		t.Fatalf("WriteUsesServiceAccountEdges: %v", err)
	}
	if err := iamW.WriteAssumesIAMRoleEdges(ctx, []map[string]any{
		{"service_account_uid": saIRSAUID, "cloud_resource_uid": cloudIRSAUID, "assume_mode": "web_identity", "scope_id": vaultScope, "generation_id": "gen-live-g5", "evidence_source": "reducer/secrets-iam", "confidence": "exact", "evidence_fact_ids": []string{"f3"}},
	}); err != nil {
		t.Fatalf("WriteAssumesIAMRoleEdges: %v", err)
	}
	if err := iamW.WriteAuthenticatesVaultRoleEdges(ctx, []map[string]any{
		{"service_account_uid": saDirectUID, "vault_auth_role_uid": vrK8sUID, "scope_id": vaultScope, "generation_id": "gen-live-g5", "evidence_source": "reducer/secrets-iam", "confidence": "exact", "evidence_fact_ids": []string{"f4"}},
	}); err != nil {
		t.Fatalf("WriteAuthenticatesVaultRoleEdges: %v", err)
	}
	if err := iamW.WriteCloudAuthenticatesVaultRoleEdges(ctx, []map[string]any{
		{"cloud_resource_uid": cloudIRSAUID, "vault_auth_role_uid": vrIRSAUID, "principal_kind": "aws_iam_principal", "auth_method": "aws", "match_basis": "exact_bound_principal", "scope_id": vaultScope, "generation_id": "gen-live-g5", "evidence_source": "reducer/secrets-iam", "confidence": "exact", "evidence_fact_ids": []string{"f5"}},
		{"cloud_resource_uid": cloudAppUID, "vault_auth_role_uid": vrCloudUID, "principal_kind": "aws_iam_principal", "auth_method": "aws", "match_basis": "exact_bound_principal", "scope_id": vaultScope, "generation_id": "gen-live-g5", "evidence_source": "reducer/secrets-iam", "confidence": "exact", "evidence_fact_ids": []string{"f6"}},
	}); err != nil {
		t.Fatalf("WriteCloudAuthenticatesVaultRoleEdges: %v", err)
	}
	if err := iamW.WriteUsesVaultPolicyEdges(ctx, []map[string]any{
		{"vault_auth_role_uid": vrK8sUID, "vault_policy_uid": vpUID, "scope_id": vaultScope, "generation_id": "gen-live-g5", "evidence_source": "reducer/secrets-iam", "confidence": "exact", "evidence_fact_ids": []string{"f7"}},
		{"vault_auth_role_uid": vrIRSAUID, "vault_policy_uid": vpUID, "scope_id": vaultScope, "generation_id": "gen-live-g5", "evidence_source": "reducer/secrets-iam", "confidence": "exact", "evidence_fact_ids": []string{"f8"}},
		{"vault_auth_role_uid": vrCloudUID, "vault_policy_uid": vpUID, "scope_id": vaultScope, "generation_id": "gen-live-g5", "evidence_source": "reducer/secrets-iam", "confidence": "exact", "evidence_fact_ids": []string{"f9"}},
	}); err != nil {
		t.Fatalf("WriteUsesVaultPolicyEdges: %v", err)
	}
	if err := iamW.WriteGrantsSecretReadEdges(ctx, []map[string]any{
		{"vault_policy_uid": vpUID, "secret_path_uid": spK8sUID, "capabilities": []string{"read"}, "scope_id": vaultScope, "generation_id": "gen-live-g5", "evidence_source": "reducer/secrets-iam", "confidence": "exact", "evidence_fact_ids": []string{"f10"}},
		{"vault_policy_uid": vpUID, "secret_path_uid": spIRSAUID, "capabilities": []string{"read"}, "scope_id": vaultScope, "generation_id": "gen-live-g5", "evidence_source": "reducer/secrets-iam", "confidence": "exact", "evidence_fact_ids": []string{"f11"}},
		{"vault_policy_uid": vpUID, "secret_path_uid": spCloudUID, "capabilities": []string{"read"}, "scope_id": vaultScope, "generation_id": "gen-live-g5", "evidence_source": "reducer/secrets-iam", "confidence": "exact", "evidence_fact_ids": []string{"f12"}},
	}); err != nil {
		t.Fatalf("WriteGrantsSecretReadEdges: %v", err)
	}

	reader := NewNeo4jReader(driver, database)

	// 1. F3 & F4 forward proof: EnrichServiceQueryContextWithOptions for service_story.
	wlCtx := map[string]any{"id": wlID, "name": "checkout-svc", "repo_id": repoID}
	if err := service.EnrichServiceQueryContextWithOptions(ctx, reader, fakePortContentStore{}, wlCtx, service.QueryEnrichmentOptions{Operation: "service_story", Logger: slog.Default()}); err != nil {
		t.Fatalf("EnrichServiceQueryContextWithOptions: %v", err)
	}
	docs := querycontract.MapSliceValue(wlCtx, "documentation_documents")
	if len(docs) != 2 {
		t.Fatalf("F3 forward documentation_documents count = %d, want 2: %+v", len(docs), docs)
	}
	docClasses := map[string]string{}
	for _, d := range docs {
		docClasses[querycontract.StringVal(d, "document_id")] = querycontract.StringVal(d, "document_class")
	}
	if docClasses[docSecID] != "runbook" || docClasses[docWIID] != "adr" {
		t.Fatalf("F3 forward document_class coalesce failed: %+v", docClasses)
	}

	vaultPaths := querycontract.MapSliceValue(wlCtx, "vault_access_paths")
	bases := map[string]bool{}
	for _, vp := range vaultPaths {
		bases[querycontract.StringVal(vp, "bridge_basis")] = true
	}
	for _, wantBasis := range []string{"cloud_principal", "kubernetes_service_account", "kubernetes_cloud_identity"} {
		if !bases[wantBasis] {
			t.Fatalf("F4 forward vault_access_paths missing bridge_basis %q: got %+v", wantBasis, vaultPaths)
		}
	}

	// 2. F3 reverse proof: DocumentationDocument -> Repository + scoped admission.
	scopedRepoCtx := auth.ContextWithAuthContext(ctx, auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{repoID},
	})
	scopedRepoAccess := querycontract.RepositoryAccessFilterFromContext(scopedRepoCtx)
	admittedDocs, err := reverse.AdmittedKnowledgeVaultAnchorKeys(scopedRepoCtx, reader, scopedRepoAccess, "DocumentationDocument", []string{docgraph.DocumentUID(docSecID), docgraph.DocumentUID(docWIID)})
	if err != nil {
		t.Fatalf("F3 AdmittedKnowledgeVaultAnchorKeys: %v", err)
	}
	if len(admittedDocs) != 2 {
		t.Fatalf("F3 admittedDocs = %+v, want both docSecID and docWIID", admittedDocs)
	}
	for _, uid := range []string{docgraph.DocumentUID(docSecID), docgraph.DocumentUID(docWIID)} {
		prov, err := reverse.LoadKnowledgeVaultTraceProvenance(scopedRepoCtx, reader, scopedRepoAccess, "DocumentationDocument", uid, 10)
		if err != nil || len(prov.Paths) != 1 || prov.Paths[0]["repo_id"] != repoID {
			t.Fatalf("F3 reverse provenance(%s) = %+v, err=%v; want repo %s", uid, prov, err, repoID)
		}
	}

	// 3. F4 reverse proof: Vault role anchors resolve back via cloud, direct K8s SA, and K8s IRSA.
	scopedVaultCtx := auth.ContextWithAuthContext(ctx, auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{repoID},
		AllowedScopeIDs:      []string{vaultScope},
	})
	scopedVaultAccess := querycontract.RepositoryAccessFilterFromContext(scopedVaultCtx)
	for _, roleUID := range []string{vrCloudUID, vrK8sUID, vrIRSAUID} {
		prov, err := reverse.LoadKnowledgeVaultTraceProvenance(scopedVaultCtx, reader, scopedVaultAccess, "SecretsIAMVaultAuthRole", roleUID, 10)
		if err != nil || len(prov.Paths) != 1 || prov.Paths[0]["repo_id"] != repoID {
			t.Fatalf("F4 reverse vault provenance(%s) = %+v, err=%v; want repo %s", roleUID, prov, err, repoID)
		}
	}

	// 4. F5 EXPLAIN proof: ZERO NodeByLabelScan / AllNodesScan for every exact
	// knowledge/Vault selector, AND non-empty name projection on SecretsIAM* nodes.
	selectorCases := []struct {
		label    string
		selector string
	}{
		{"WorkItem", "PLAT-101"},
		{"DocumentationDocument", "https://wiki.example/g5-checkout"},
		{"SecretsIAMVaultAuthRole", vrK8sUID},
		{"SecretsIAMVaultPolicy", vpUID},
		{"SecretsIAMSecretMetadataPath", spK8sUID},
	}
	for _, tc := range selectorCases {
		cypher := impact.ResourceInvestigationSelectorLabelCypher(
			impact.ResourceInvestigationRequest{Query: tc.selector, Limit: 5},
			querycontract.RepositoryAccessFilter{AllScopes: true},
			tc.label,
			impact.ResourceInvestigationExactSelectorPredicates,
		)
		params := map[string]any{"selector": tc.selector, "normalized_selector": tc.selector, "limit": 5}
		s := driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeRead, DatabaseName: database})
		res, err := s.Run(ctx, "EXPLAIN "+cypher, params)
		if err != nil {
			_ = s.Close(ctx)
			t.Fatalf("F5 EXPLAIN %s failed: %v\ncypher=%s", tc.label, err, cypher)
		}
		summary, err := res.Consume(ctx)
		_ = s.Close(ctx)
		if err != nil {
			t.Fatalf("F5 EXPLAIN consume %s: %v", tc.label, err)
		}
		var ops []string
		collectNeo4jPlanOperators(summary.Plan(), &ops)
		for _, op := range ops {
			if strings.Contains(op, "NodeByLabelScan") || strings.Contains(op, "AllNodesScan") {
				t.Errorf("F5 EXPLAIN %s used forbidden scan operator %q; ops=%v\ncypher=%s", tc.label, op, ops, cypher)
			}
		}
		rows, err := reader.Run(ctx, cypher, params)
		if err != nil || len(rows) == 0 {
			t.Fatalf("F5 selector run %s: rows=%+v err=%v", tc.label, rows, err)
		}
		if name := querycontract.StringVal(rows[0], "name"); name == "" {
			t.Errorf("F5 selector %s returned empty name: %+v", tc.label, rows[0])
		}
		t.Logf("F5 EXPLAIN %s ops=%v matched_name=%q", tc.label, ops, querycontract.StringVal(rows[0], "name"))
	}
}
