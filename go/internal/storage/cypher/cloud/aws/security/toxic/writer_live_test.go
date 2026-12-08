// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package toxic

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/graph"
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

	driver, err := neo4jdriver.NewDriverWithContext(dsn, neo4jdriver.NoAuth())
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
WHERE n.uid IN [$hostA, $hostB, $entryA, $ssmAppA, $findingAStale, $findingAKept, $findingANew, $findingB]
   OR (n:Repository AND n.id = $repoA)
DETACH DELETE n`,
			Parameters: map[string]any{
				"hostA":         hostA,
				"hostB":         hostB,
				"entryA":        entryA,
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
MERGE (ha)-[:EXPOSED_VIA {exposure_mode: 'alb_target', waf_posture: 'no_waf', origin_bypass_risk: true, source_fact_ids: ['f-exp']}]->(ea)
MERGE (app:SSMHostApplication {uid: $ssmAppA})
  SET app.id = $ssmAppA, app.instance_id = $instA, app.account_id = '12306001', app.region = 'us-east-1', app.name = 'openssl', app.version = '1.1.1'`,
		Parameters: map[string]any{
			"hostA":   hostA,
			"hostB":   hostB,
			"entryA":  entryA,
			"ssmAppA": ssmAppA,
			"instA":   "i-a-" + suffix,
			"instB":   "i-b-" + suffix,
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

	mkFinding := func(uid, hostUID string) map[string]any {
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
			"involved_resources": []map[string]string{
				{"resource_uid": hostUID, "resource_role": "target_host"},
				{"resource_uid": entryA, "resource_role": "entry_point"},
				{"resource_uid": missingRes, "resource_role": "entry_point"},
			},
		}
	}

	if err := writer.WriteToxicCombinationFindings(ctx, []map[string]any{
		mkFinding(findingAStale, hostA),
		mkFinding(findingAKept, hostA),
	}, scopeA, "gen-1", ToxicCombinationEvidenceSource); err != nil {
		t.Fatalf("write scopeA gen-1: %v", err)
	}
	if err := writer.WriteToxicCombinationFindings(ctx, []map[string]any{
		mkFinding(findingB, hostB),
	}, scopeB, "gen-1", ToxicCombinationEvidenceSource); err != nil {
		t.Fatalf("write scopeB gen-1: %v", err)
	}

	assertToxicCount(ctx, t, runner, `MATCH (r:CloudResource {uid: $uid}) RETURN count(r) AS count`, map[string]any{"uid": missingRes}, 0, "missing CloudResource never fabricated")
	assertToxicCount(ctx, t, runner, `MATCH (f:ToxicCombinationFinding {uid: $uid})-[rel:INVOLVES_RESOURCE]->(r:CloudResource) RETURN count(rel) AS count`, map[string]any{"uid": findingAStale}, 2, "gen-1 finding edges only link existing resources")

	if err := writer.WriteToxicCombinationFindings(ctx, []map[string]any{
		mkFinding(findingAKept, hostA),
		mkFinding(findingANew, hostA),
	}, scopeA, "gen-2", ToxicCombinationEvidenceSource); err != nil {
		t.Fatalf("write scopeA gen-2: %v", err)
	}
	if err := writer.RetractToxicCombinationFindings(ctx, []string{scopeA}, "gen-2", ToxicCombinationEvidenceSource); err != nil {
		t.Fatalf("retract scopeA prior gens: %v", err)
	}

	assertToxicCount(ctx, t, runner, `MATCH (f:ToxicCombinationFinding {uid: $uid}) RETURN count(f) AS count`, map[string]any{"uid": findingAStale}, 0, "stale gen-1 finding deleted")
	assertToxicCount(ctx, t, runner, `MATCH (f:ToxicCombinationFinding {uid: $uid}) RETURN count(f) AS count`, map[string]any{"uid": findingAKept}, 1, "gen-2 kept finding survives")
	assertToxicCount(ctx, t, runner, `MATCH (f:ToxicCombinationFinding {uid: $uid}) RETURN count(f) AS count`, map[string]any{"uid": findingANew}, 1, "gen-2 new finding survives")
	assertToxicCount(ctx, t, runner, `MATCH (f:ToxicCombinationFinding {uid: $uid}) RETURN count(f) AS count`, map[string]any{"uid": findingB}, 1, "sibling scopeB finding survives")
	assertToxicCount(ctx, t, runner, `MATCH (r:CloudResource {uid: $uid}) RETURN count(r) AS count`, map[string]any{"uid": hostA}, 1, "hostA CloudResource survives DETACH DELETE")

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
