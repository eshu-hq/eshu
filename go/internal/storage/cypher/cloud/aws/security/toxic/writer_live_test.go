// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package toxic

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/impact/host"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	querysecurity "github.com/eshu-hq/eshu/go/internal/query/security"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

type toxicBoltRunner struct {
	driver   neo4jdriver.DriverWithContext
	database string
}

func openToxicBoltRunner(t *testing.T) *toxicBoltRunner {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_CYPHER_BOLT_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	}
	if dsn == "" {
		t.Fatalf("ESHU_CYPHER_BOLT_DSN/ESHU_NEO4J_URI must be set when running -tags live_nornicdb_answer_truth")
	}
	database := strings.TrimSpace(os.Getenv("ESHU_CYPHER_BOLT_DATABASE"))
	if database == "" {
		database = strings.TrimSpace(os.Getenv("ESHU_LIVE_GRAPH_DATABASE"))
	}
	if database == "" {
		database = strings.TrimSpace(os.Getenv("ESHU_NEO4J_DATABASE"))
	}
	if database == "" {
		database = "neo4j"
	}

	authToken := neo4jdriver.NoAuth()
	if username := strings.TrimSpace(os.Getenv("ESHU_NEO4J_USERNAME")); username != "" {
		authToken = neo4jdriver.BasicAuth(username, os.Getenv("ESHU_NEO4J_PASSWORD"), "")
	}
	driver, err := neo4jdriver.NewDriverWithContext(dsn, authToken)
	if err != nil {
		t.Fatalf("open bolt driver %q: %v", dsn, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := driver.VerifyConnectivity(ctx); err != nil {
		_ = driver.Close(ctx)
		t.Fatalf("verify bolt connectivity %q: %v", dsn, err)
	}
	runner := &toxicBoltRunner{driver: driver, database: database}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	return runner
}

func (r *toxicBoltRunner) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
	return r.ExecuteGroup(ctx, []sourcecypher.Statement{stmt})
}

func (r *toxicBoltRunner) ExecuteGroup(ctx context.Context, stmts []sourcecypher.Statement) error {
	session := r.driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeWrite,
		DatabaseName: r.database,
	})
	defer func() { _ = session.Close(ctx) }()
	for _, stmt := range stmts {
		if _, err := session.ExecuteWrite(ctx, func(tx neo4jdriver.ManagedTransaction) (any, error) {
			res, err := tx.Run(ctx, stmt.Cypher, stmt.Parameters)
			if err != nil {
				return nil, err
			}
			_, err = res.Consume(ctx)
			return nil, err
		}); err != nil {
			return err
		}
	}
	return nil
}

func (r *toxicBoltRunner) ExecuteCypher(ctx context.Context, stmt graph.CypherStatement) error {
	return r.Execute(ctx, sourcecypher.Statement{Cypher: stmt.Cypher, Parameters: stmt.Parameters})
}

func (r *toxicBoltRunner) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	session := r.driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeRead,
		DatabaseName: r.database,
	})
	defer func() { _ = session.Close(ctx) }()
	res, err := session.Run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	recs, err := res.Collect(ctx)
	if err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0, len(recs))
	for _, rec := range recs {
		rows = append(rows, rec.AsMap())
	}
	return rows, nil
}

func (r *toxicBoltRunner) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := r.Run(ctx, cypher, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func (r *toxicBoltRunner) ProfilePlan(ctx context.Context, accessMode neo4jdriver.AccessMode, cypher string, params map[string]any) ([]string, error) {
	session := r.driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   accessMode,
		DatabaseName: r.database,
	})
	defer func() { _ = session.Close(ctx) }()
	res, err := session.Run(ctx, "PROFILE "+cypher, params)
	if err != nil {
		return nil, err
	}
	summary, err := res.Consume(ctx)
	if err != nil {
		return nil, err
	}
	profile := summary.Profile()
	if profile == nil {
		return nil, fmt.Errorf("missing Neo4j profile output")
	}
	var ops []string
	var walk func(p neo4jdriver.ProfiledPlan)
	walk = func(p neo4jdriver.ProfiledPlan) {
		ops = append(ops, fmt.Sprintf("%s(hits=%d,rows=%d)", p.Operator(), p.DbHits(), p.Records()))
		for _, child := range p.Children() {
			walk(child)
		}
	}
	walk(profile)
	return ops, nil
}

func assertToxicCount(
	ctx context.Context,
	t *testing.T,
	runner *toxicBoltRunner,
	cypher string,
	params map[string]any,
	want int64,
	label string,
) {
	t.Helper()
	rows, err := runner.Run(ctx, cypher, params)
	if err != nil {
		t.Fatalf("%s query failed: %v", label, err)
	}
	if len(rows) != 1 {
		t.Fatalf("%s returned %d rows, want 1", label, len(rows))
	}
	got, _ := rows[0]["count"].(int64)
	if got != want {
		t.Fatalf("%s count = %d, want %d", label, got, want)
	}
}

// TestToxicCombinationWriterLiveRetractAndReadParity proves ReadHostRiskSignals,
// batched :ToxicCombinationFinding + :INVOLVES_RESOURCE upsert (without
// fabricating missing CloudResource nodes), cross-generation DETACH DELETE
// retraction, and same-generation scope refresh against live Neo4j.
func TestToxicCombinationWriterLiveRetractAndReadParity(t *testing.T) {
	ctx := context.Background()
	runner := openToxicBoltRunner(t)
	if err := graph.EnsureSchema(ctx, runner, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("graph.EnsureSchema: %v", err)
	}

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	scopeA := "aws:12306001:us-east-1:compute:" + suffix
	scopeB := "aws:12306999:us-east-1:compute:" + suffix
	hostA := "aws:12306001:us-east-1:aws_ec2_instance:i-a-" + suffix
	hostB := "aws:12306999:us-east-1:aws_ec2_instance:i-b-" + suffix
	entryA := "aws:12306001:us-east-1:aws_elbv2_load_balancer:alb-a-" + suffix
	roleOldA := "aws:12306001:global:aws_iam_role:old-admin-" + suffix
	missingRes := "aws:12306001:us-east-1:aws_ec2_instance:i-missing-" + suffix
	ssmAppA := "ssm-app-a-" + suffix
	repoA := "repo-toxic-a-" + suffix

	findingAStale := "tcf-a-stale-" + suffix
	findingAKept := "tcf-a-kept-" + suffix
	findingANew := "tcf-a-new-" + suffix
	findingB := "tcf-b-" + suffix

	t.Cleanup(func() {
		cleanupCtx := context.Background()
		_ = runner.Execute(cleanupCtx, sourcecypher.Statement{
			Cypher: `
MATCH (n)
WHERE n.uid IN [$hostA, $hostB, $entryA, $roleOldA, $ssmAppA, $findingAStale, $findingAKept, $findingANew, $findingB]
   OR (n:Repository AND n.id = $repoA)
DETACH DELETE n`,
			Parameters: map[string]any{
				"hostA":         hostA,
				"hostB":         hostB,
				"entryA":        entryA,
				"roleOldA":      roleOldA,
				"ssmAppA":       ssmAppA,
				"findingAStale": findingAStale,
				"findingAKept":  findingAKept,
				"findingANew":   findingANew,
				"findingB":      findingB,
				"repoA":         repoA,
			},
		})
	})

	if err := runner.Execute(ctx, sourcecypher.Statement{
		Cypher: `
MERGE (ha:CloudResource {uid: $hostA})
  SET ha.id = $hostA, ha.resource_id = $instA, ha.account_id = '12306001', ha.region = 'us-east-1',
      ha.imds_v2_required = false, ha.public_ip_associated = true, ha.indirectly_exposed = true
MERGE (hb:CloudResource {uid: $hostB})
  SET hb.id = $hostB, hb.resource_id = $instB, hb.account_id = '12306999', hb.region = 'us-east-1'
MERGE (ea:CloudResource {uid: $entryA})
  SET ea.id = $entryA, ea.name = 'pub-alb'
MERGE (ro:CloudResource {uid: $roleOldA})
  SET ro.id = $roleOldA, ro.name = 'old-admin'
MERGE (ha)-[:EXPOSED_VIA {exposure_mode: 'alb_target', waf_posture: 'no_waf', origin_bypass_risk: true, source_fact_ids: ['f-exp']}]->(ea)
MERGE (app:SSMHostApplication {uid: $ssmAppA})
  SET app.id = $ssmAppA, app.instance_id = $instA, app.account_id = '12306001', app.region = 'us-east-1', app.name = 'openssl', app.version = '1.1.1'`,
		Parameters: map[string]any{
			"hostA":    hostA,
			"hostB":    hostB,
			"entryA":   entryA,
			"roleOldA": roleOldA,
			"ssmAppA":  ssmAppA,
			"instA":    "i-a-" + suffix,
			"instB":    "i-b-" + suffix,
		},
	}); err != nil {
		t.Fatalf("seed graph: %v", err)
	}

	writer := NewToxicCombinationWriter(runner, runner, 10)
	signals, err := writer.ReadHostRiskSignals(ctx, []string{hostA, missingRes})
	if err != nil {
		t.Fatalf("ReadHostRiskSignals() error = %v", err)
	}
	if len(signals) != 1 || signals[0].UID != hostA || len(signals[0].ExposureEdges) != 1 || len(signals[0].SSMApplications) != 1 {
		t.Fatalf("unexpected live signals: %+v", signals)
	}

	mkFinding := func(uid, hostUID string, involved []map[string]string) map[string]any {
		return map[string]any{
			"uid":                uid,
			"rule_id":            "internet_exposed_imdsv1",
			"finding_title":      "Live parity finding",
			"finding_severity":   "high",
			"risk_score":         75,
			"factor_count":       2,
			"factors_json":       `[]`,
			"factor_ids":         []string{"public_exposure", "imdsv1_enabled"},
			"evidence_ids":       []string{"f-exp"},
			"omitted_collectors": []string{},
			"host_uid":           hostUID,
			"host_arn":           "",
			"host_resource_id":   "i-a-" + suffix,
			"host_name":          "host-a",
			"account_id":         "12306001",
			"region":             "us-east-1",
			"environment":        "prod",
			"involved_resources": involved,
		}
	}

	gen1Involved := []map[string]string{
		{"resource_uid": hostA, "resource_role": "target_host"},
		{"resource_uid": entryA, "resource_role": "entry_point"},
		{"resource_uid": roleOldA, "resource_role": "iam_role"},
		{"resource_uid": missingRes, "resource_role": "entry_point"},
	}
	gen2KeptInvolved := []map[string]string{
		{"resource_uid": hostA, "resource_role": "target_host"},
		{"resource_uid": entryA, "resource_role": "entry_point"},
	}

	if err := writer.WriteToxicCombinationFindings(ctx, []map[string]any{
		mkFinding(findingAStale, hostA, gen1Involved),
		mkFinding(findingAKept, hostA, gen1Involved),
	}, scopeA, "gen-1", ToxicCombinationEvidenceSource); err != nil {
		t.Fatalf("write scopeA gen-1: %v", err)
	}
	if err := writer.WriteToxicCombinationFindings(ctx, []map[string]any{
		mkFinding(findingB, hostB, []map[string]string{{"resource_uid": hostB, "resource_role": "target_host"}}),
	}, scopeB, "gen-1", ToxicCombinationEvidenceSource); err != nil {
		t.Fatalf("write scopeB gen-1: %v", err)
	}

	assertToxicCount(ctx, t, runner, `MATCH (r:CloudResource {uid: $uid}) RETURN count(r) AS count`, map[string]any{"uid": missingRes}, 0, "missing CloudResource never fabricated")
	assertToxicCount(ctx, t, runner, `MATCH (f:ToxicCombinationFinding {uid: $uid})-[rel:INVOLVES_RESOURCE]->(r:CloudResource) RETURN count(rel) AS count`, map[string]any{"uid": findingAKept}, 3, "gen-1 finding edges only link existing resources")

	if err := writer.WriteToxicCombinationFindings(ctx, []map[string]any{
		mkFinding(findingAKept, hostA, gen2KeptInvolved),
		mkFinding(findingANew, hostA, gen2KeptInvolved),
	}, scopeA, "gen-2", ToxicCombinationEvidenceSource); err != nil {
		t.Fatalf("write scopeA gen-2: %v", err)
	}
	if err := writer.RetractToxicCombinationFindings(ctx, []string{scopeA}, "gen-2", ToxicCombinationEvidenceSource); err != nil {
		t.Fatalf("retract scopeA prior gens: %v", err)
	}

	assertToxicCount(ctx, t, runner, `MATCH (f:ToxicCombinationFinding {uid: $uid}) RETURN count(f) AS count`, map[string]any{"uid": findingAStale}, 0, "stale gen-1 finding deleted")
	assertToxicCount(ctx, t, runner, `MATCH (f:ToxicCombinationFinding {uid: $uid}) RETURN count(f) AS count`, map[string]any{"uid": findingAKept}, 1, "gen-2 kept finding survives")
	assertToxicCount(ctx, t, runner, `MATCH (f:ToxicCombinationFinding {uid: $uid})-[rel:INVOLVES_RESOURCE]->(r:CloudResource {uid: $role}) RETURN count(rel) AS count`, map[string]any{"uid": findingAKept, "role": roleOldA}, 0, "dropped INVOLVES_RESOURCE edge retracted on surviving finding")
	assertToxicCount(ctx, t, runner, `MATCH (f:ToxicCombinationFinding {uid: $uid})-[rel:INVOLVES_RESOURCE]->(r:CloudResource) RETURN count(rel) AS count`, map[string]any{"uid": findingAKept}, 2, "surviving INVOLVES_RESOURCE edges preserved on kept finding")
	assertToxicCount(ctx, t, runner, `MATCH (f:ToxicCombinationFinding {uid: $uid}) RETURN count(f) AS count`, map[string]any{"uid": findingANew}, 1, "gen-2 new finding survives")
	assertToxicCount(ctx, t, runner, `MATCH (f:ToxicCombinationFinding {uid: $uid}) RETURN count(f) AS count`, map[string]any{"uid": findingB}, 1, "sibling scopeB finding survives")
	assertToxicCount(ctx, t, runner, `MATCH (r:CloudResource {uid: $uid}) RETURN count(r) AS count`, map[string]any{"uid": hostA}, 1, "hostA CloudResource survives DETACH DELETE")

	// Verify PROFILE uses index seeks on host_uid and scope_id (zero full label scans).
	hostOps, err := runner.ProfilePlan(ctx, neo4jdriver.AccessModeRead,
		`MATCH (f:ToxicCombinationFinding) WHERE f.host_uid = $uid RETURN f.uid AS uid`,
		map[string]any{"uid": hostA})
	if err != nil {
		t.Fatalf("PROFILE host_uid query: %v", err)
	}
	retractOps, err := runner.ProfilePlan(ctx, neo4jdriver.AccessModeWrite,
		RetractToxicCombinationEdgesCypher,
		map[string]any{"scope_ids": []string{scopeA}, "generation_id": "gen-2", "evidence_source": ToxicCombinationEvidenceSource})
	if err != nil {
		t.Fatalf("PROFILE retract edges query: %v", err)
	}
	for name, ops := range map[string][]string{"host_uid_read": hostOps, "edge_retract": retractOps} {
		joined := strings.Join(ops, " ")
		if !strings.Contains(joined, "NodeIndexSeek") && !strings.Contains(joined, "NodeUniqueIndexSeek") {
			t.Fatalf("%s PROFILE missing index seek: %s", name, joined)
		}
		if strings.Contains(joined, "AllNodesScan") || strings.Contains(joined, "NodeByLabelScan") {
			t.Fatalf("%s PROFILE performed full scan: %s", name, joined)
		}
	}

	has, err := writer.HasScopedToxicCombinationFindings(ctx, []string{scopeA}, ToxicCombinationEvidenceSource)
	if err != nil || !has {
		t.Fatalf("HasScopedToxicCombinationFindings(scopeA) = %v, %v; want true, nil", has, err)
	}

	if err := writer.RetractScopeToxicCombinationFindings(ctx, []string{scopeA}, ToxicCombinationEvidenceSource); err != nil {
		t.Fatalf("RetractScopeToxicCombinationFindings(scopeA): %v", err)
	}
	assertToxicCount(ctx, t, runner, `MATCH (f:ToxicCombinationFinding {scope_id: $s}) RETURN count(f) AS count`, map[string]any{"s": scopeA}, 0, "same-gen retract removes scopeA findings")
	assertToxicCount(ctx, t, runner, `MATCH (f:ToxicCombinationFinding {uid: $uid}) RETURN count(f) AS count`, map[string]any{"uid": findingB}, 1, "same-gen retract preserves scopeB finding")
}

// TestToxicCombinationWriterLiveMultiScopeConcurrencyAndEndToEnd proves
// concurrent multi-scope writes+retracts on the SAME host UID remain isolated
// and exercises real Neo4j -> query/security + query/impact/host end-to-end.
func TestToxicCombinationWriterLiveMultiScopeConcurrencyAndEndToEnd(t *testing.T) {
	ctx := context.Background()
	runner := openToxicBoltRunner(t)
	if err := graph.EnsureSchema(ctx, runner, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("graph.EnsureSchema: %v", err)
	}

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	sharedHost := "aws:12306002:us-east-1:aws_ec2_instance:i-shared-" + suffix
	scopeConcA := "aws:12306002:us-east-1:slice-a:" + suffix
	scopeConcB := "aws:12306002:us-east-1:slice-b:" + suffix
	uidConcA := "tcf-conc-a-" + suffix
	uidConcB := "tcf-conc-b-" + suffix

	hostE2E := "aws:12306003:us-east-1:aws_ec2_instance:i-e2e-" + suffix
	entryE2E := "aws:12306003:us-east-1:aws_elbv2_load_balancer:alb-e2e-" + suffix
	profE2E := "aws:12306003:global:aws_iam_instance_profile:prof-e2e-" + suffix
	roleE2E := "aws:12306003:global:aws_iam_role:role-e2e-" + suffix
	roleAssumedE2E := "aws:12306003:global:aws_iam_role:assumed-e2e-" + suffix
	iamScopeE2E := "iam-scope-e2e-" + suffix
	bucketE2E := "aws:12306003:us-east-1:aws_s3_bucket:bucket-e2e-" + suffix
	peerE2E := "aws:12306003:us-east-1:aws_rds_db_instance:db-e2e-" + suffix
	eniE2E := "aws:12306003:us-east-1:aws_network_interface:eni-e2e-" + suffix
	sgE2E := "aws:12306003:us-east-1:aws_security_group:sg-e2e-" + suffix
	ruleE2E := "sgr-e2e-" + suffix
	cidrE2E := "0.0.0.0/0-" + suffix
	sinkE2E := "aws:12306003:us-east-1:aws_s3_bucket:logs-e2e-" + suffix
	ssmPlatE2E := "ssm-plat-e2e-" + suffix
	ssmAppE2E := "ssm-app-e2e-" + suffix
	repoE2E := "repo-e2e-" + suffix
	wlE2E := "workload-e2e-" + suffix
	wiE2E := "wi-e2e-" + suffix
	tsrE2E := "tsr-e2e-" + suffix
	trE2E := "tr-e2e-" + suffix
	agE2E := "ag-e2e-" + suffix
	rdE2E := "rd-e2e-" + suffix
	scopeE2E := "aws:12306003:us-east-1:ec2:" + suffix
	scopeForeign := "aws:12306003:us-east-1:foreign:" + suffix
	findingE2EOwned := "tcf-e2e-owned-" + suffix
	findingE2EForeign := "tcf-e2e-foreign-" + suffix

	t.Cleanup(func() {
		_ = runner.Execute(context.Background(), sourcecypher.Statement{
			Cypher: `
MATCH (n)
WHERE n.uid IN [
  $sharedHost, $uidConcA, $uidConcB,
  $hostE2E, $entryE2E, $profE2E, $roleE2E, $roleAssumedE2E, $iamScopeE2E,
  $bucketE2E, $peerE2E, $eniE2E, $sgE2E, $ruleE2E, $cidrE2E, $sinkE2E,
  $ssmPlatE2E, $ssmAppE2E, $tsrE2E, $findingE2EOwned, $findingE2EForeign
]
   OR (n:Repository AND n.id = $repoE2E)
   OR (n:Workload AND n.id = $wlE2E)
   OR (n:WorkloadInstance AND (n.id = $wiE2E OR n.uid = $wiE2E))
   OR (n:TerraformResource AND n.id = $trE2E)
   OR (n:AdvisoryGroup AND n.id = $agE2E)
   OR (n:RuntimeDeclaration AND n.id = $rdE2E)
DETACH DELETE n`,
			Parameters: map[string]any{
				"sharedHost": sharedHost, "uidConcA": uidConcA, "uidConcB": uidConcB,
				"hostE2E": hostE2E, "entryE2E": entryE2E, "profE2E": profE2E, "roleE2E": roleE2E,
				"roleAssumedE2E": roleAssumedE2E, "iamScopeE2E": iamScopeE2E, "bucketE2E": bucketE2E,
				"peerE2E": peerE2E, "eniE2E": eniE2E, "sgE2E": sgE2E, "ruleE2E": ruleE2E,
				"cidrE2E": cidrE2E, "sinkE2E": sinkE2E, "ssmPlatE2E": ssmPlatE2E, "ssmAppE2E": ssmAppE2E,
				"tsrE2E": tsrE2E, "findingE2EOwned": findingE2EOwned, "findingE2EForeign": findingE2EForeign,
				"repoE2E": repoE2E, "wlE2E": wlE2E, "wiE2E": wiE2E, "trE2E": trE2E, "agE2E": agE2E, "rdE2E": rdE2E,
			},
		})
	})

	// 1) Concurrent multi-scope write+retract isolation on the SAME shared host UID.
	if err := runner.Execute(ctx, sourcecypher.Statement{
		Cypher:     `MERGE (h:CloudResource {uid: $host}) SET h.id = $host, h.account_id = '12306002', h.region = 'us-east-1'`,
		Parameters: map[string]any{"host": sharedHost},
	}); err != nil {
		t.Fatalf("seed sharedHost: %v", err)
	}
	writer := NewToxicCombinationWriter(runner, runner, 10)
	mkConcurrentRow := func(uid string) map[string]any {
		return map[string]any{
			"uid": uid, "rule_id": "internet_exposed_imdsv1", "finding_title": "Concurrent test",
			"finding_severity": "high", "risk_score": 75, "factor_count": 2, "factors_json": `[]`,
			"factor_ids": []string{"public_exposure", "imdsv1_enabled"}, "evidence_ids": []string{},
			"omitted_collectors": []string{}, "host_uid": sharedHost, "host_arn": "",
			"host_resource_id": "i-shared-" + suffix, "host_name": "shared", "account_id": "12306002",
			"region": "us-east-1", "environment": "prod",
			"involved_resources": []map[string]string{{"resource_uid": sharedHost, "resource_role": "target_host"}},
		}
	}
	var wg sync.WaitGroup
	errCh := make(chan error, 2)
	runConcurrentScope := func(scopeID, findingUID string) {
		defer wg.Done()
		for gen := 1; gen <= 4; gen++ {
			genID := fmt.Sprintf("gen-%d", gen)
			if err := writer.WriteToxicCombinationFindings(ctx, []map[string]any{mkConcurrentRow(findingUID)}, scopeID, genID, ToxicCombinationEvidenceSource); err != nil {
				errCh <- fmt.Errorf("%s write %s: %w", scopeID, genID, err)
				return
			}
			if err := writer.RetractToxicCombinationFindings(ctx, []string{scopeID}, genID, ToxicCombinationEvidenceSource); err != nil {
				errCh <- fmt.Errorf("%s retract %s: %w", scopeID, genID, err)
				return
			}
		}
	}
	wg.Add(2)
	go runConcurrentScope(scopeConcA, uidConcA)
	go runConcurrentScope(scopeConcB, uidConcB)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent write+retract error: %v", err)
	}
	assertToxicCount(ctx, t, runner, `MATCH (f:ToxicCombinationFinding {uid: $uid, scope_id: $s, generation_id: 'gen-4'})-[:INVOLVES_RESOURCE]->(:CloudResource {uid: $h}) RETURN count(f) AS count`, map[string]any{"uid": uidConcA, "s": scopeConcA, "h": sharedHost}, 1, "scopeConcA surviving finding+edge")
	assertToxicCount(ctx, t, runner, `MATCH (f:ToxicCombinationFinding {uid: $uid, scope_id: $s, generation_id: 'gen-4'})-[:INVOLVES_RESOURCE]->(:CloudResource {uid: $h}) RETURN count(f) AS count`, map[string]any{"uid": uidConcB, "s": scopeConcB, "h": sharedHost}, 1, "scopeConcB surviving finding+edge")

	// 2) Full 6-domain graph seed (NO CloudResource.scope_id!) + end-to-end query/security & query/impact/host verification.
	if err := runner.Execute(ctx, sourcecypher.Statement{
		Cypher: `
MERGE (h:CloudResource {uid: $hostE2E})
  SET h.id = $hostE2E, h.resource_id = $instE2E, h.name = 'edge-e2e', h.resource_type = 'aws_ec2_instance',
      h.account_id = '12306003', h.region = 'us-east-1', h.environment = 'prod',
      h.public_ip_associated = true, h.indirectly_exposed = true, h.indirect_exposure_state = 'exposed',
      h.indirect_exposure_waf_posture = 'no_waf', h.indirect_exposure_origin_bypass_risk = true,
      h.indirect_exposure_scope_id = $scopeE2E, h.imds_v2_required = false, h.imds_http_endpoint = 'enabled',
      h.imds_http_put_hop_limit = 2, h.instance_profile_arn = 'arn:aws:iam::12306003:instance-profile/e2e'
MERGE (ep:CloudResource {uid: $entryE2E})
  SET ep.id = $entryE2E, ep.name = 'alb-e2e', ep.resource_type = 'aws_elbv2_load_balancer'
MERGE (h)-[:EXPOSED_VIA {exposure_mode: 'alb_target', waf_posture: 'no_waf', origin_bypass_risk: true, via_uids: [$entryE2E], hop_count: 1, port: 443, protocol: 'HTTPS', source_fact_ids: ['f-exp-e2e']}]->(ep)
MERGE (plat:SSMHostPlatform {uid: $ssmPlatE2E})
  SET plat.id = $ssmPlatE2E, plat.instance_id = $instE2E, plat.account_id = '12306003', plat.region = 'us-east-1',
      plat.platform_type = 'Linux', plat.platform_name = 'Amazon Linux', plat.platform_version = '2', plat.source_fact_id = 'f-plat-e2e'
MERGE (app:SSMHostApplication {uid: $ssmAppE2E})
  SET app.id = $ssmAppE2E, app.instance_id = $instE2E, app.account_id = '12306003', app.region = 'us-east-1',
      app.name = 'nodejs', app.version = '20.11.0', app.source_fact_id = 'f-app-e2e'
MERGE (prof:CloudResource {uid: $profE2E}) SET prof.id = $profE2E, prof.name = 'prof-e2e'
MERGE (role:CloudResource {uid: $roleE2E}) SET role.id = $roleE2E, role.name = 'role-e2e', role.resource_type = 'aws_iam_role'
MERGE (ar:CloudResource {uid: $roleAssumedE2E}) SET ar.id = $roleAssumedE2E, ar.name = 'admin-e2e', ar.resource_type = 'aws_iam_role'
MERGE (isc:IAMWildcardScope {uid: $iamScopeE2E}) SET isc.id = $iamScopeE2E, isc.scope_kind = 'account', isc.service = '*'
MERGE (bkt:CloudResource {uid: $bucketE2E}) SET bkt.id = $bucketE2E, bkt.name = 'secrets-e2e', bkt.resource_type = 'aws_s3_bucket'
MERGE (h)-[:USES_PROFILE]->(prof)-[:HAS_ROLE]->(role)
MERGE (role)-[:CAN_ASSUME]->(ar)
MERGE (role)-[:CAN_ESCALATE_TO {primitives: ['iam:PassRole'], primitive_count: 1}]->(ar)
MERGE (role)-[:CAN_PERFORM_BROAD {wildcard_tier: 'full_admin', actions: ['*'], conditioned: false}]->(isc)
MERGE (role)-[:CAN_PERFORM {actions: ['s3:GetObject'], action_count: 1}]->(bkt)
MERGE (peer:CloudResource {uid: $peerE2E}) SET peer.id = $peerE2E, peer.name = 'db-e2e', peer.resource_type = 'aws_rds_db_instance'
MERGE (h)-[:CAN_REACH_LATERALLY {protocols: ['tcp'], port_ranges: ['5432'], reachability_scope: 'same_vpc', confidence_tier: 'exact'}]->(peer)
MERGE (eni:CloudResource {uid: $eniE2E}) SET eni.id = $eniE2E
MERGE (sg:CloudResource {uid: $sgE2E}) SET sg.id = $sgE2E, sg.name = 'sg-e2e'
MERGE (rule:SecurityGroupRule {uid: $ruleE2E}) SET rule.id = $ruleE2E, rule.ip_protocol = '-1', rule.from_port = -1, rule.to_port = -1
MERGE (cidr:CidrBlock {uid: $cidrE2E}) SET cidr.cidr = '0.0.0.0/0', cidr.is_internet = true
MERGE (eni)-[:AWS_ec2_network_interface_attached_to_resource]->(h)
MERGE (eni)-[:AWS_ec2_network_interface_uses_security_group]->(sg)-[:ALLOWS_EGRESS]->(rule)-[:TO]->(cidr)
MERGE (repo:Repository {id: $repoE2E}) SET repo.name = 'orders-e2e'
MERGE (wl:Workload {id: $wlE2E}) SET wl.name = 'orders-e2e', wl.repo_id = $repoE2E
MERGE (wi:WorkloadInstance {id: $wiE2E}) SET wi.uid = $wiE2E, wi.repo_id = $repoE2E, wi.environment = 'prod'
MERGE (repo)-[:DEFINES]->(wl)
MERGE (wi)-[:INSTANCE_OF]->(wl)
MERGE (wi)-[:USES]->(h)
MERGE (wi)-[:USES]->(peer)
MERGE (tsr:TerraformStateResource {uid: $tsrE2E}) SET tsr.id = $tsrE2E, tsr.address = 'aws_instance.e2e', tsr.resource_type = 'aws_instance'
MERGE (tr:TerraformResource {id: $trE2E}) SET tr.repo_id = $repoE2E
MERGE (tr)-[:MATCHES_STATE]->(tsr)
MERGE (tsr)-[:APPLIED_AS]->(h)
MERGE (ag:AdvisoryGroup {id: $agE2E}) SET ag.cve_ids = ['CVE-2026-1234']
MERGE (repo)-[:AFFECTED_BY {ecosystem: 'npm'}]->(ag)
MERGE (rd:RuntimeDeclaration {id: $rdE2E}) SET rd.runtime = 'nodejs', rd.raw_spec = '20.11.0'
MERGE (repo)-[:DECLARES_RUNTIME]->(rd)
MERGE (sink:CloudResource {uid: $sinkE2E}) SET sink.id = $sinkE2E, sink.name = 'audit-logs', sink.arn = 'arn:aws:s3:::audit-logs'
MERGE (ep)-[:LOGS_TO {log_source_type: 'alb_access_logs', target_service_type: 'aws_s3_bucket', resolution_mode: 'arn_exact'}]->(sink)`,
		Parameters: map[string]any{
			"hostE2E": hostE2E, "instE2E": "i-e2e-" + suffix, "scopeE2E": scopeE2E, "entryE2E": entryE2E,
			"ssmPlatE2E": ssmPlatE2E, "ssmAppE2E": ssmAppE2E, "profE2E": profE2E, "roleE2E": roleE2E,
			"roleAssumedE2E": roleAssumedE2E, "iamScopeE2E": iamScopeE2E, "bucketE2E": bucketE2E, "peerE2E": peerE2E,
			"eniE2E": eniE2E, "sgE2E": sgE2E, "ruleE2E": ruleE2E, "cidrE2E": cidrE2E,
			"repoE2E": repoE2E, "wlE2E": wlE2E, "wiE2E": wiE2E, "tsrE2E": tsrE2E, "trE2E": trE2E,
			"agE2E": agE2E, "rdE2E": rdE2E, "sinkE2E": sinkE2E,
		},
	}); err != nil {
		t.Fatalf("seed 6-domain host: %v", err)
	}

	writeE2EFinding := func(scopeID, findingUID string) {
		row := map[string]any{
			"uid": findingUID, "rule_id": "internet_exposed_imdsv1_broad_iam",
			"finding_title": "E2E critical finding", "finding_severity": "critical",
			"risk_score": 100, "factor_count": 5, "factors_json": `[]`,
			"factor_ids":   []string{"public_exposure", "imdsv1_enabled", "broad_iam"},
			"evidence_ids": []string{"f-exp-e2e"}, "omitted_collectors": []string{},
			"host_uid": hostE2E, "host_arn": "", "host_resource_id": "i-e2e-" + suffix,
			"host_name": "edge-e2e", "account_id": "12306003", "region": "us-east-1", "environment": "prod",
			"involved_resources": []map[string]string{
				{"resource_uid": hostE2E, "resource_role": "target_host"},
				{"resource_uid": entryE2E, "resource_role": "entry_point"},
			},
		}
		if err := writer.WriteToxicCombinationFindings(ctx, []map[string]any{row}, scopeID, "gen-1", ToxicCombinationEvidenceSource); err != nil {
			t.Fatalf("write finding %s (%s): %v", findingUID, scopeID, err)
		}
	}
	writeE2EFinding(scopeE2E, findingE2EOwned)
	writeE2EFinding(scopeForeign, findingE2EForeign)

	// Verify GET /api/v0/security/toxic-combinations against live Neo4j.
	secHandler := &querysecurity.Handler{Neo4j: runner, Profile: querycontract.ProfileLocalAuthoritative}
	secMux := http.NewServeMux()
	secHandler.Mount(secMux)
	secReq := httptest.NewRequest(http.MethodGet, "/api/v0/security/toxic-combinations?severity=critical", nil)
	secReq.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	secReq = secReq.WithContext(auth.ContextWithAuthContext(ctx, auth.AuthContext{
		Mode: auth.AuthModeScoped, AllowedScopeIDs: []string{scopeE2E},
	}))
	secRec := httptest.NewRecorder()
	secMux.ServeHTTP(secRec, secReq)
	if secRec.Code != http.StatusOK {
		t.Fatalf("security list status=%d body=%s", secRec.Code, secRec.Body.String())
	}
	var secEnv struct {
		Data querysecurity.ListResponse `json:"data"`
	}
	if err := json.Unmarshal(secRec.Body.Bytes(), &secEnv); err != nil {
		t.Fatalf("unmarshal security list: %v", err)
	}
	if len(secEnv.Data.Findings) != 1 || secEnv.Data.Findings[0].UID != findingE2EOwned {
		t.Fatalf("security list findings = %+v, want only [%s]; body=%s", secEnv.Data.Findings, findingE2EOwned, secRec.Body.String())
	}

	secRepoReq := httptest.NewRequest(http.MethodGet, "/api/v0/security/toxic-combinations?severity=critical", nil)
	secRepoReq.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	secRepoReq = secRepoReq.WithContext(auth.ContextWithAuthContext(ctx, auth.AuthContext{
		Mode: auth.AuthModeScoped, AllowedRepositoryIDs: []string{repoE2E},
	}))
	secRepoRec := httptest.NewRecorder()
	secMux.ServeHTTP(secRepoRec, secRepoReq)
	if secRepoRec.Code != http.StatusOK {
		t.Fatalf("security repo-only list status=%d body=%s", secRepoRec.Code, secRepoRec.Body.String())
	}
	var secRepoEnv struct {
		Data querysecurity.ListResponse `json:"data"`
	}
	if err := json.Unmarshal(secRepoRec.Body.Bytes(), &secRepoEnv); err != nil {
		t.Fatalf("unmarshal security repo-only list: %v", err)
	}
	if len(secRepoEnv.Data.Findings) != 0 {
		t.Fatalf("repo-only token without AWS scope grant saw %d findings, want 0", len(secRepoEnv.Data.Findings))
	}

	// Verify POST /api/v0/impact/host-blast-radius with AWS-scope token (no CloudResource.scope_id!).
	callHostBlastRadius := func(body string, actx auth.AuthContext) host.Response {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, host.RoutePath, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		req = req.WithContext(auth.ContextWithAuthContext(ctx, actx))
		rec := httptest.NewRecorder()
		host.Serve(rec, req, host.Dependencies{Neo4j: runner, Profile: querycontract.ProfileLocalAuthoritative})
		if rec.Code != http.StatusOK {
			t.Fatalf("host blast radius status=%d body=%s", rec.Code, rec.Body.String())
		}
		var env struct {
			Data host.Response `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal host blast radius: %v", err)
		}
		return env.Data
	}

	awsResp := callHostBlastRadius(fmt.Sprintf(`{"uid":%q}`, hostE2E), auth.AuthContext{
		Mode: auth.AuthModeScoped, AllowedScopeIDs: []string{scopeE2E}, AllowedRepositoryIDs: []string{repoE2E},
	})
	if !awsResp.Found || !awsResp.IngressEdge.OriginBypassRisk || !awsResp.IngressEdge.EntryPoints[0].OriginBypassRisk {
		t.Fatalf("expected bool origin_bypass_risk=true on live Neo4j response: %+v", awsResp.IngressEdge)
	}
	if len(awsResp.VPCLateralReachability.UnrestrictedEgressRules) != 1 || awsResp.VPCLateralReachability.UnrestrictedEgressRules[0].Protocol != "-1" {
		t.Fatalf("expected ip_protocol='-1' on live Neo4j egress rule: %+v", awsResp.VPCLateralReachability)
	}
	for name, status := range map[string]string{
		"ingress": awsResp.IngressEdge.Status,
		"posture": awsResp.HostPostureAndCVEs.Status,
		"iam":     awsResp.IAMBlastRadius.Status,
		"lateral": awsResp.VPCLateralReachability.Status,
		"code":    awsResp.CodeAndIaCOwnership.Status,
		"logs":    awsResp.ForensicLogLocations.Status,
	} {
		if status != "observed" {
			t.Fatalf("expected section %s to be observed on live 6-domain Neo4j seed, got %q", name, status)
		}
	}
	if len(awsResp.HostPostureAndCVEs.ToxicCombinations) != 1 || awsResp.HostPostureAndCVEs.ToxicCombinations[0].UID != findingE2EOwned {
		t.Fatalf("expected only %s returned, got %+v", findingE2EOwned, awsResp.HostPostureAndCVEs.ToxicCombinations)
	}
	if !slices.Contains(awsResp.WithheldSections, "toxic_combinations") {
		t.Fatalf("expected withheld_sections to include toxic_combinations when %s withheld, got %v", scopeForeign, awsResp.WithheldSections)
	}

	// Repo-only token on hostE2E withholds all AWS-scope findings cleanly; entry point returns 0 findings.
	repoOnlyResp := callHostBlastRadius(fmt.Sprintf(`{"uid":%q}`, hostE2E), auth.AuthContext{
		Mode: auth.AuthModeScoped, AllowedRepositoryIDs: []string{repoE2E},
	})
	if !repoOnlyResp.Found || len(repoOnlyResp.HostPostureAndCVEs.ToxicCombinations) != 0 || !slices.Contains(repoOnlyResp.WithheldSections, "toxic_combinations") {
		t.Fatalf("repo-only token must withhold foreign AWS toxic findings cleanly, got %+v", repoOnlyResp.HostPostureAndCVEs)
	}
	epResp := callHostBlastRadius(fmt.Sprintf(`{"uid":%q}`, entryE2E), auth.AuthContext{
		Mode: auth.AuthModeScoped, AllowedScopeIDs: []string{scopeE2E}, AllowedRepositoryIDs: []string{repoE2E},
	})
	if len(epResp.HostPostureAndCVEs.ToxicCombinations) != 0 {
		t.Fatalf("entry point UID must return 0 downstream hosts' findings, got %+v", epResp.HostPostureAndCVEs.ToxicCombinations)
	}
}
