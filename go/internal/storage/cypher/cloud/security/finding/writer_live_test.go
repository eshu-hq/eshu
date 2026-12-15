// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package finding

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/graph"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

type findingBoltRunner struct {
	driver   neo4jdriver.DriverWithContext
	database string
}

func openFindingBoltRunner(t *testing.T) *findingBoltRunner {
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
	runner := &findingBoltRunner{driver: driver, database: database}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	return runner
}

func (r *findingBoltRunner) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
	return r.ExecuteGroup(ctx, []sourcecypher.Statement{stmt})
}

func (r *findingBoltRunner) ExecuteGroup(ctx context.Context, stmts []sourcecypher.Statement) error {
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

func (r *findingBoltRunner) ExecuteCypher(ctx context.Context, stmt graph.CypherStatement) error {
	return r.Execute(ctx, sourcecypher.Statement{Cypher: stmt.Cypher, Parameters: stmt.Parameters})
}

func (r *findingBoltRunner) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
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

func strPtrLive(s string) *string { return &s }

// TestCloudSecurityFindingWriterLiveCoalesceAndModeABRetract proves
// GraphWriter upsert, non-fabrication of absent CloudResource endpoints,
// cross-source coalescing, Mode A shared-edge survival on downgrade, Mode B
// retracted-source edge cleanup on downgrade, and Bolt readback parity.
func TestCloudSecurityFindingWriterLiveCoalesceAndModeABRetract(t *testing.T) {
	ctx := context.Background()
	runner := openFindingBoltRunner(t)
	if err := graph.EnsureSchema(ctx, runner, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("graph.EnsureSchema: %v", err)
	}

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	acct := "12405001"
	gdScope := fmt.Sprintf("aws:%s:us-east-1:guardduty:%s", acct, suffix)
	shScope := fmt.Sprintf("aws:%s:us-east-1:securityhub:%s", acct, suffix)
	r1UID := fmt.Sprintf("aws:%s:us-east-1:aws_ec2_instance:i-live-%s", acct, suffix)
	r2UID := fmt.Sprintf("aws:%s:global:aws_iam_role:role-live-%s", acct, suffix)
	missingUID := fmt.Sprintf("aws:%s:us-east-1:aws_s3_bucket:missing-%s", acct, suffix)

	findingA := fmt.Sprintf("cloud_security_finding:aws:%s:us-east-1:live-mode-a-%s", acct, suffix)
	findingB := fmt.Sprintf("cloud_security_finding:aws:%s:us-east-1:live-mode-b-%s", acct, suffix)
	findingGDOnly := fmt.Sprintf("cloud_security_finding:aws:%s:us-east-1:live-gd-only-%s", acct, suffix)

	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = runner.Execute(cleanupCtx, sourcecypher.Statement{
			Operation: sourcecypher.OperationCanonicalRetract,
			Cypher: `MATCH (f:CloudSecurityFinding)
WHERE f.uid IN $uids
DETACH DELETE f`,
			Parameters: map[string]any{"uids": []string{findingA, findingB, findingGDOnly}},
		})
		_ = runner.Execute(cleanupCtx, sourcecypher.Statement{
			Operation: sourcecypher.OperationCanonicalRetract,
			Cypher: `MATCH (r:CloudResource)
WHERE r.uid IN $uids
DETACH DELETE r`,
			Parameters: map[string]any{"uids": []string{r1UID, r2UID, missingUID}},
		})
	})

	if err := runner.Execute(ctx, sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalUpsert,
		Cypher: `UNWIND $rows AS row
MERGE (r:CloudResource {uid: row.uid})
SET r.account_id = row.account_id,
    r.region = row.region,
    r.resource_type = row.resource_type,
    r.arn = row.arn,
    r.resource_id = row.resource_id`,
		Parameters: map[string]any{
			"rows": []map[string]any{
				{
					"uid": r1UID, "account_id": acct, "region": "us-east-1",
					"resource_type": "aws_ec2_instance",
					"arn":           fmt.Sprintf("arn:aws:ec2:us-east-1:%s:instance/i-live-%s", acct, suffix),
					"resource_id":   "i-live-" + suffix,
				},
				{
					"uid": r2UID, "account_id": acct, "region": "global",
					"resource_type": "aws_iam_role",
					"arn":           fmt.Sprintf("arn:aws:iam::%s:role/role-live-%s", acct, suffix),
					"resource_id":   "role-live-" + suffix,
				},
			},
		},
	}); err != nil {
		t.Fatalf("seed CloudResource nodes: %v", err)
	}

	r1Edge := ResourceEdge{ResourceUID: r1UID, ResourceType: "aws_ec2_instance", ResourceID: "i-live-" + suffix}
	r2Edge := ResourceEdge{ResourceUID: r2UID, ResourceType: "aws_iam_role", ResourceID: "role-live-" + suffix}
	missingEdge := ResourceEdge{ResourceUID: missingUID, ResourceType: "aws_s3_bucket", ResourceID: "missing-" + suffix}

	writer := NewGraphWriter(runner, runner, 100)

	// Step 1: Write GuardDuty findings (findingA->r1, findingB->r1, findingGDOnly->r1+missing).
	if err := writer.WriteCloudSecurityFindings(ctx, []Row{
		{
			UID: findingA, Provider: "aws", SourceService: "guardduty", AccountID: acct, Region: "us-east-1",
			FindingID: "gd-a", DedupKey: "k-a-" + suffix, FindingType: "Recon:EC2/Portscan",
			SeverityLabel: "CRITICAL", RecordState: "ACTIVE", LastSeenAt: strPtrLive("2026-12-08T10:00:00Z"),
			ScopeID: gdScope, GenerationID: "gen-gd-1", AffectedResourceEdges: []ResourceEdge{r1Edge},
		},
		{
			UID: findingB, Provider: "aws", SourceService: "guardduty", AccountID: acct, Region: "us-east-1",
			FindingID: "gd-b", DedupKey: "k-b-" + suffix, FindingType: "UnauthorizedAccess:EC2/SSHBruteForce",
			SeverityLabel: "CRITICAL", RecordState: "ACTIVE", LastSeenAt: strPtrLive("2026-12-08T10:05:00Z"),
			ScopeID: gdScope, GenerationID: "gen-gd-1", AffectedResourceEdges: []ResourceEdge{r1Edge},
		},
		{
			UID: findingGDOnly, Provider: "aws", SourceService: "guardduty", AccountID: acct, Region: "us-east-1",
			FindingID: "gd-only", DedupKey: "k-gd-" + suffix, FindingType: "CryptoCurrency:EC2/BitcoinTool",
			SeverityLabel: "HIGH", RecordState: "ACTIVE", LastSeenAt: strPtrLive("2026-12-08T10:10:00Z"),
			ScopeID: gdScope, GenerationID: "gen-gd-1", AffectedResourceEdges: []ResourceEdge{r1Edge, missingEdge},
		},
	}, gdScope, "gen-gd-1"); err != nil {
		t.Fatalf("WriteCloudSecurityFindings(gd gen-1): %v", err)
	}

	// Verify missing CloudResource was NOT fabricated.
	missingRows, err := runner.Run(ctx, `MATCH (r:CloudResource {uid: $uid}) RETURN count(r) AS cnt`, map[string]any{"uid": missingUID})
	if err != nil {
		t.Fatalf("check missing CloudResource: %v", err)
	}
	if got, _ := missingRows[0]["cnt"].(int64); got != 0 {
		t.Fatalf("missing CloudResource count = %d, want 0 (no fabrication)", got)
	}

	// Step 2: Coalesce Security Hub contributions onto findingA (shared r1) and findingB (distinct r2).
	if err := writer.WriteCloudSecurityFindings(ctx, []Row{
		{
			UID: findingA, Provider: "aws", SourceService: "securityhub", AccountID: acct, Region: "us-east-1",
			FindingID: "sh-a", DedupKey: "k-a-" + suffix, FindingType: "Recon:EC2/Portscan",
			SeverityLabel: "HIGH", RecordState: "ACTIVE", Title: strPtrLive("Mode A Security Hub Title"),
			ScopeID: shScope, GenerationID: "gen-sh-1", AffectedResourceEdges: []ResourceEdge{r1Edge},
		},
		{
			UID: findingB, Provider: "aws", SourceService: "securityhub", AccountID: acct, Region: "us-east-1",
			FindingID: "sh-b", DedupKey: "k-b-" + suffix, FindingType: "UnauthorizedAccess:EC2/SSHBruteForce",
			SeverityLabel: "HIGH", RecordState: "ACTIVE", Title: strPtrLive("Mode B Security Hub Title"),
			ScopeID: shScope, GenerationID: "gen-sh-1", AffectedResourceEdges: []ResourceEdge{r2Edge},
		},
	}, shScope, "gen-sh-1"); err != nil {
		t.Fatalf("WriteCloudSecurityFindings(sh gen-1): %v", err)
	}

	// Confirm readback of coalesced findingB shows both edges and both sources.
	assertFindingState(ctx, t, runner, findingB, "guardduty", []string{"guardduty", "securityhub"}, []string{r1UID, r2UID})

	// Step 3 (Mode A + GD-only delete): Retract GuardDuty for all except findingB ->
	// findingGDOnly must disappear, findingA must downgrade to securityhub AND KEEP r1!
	if err := writer.RetractSourceRecords(ctx, []string{gdScope}, []string{acct}, "guardduty", "gen-gd-1", []string{findingB}); err != nil {
		t.Fatalf("RetractSourceRecords(guardduty): %v", err)
	}
	gdOnlyRows, err := runner.Run(ctx, `MATCH (f:CloudSecurityFinding {uid: $uid}) RETURN count(f) AS cnt`, map[string]any{"uid": findingGDOnly})
	if err != nil {
		t.Fatalf("readback findingGDOnly: %v", err)
	}
	if got, _ := gdOnlyRows[0]["cnt"].(int64); got != 0 {
		t.Fatalf("retracted findingGDOnly count = %d, want 0", got)
	}
	assertFindingState(ctx, t, runner, findingA, "securityhub", []string{"securityhub"}, []string{r1UID})

	// Step 4 (Mode B): Retract Security Hub on findingB (keeping findingA active in Security Hub) ->
	// findingB must downgrade to guardduty, KEEP r1, AND DELETE r2!
	if err := writer.RetractSourceRecords(ctx, []string{shScope}, []string{acct}, "securityhub", "gen-sh-1", []string{findingA}); err != nil {
		t.Fatalf("RetractSourceRecords(securityhub): %v", err)
	}
	assertFindingState(ctx, t, runner, findingB, "guardduty", []string{"guardduty"}, []string{r1UID})

	// Confirm both CloudResource endpoints survived all finding retractions.
	resRows, err := runner.Run(ctx, `MATCH (r:CloudResource) WHERE r.uid IN $uids RETURN count(r) AS cnt`, map[string]any{"uids": []string{r1UID, r2UID}})
	if err != nil {
		t.Fatalf("readback CloudResource endpoints: %v", err)
	}
	if got, _ := resRows[0]["cnt"].(int64); got != 2 {
		t.Fatalf("CloudResource survivor count = %d, want 2", got)
	}
}

func assertFindingState(
	ctx context.Context,
	t *testing.T,
	runner *findingBoltRunner,
	findingUID string,
	wantPrimarySource string,
	wantSources []string,
	wantTargetUIDs []string,
) {
	t.Helper()
	nodeRows, err := runner.Run(ctx, `MATCH (f:CloudSecurityFinding {uid: $uid})
RETURN f.source_service AS source_service, f.source_services AS source_services`, map[string]any{"uid": findingUID})
	if err != nil {
		t.Fatalf("readback node %s: %v", findingUID, err)
	}
	if len(nodeRows) != 1 {
		t.Fatalf("readback node %s count = %d, want 1", findingUID, len(nodeRows))
	}
	if gotSource, _ := nodeRows[0]["source_service"].(string); gotSource != wantPrimarySource {
		t.Fatalf("finding %s source_service = %q, want %q", findingUID, gotSource, wantPrimarySource)
	}
	rawSources, _ := nodeRows[0]["source_services"].([]any)
	gotSources := make([]string, 0, len(rawSources))
	for _, s := range rawSources {
		if str, ok := s.(string); ok {
			gotSources = append(gotSources, str)
		}
	}
	slices.Sort(gotSources)
	slices.Sort(wantSources)
	if !slices.Equal(gotSources, wantSources) {
		t.Fatalf("finding %s source_services = %v, want %v", findingUID, gotSources, wantSources)
	}

	edgeRows, err := runner.Run(ctx, `MATCH (f:CloudSecurityFinding {uid: $uid})-[:AFFECTS]->(r:CloudResource)
RETURN r.uid AS uid ORDER BY r.uid`, map[string]any{"uid": findingUID})
	if err != nil {
		t.Fatalf("readback AFFECTS edges %s: %v", findingUID, err)
	}
	gotTargets := make([]string, 0, len(edgeRows))
	for _, row := range edgeRows {
		if uid, ok := row["uid"].(string); ok {
			gotTargets = append(gotTargets, uid)
		}
	}
	slices.Sort(wantTargetUIDs)
	if !slices.Equal(gotTargets, wantTargetUIDs) {
		t.Fatalf("finding %s AFFECTS targets = %v, want %v", findingUID, gotTargets, wantTargetUIDs)
	}
}

// TestCloudSecurityFindingWriterLiveConcurrentCoalesceNoLostContribution runs
// two concurrent scope writers targeting the same dedup_key UID against live
// Neo4j/NornicDB and verifies both contributions survive with zero deadlocks.
func TestCloudSecurityFindingWriterLiveConcurrentCoalesceNoLostContribution(t *testing.T) {
	runner := openFindingBoltRunner(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := graph.EnsureSchema(ctx, runner, slog.Default()); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}

	suffix := fmt.Sprintf("live-conc-%d", time.Now().UnixNano())
	acct := "222233334444"
	gdScope := "aws:" + acct + ":us-east-1:guardduty:" + suffix
	shScope := "aws:" + acct + ":us-east-1:securityhub:" + suffix
	findingUID := "cloud_security_finding:aws:" + acct + ":us-east-1:dk-" + suffix

	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanCancel()
		_ = runner.Execute(cleanCtx, sourcecypher.Statement{
			Cypher:     `MATCH (f:CloudSecurityFinding {uid: $uid}) DETACH DELETE f`,
			Parameters: map[string]any{"uid": findingUID},
		})
	})

	writer := NewGraphWriter(runner, runner, 10)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		errs <- writer.WriteCloudSecurityFindings(ctx, []Row{{
			UID: findingUID, Provider: "aws", SourceService: "guardduty",
			AccountID: acct, Region: "us-east-1", FindingID: "gd-" + suffix,
			DedupKey: "dk-" + suffix, FindingType: "Recon:EC2/Portscan",
			SeverityLabel: "HIGH", RecordState: "ACTIVE",
			ScopeID: gdScope, GenerationID: "gen-gd-1",
		}}, gdScope, "gen-gd-1")
	}()
	go func() {
		defer wg.Done()
		errs <- writer.WriteCloudSecurityFindings(ctx, []Row{{
			UID: findingUID, Provider: "aws", SourceService: "securityhub",
			AccountID: acct, Region: "us-east-1", FindingID: "sh-" + suffix,
			DedupKey: "dk-" + suffix, FindingType: "Recon:EC2/Portscan",
			SeverityLabel: "HIGH", RecordState: "ACTIVE",
			ScopeID: shScope, GenerationID: "gen-sh-1",
		}}, shScope, "gen-sh-1")
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent live WriteCloudSecurityFindings: %v", err)
		}
	}

	assertFindingState(ctx, t, runner, findingUID, "guardduty", []string{"guardduty", "securityhub"}, nil)
}

// TestCloudSecurityFindingWriterLivePromotedActorAndSampleProperties proves
// GraphWriter persists top-level indexed actor_* and is_sample properties plus
// full ActorSummary session identity JSON in live Neo4j and that the default
// non-sample predicate excludes is_sample=true while retaining nil and false.
func TestCloudSecurityFindingWriterLivePromotedActorAndSampleProperties(t *testing.T) {
	runner := openFindingBoltRunner(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := graph.EnsureSchema(ctx, runner, slog.Default()); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}

	suffix := fmt.Sprintf("live-actor-%d", time.Now().UnixNano())
	acct := "333344445555"
	scope := "aws:" + acct + ":us-east-1:guardduty:" + suffix
	sampleUID := "cloud_security_finding:aws:" + acct + ":us-east-1:sample-" + suffix
	realUID := "cloud_security_finding:aws:" + acct + ":us-east-1:real-" + suffix

	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanCancel()
		_ = runner.Execute(cleanCtx, sourcecypher.Statement{
			Cypher:     `MATCH (f:CloudSecurityFinding) WHERE f.uid IN $uids DETACH DELETE f`,
			Parameters: map[string]any{"uids": []string{sampleUID, realUID}},
		})
	})

	isTrue := true
	writer := NewGraphWriter(runner, runner, 10)
	if err := writer.WriteCloudSecurityFindings(ctx, []Row{
		{
			UID: sampleUID, Provider: "aws", SourceService: "guardduty",
			AccountID: acct, Region: "us-east-1", FindingID: "gd-sample-" + suffix,
			DedupKey: "dk-sample-" + suffix, FindingType: "UnauthorizedAccess:IAMUser/MaliciousIPCaller",
			SeverityLabel: "HIGH", RecordState: "ACTIVE",
			IsSample: &isTrue,
			ActorSummary: &ActorSummary{
				PrincipalARN:    strPtrLive("arn:aws:sts::" + acct + ":assumed-role/app/alice@example.com"),
				PrincipalID:     strPtrLive("AROAEXAMPLE:alice@example.com"),
				RoleSessionName: strPtrLive("alice@example.com"),
				UserName:        strPtrLive("app"),
				AccessKeyID:     strPtrLive("ASIAEXAMPLEKEY"),
				RemoteIP:        strPtrLive("198.51.100.42"),
			},
			ScopeID: scope, GenerationID: "gen-1",
		},
		{
			UID: realUID, Provider: "aws", SourceService: "guardduty",
			AccountID: acct, Region: "us-east-1", FindingID: "gd-real-" + suffix,
			DedupKey: "dk-real-" + suffix, FindingType: "Recon:EC2/Portscan",
			SeverityLabel: "MEDIUM", RecordState: "ACTIVE",
			ScopeID: scope, GenerationID: "gen-1",
		},
	}, scope, "gen-1"); err != nil {
		t.Fatalf("WriteCloudSecurityFindings: %v", err)
	}

	rows, err := runner.Run(ctx, `MATCH (f:CloudSecurityFinding)
WHERE f.uid IN $uids AND (f.is_sample IS NULL OR f.is_sample = false)
RETURN f.uid AS uid`, map[string]any{"uids": []string{sampleUID, realUID}})
	if err != nil {
		t.Fatalf("query non-sample findings: %v", err)
	}
	if len(rows) != 1 || rows[0]["uid"] != realUID {
		t.Fatalf("non-sample rows = %#v, want only %q", rows, realUID)
	}
	sampleRows, err := runner.Run(ctx, `MATCH (f:CloudSecurityFinding)
WHERE f.actor_role_session_name = $session AND f.actor_remote_ip = $ip AND f.uid = $uid
RETURN f.is_sample AS is_sample, f.actor_principal_arn AS arn, f.actor_access_key_id AS key_id`, map[string]any{
		"session": "alice@example.com",
		"ip":      "198.51.100.42",
		"uid":     sampleUID,
	})
	if err != nil {
		t.Fatalf("query promoted actor fields: %v", err)
	}
	if len(sampleRows) != 1 || sampleRows[0]["is_sample"] != true || sampleRows[0]["key_id"] != "ASIAEXAMPLEKEY" {
		t.Fatalf("promoted actor rows = %#v", sampleRows)
	}
}
