// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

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

	sdkgraph "github.com/eshu-hq/eshu-sdk/runtimecontract/graph"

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
		t.Fatalf("ESHU_CYPHER_BOLT_DSN/ESHU_NEO4J_URI must be set when running -tags live_neo4j_answer_truth")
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

func (r *findingBoltRunner) ExecuteCypher(ctx context.Context, stmt sdkgraph.CypherStatement) error {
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

func (r *findingBoltRunner) profileQuery(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, neo4jdriver.ProfiledPlan, error) {
	session := r.driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeRead,
		DatabaseName: r.database,
	})
	defer func() { _ = session.Close(ctx) }()
	res, err := session.Run(ctx, "PROFILE "+cypher, params)
	if err != nil {
		return nil, nil, err
	}
	recs, err := res.Collect(ctx)
	if err != nil {
		return nil, nil, err
	}
	summary, err := res.Consume(ctx)
	if err != nil {
		return nil, nil, err
	}
	rows := make([]map[string]any, 0, len(recs))
	for _, rec := range recs {
		rows = append(rows, rec.AsMap())
	}
	return rows, summary.Profile(), nil
}

func sumProfileDBHits(plan neo4jdriver.ProfiledPlan) int64 {
	if plan == nil {
		return 0
	}
	total := plan.DbHits()
	for _, child := range plan.Children() {
		total += sumProfileDBHits(child)
	}
	return total
}

func formatProfilePlan(plan neo4jdriver.ProfiledPlan, indent int) string {
	if plan == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s%s rows=%d dbHits=%d args=%v\n",
		strings.Repeat("  ", indent), plan.Operator(), plan.Records(), plan.DbHits(), plan.Arguments())
	for _, child := range plan.Children() {
		b.WriteString(formatProfilePlan(child, indent+1))
	}
	return b.String()
}

// TestCloudSecurityFindingWriterLiveDelegatedAdminCoalesceRetractAndProfile
// proves delegated-admin cross-account coalescing, contributing-scope
// retraction via f.scope_ids, bidirectional downgrade without deleting the
// surviving scope's contribution, replay idempotence, and captures a live
// Neo4j PROFILE of lookupFindingsByContributingScopeIDsCypher.
func TestCloudSecurityFindingWriterLiveDelegatedAdminCoalesceRetractAndProfile(t *testing.T) {
	runner := openFindingBoltRunner(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := graph.EnsureSchema(ctx, runner, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("graph.EnsureSchema: %v", err)
	}

	suffix := fmt.Sprintf("deleg-%d", time.Now().UnixNano())
	adminAcct := "111111111111"
	memberAcct := "222222222222"
	otherAcct := "333333333333"
	adminScope := fmt.Sprintf("aws:%s:us-east-1:guardduty:%s", adminAcct, suffix)
	memberScope := fmt.Sprintf("aws:%s:us-east-1:guardduty:%s", memberAcct, suffix)
	otherScope := fmt.Sprintf("aws:%s:us-east-1:guardduty:%s", otherAcct, suffix)
	memberResUID := fmt.Sprintf("aws:%s:us-east-1:aws_ec2_instance:i-mem-%s", memberAcct, suffix)

	sharedUID := fmt.Sprintf("cloud_security_finding:aws:%s:us-east-1:shared-%s", memberAcct, suffix)
	adminOnlyUID := fmt.Sprintf("cloud_security_finding:aws:%s:us-east-1:admin-only-%s", memberAcct, suffix)

	const noiseCount = 500
	allFindingUIDs := make([]string, 0, noiseCount+2)
	allFindingUIDs = append(allFindingUIDs, sharedUID, adminOnlyUID)
	noiseRows := make([]Row, 0, noiseCount)
	for i := range noiseCount {
		uid := fmt.Sprintf("cloud_security_finding:aws:%s:us-east-1:noise-%03d-%s", otherAcct, i, suffix)
		allFindingUIDs = append(allFindingUIDs, uid)
		noiseRows = append(noiseRows, Row{
			UID: uid, Provider: "aws", SourceService: "guardduty", AccountID: otherAcct, Region: "us-east-1",
			FindingID: fmt.Sprintf("gd-noise-%03d", i), DedupKey: fmt.Sprintf("dk-noise-%03d-%s", i, suffix),
			FindingType: "Recon:EC2/Portscan", SeverityLabel: "LOW", RecordState: "ACTIVE",
			ScopeID: otherScope, GenerationID: "gen-noise-1",
		})
	}

	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanCancel()
		_ = runner.Execute(cleanCtx, sourcecypher.Statement{
			Operation:  sourcecypher.OperationCanonicalRetract,
			Cypher:     `MATCH (f:CloudSecurityFinding) WHERE f.uid IN $uids DETACH DELETE f`,
			Parameters: map[string]any{"uids": allFindingUIDs},
		})
		_ = runner.Execute(cleanCtx, sourcecypher.Statement{
			Operation:  sourcecypher.OperationCanonicalRetract,
			Cypher:     `MATCH (r:CloudResource {uid: $uid}) DETACH DELETE r`,
			Parameters: map[string]any{"uid": memberResUID},
		})
	})

	if err := runner.Execute(ctx, sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalUpsert,
		Cypher: `MERGE (r:CloudResource {uid: $uid})
SET r.account_id = $account_id,
    r.region = 'us-east-1',
    r.resource_type = 'aws_ec2_instance',
    r.arn = $arn,
    r.resource_id = $rid,
    r.scope_id = $scope_id`,
		Parameters: map[string]any{
			"uid":        memberResUID,
			"account_id": memberAcct,
			"arn":        fmt.Sprintf("arn:aws:ec2:us-east-1:%s:instance/i-mem-%s", memberAcct, suffix),
			"rid":        "i-mem-" + suffix,
			"scope_id":   fmt.Sprintf("aws:%s:us-east-1", memberAcct),
		},
	}); err != nil {
		t.Fatalf("seed member CloudResource: %v", err)
	}

	writer := NewGraphWriter(runner, runner, 100)
	if err := writer.WriteCloudSecurityFindings(ctx, noiseRows, otherScope, "gen-noise-1"); err != nil {
		t.Fatalf("WriteCloudSecurityFindings(noise): %v", err)
	}

	memberEdge := ResourceEdge{
		ResourceUID: memberResUID, ResourceType: "aws_ec2_instance",
		ResourceID: "i-mem-" + suffix,
	}

	// Step 1: Admin writes delegated member findings (one with member resource edge, one edge-less).
	adminSharedRow := Row{
		UID: sharedUID, Provider: "aws", SourceService: "guardduty", AccountID: memberAcct, Region: "us-east-1",
		FindingID: "gd-shared", DedupKey: "dk-shared-" + suffix, FindingType: "Recon:EC2/Portscan",
		SeverityLabel: "HIGH", RecordState: "ACTIVE", ScopeID: adminScope, GenerationID: "gen-admin-1",
		AffectedResourceEdges: []ResourceEdge{memberEdge},
	}
	adminOnlyRow := Row{
		UID: adminOnlyUID, Provider: "aws", SourceService: "guardduty", AccountID: memberAcct, Region: "us-east-1",
		FindingID: "gd-admin-only", DedupKey: "dk-admin-only-" + suffix, FindingType: "Recon:EC2/Portscan",
		SeverityLabel: "MEDIUM", RecordState: "ACTIVE", ScopeID: adminScope, GenerationID: "gen-admin-1",
	}
	if err := writer.WriteCloudSecurityFindings(ctx, []Row{adminSharedRow, adminOnlyRow}, adminScope, "gen-admin-1"); err != nil {
		t.Fatalf("WriteCloudSecurityFindings(admin gen-1): %v", err)
	}

	// Step 2: Member scope writes the same finding -> coalesces to one UID with two contributing scopes.
	memberSharedRow := adminSharedRow
	memberSharedRow.ScopeID = memberScope
	memberSharedRow.GenerationID = "gen-member-1"
	if err := writer.WriteCloudSecurityFindings(ctx, []Row{memberSharedRow}, memberScope, "gen-member-1"); err != nil {
		t.Fatalf("WriteCloudSecurityFindings(member gen-1): %v", err)
	}
	assertFindingScopesAndAccount(ctx, t, runner, sharedUID, memberAcct, []string{adminScope, memberScope}, []string{memberResUID})
	assertFindingScopesAndAccount(ctx, t, runner, adminOnlyUID, memberAcct, []string{adminScope}, nil)

	// Step 3: Live Neo4j PROFILE of lookupFindingsByContributingScopeIDsCypher.
	profileRows, plan, err := runner.profileQuery(ctx, lookupFindingsByContributingScopeIDsCypher, map[string]any{
		"scope_ids": []string{adminScope},
	})
	if err != nil {
		t.Fatalf("PROFILE lookupFindingsByContributingScopeIDsCypher: %v", err)
	}
	if len(profileRows) != 2 {
		t.Fatalf("PROFILE candidate lookup returned %d rows, want 2: %+v", len(profileRows), profileRows)
	}
	if plan == nil {
		t.Fatal("PROFILE plan = nil, want non-nil ProfiledPlan")
	}
	if gotRows := plan.Records(); gotRows != 2 {
		t.Fatalf("PROFILE root rows = %d, want 2", gotRows)
	}
	totalHits := sumProfileDBHits(plan)
	maxHits := int64(3*(noiseCount+2) + 50)
	if totalHits <= 0 || totalHits > maxHits {
		t.Fatalf("PROFILE total dbHits = %d, want in (0, %d] for %d seeded findings\n%s",
			totalHits, maxHits, noiseCount+2, formatProfilePlan(plan, 0))
	}
	t.Logf("PROFILE lookupFindingsByContributingScopeIDsCypher (total_seeded=%d, matched=%d, total_dbHits=%d):\n%s",
		noiseCount+2, len(profileRows), totalHits, formatProfilePlan(plan, 0))

	// Step 4: Admin discovers guardduty via f.scope_ids (passing ONLY adminAcct) and retracts empty generation.
	listed, err := writer.ListScopeSourceServices(ctx, []string{adminScope}, []string{adminAcct})
	if err != nil {
		t.Fatalf("ListScopeSourceServices(admin): %v", err)
	}
	if !slices.Equal(listed, []string{"guardduty"}) {
		t.Fatalf("ListScopeSourceServices(admin) = %v, want [guardduty]", listed)
	}
	if err := writer.RetractSourceRecords(ctx, []string{adminScope}, []string{adminAcct}, "guardduty", "gen-admin-2", nil); err != nil {
		t.Fatalf("RetractSourceRecords(admin empty gen): %v", err)
	}
	adminOnlyCount, err := runner.Run(ctx, `MATCH (f:CloudSecurityFinding {uid: $uid}) RETURN count(f) AS cnt`, map[string]any{"uid": adminOnlyUID})
	if err != nil {
		t.Fatalf("check adminOnly deleted: %v", err)
	}
	if got, _ := adminOnlyCount[0]["cnt"].(int64); got != 0 {
		t.Fatalf("adminOnlyUID survived empty admin retract: count=%d", got)
	}
	assertFindingScopesAndAccount(ctx, t, runner, sharedUID, memberAcct, []string{memberScope}, []string{memberResUID})

	// Step 5: Re-emit admin contribution, then retract member scope -> shared downgrades to adminScope!
	adminSharedRow.GenerationID = "gen-admin-3"
	if err := writer.WriteCloudSecurityFindings(ctx, []Row{adminSharedRow}, adminScope, "gen-admin-3"); err != nil {
		t.Fatalf("WriteCloudSecurityFindings(admin gen-3): %v", err)
	}
	if err := writer.RetractSourceRecords(ctx, []string{memberScope}, []string{memberAcct}, "guardduty", "gen-member-2", nil); err != nil {
		t.Fatalf("RetractSourceRecords(member empty gen): %v", err)
	}
	assertFindingScopesAndAccount(ctx, t, runner, sharedUID, memberAcct, []string{adminScope}, []string{memberResUID})

	// Step 6: Replay idempotence.
	memberSharedRow.GenerationID = "gen-member-3"
	for range 2 {
		if err := writer.WriteCloudSecurityFindings(ctx, []Row{adminSharedRow}, adminScope, "gen-admin-3"); err != nil {
			t.Fatalf("replay admin write: %v", err)
		}
		if err := writer.WriteCloudSecurityFindings(ctx, []Row{memberSharedRow}, memberScope, "gen-member-3"); err != nil {
			t.Fatalf("replay member write: %v", err)
		}
	}
	assertFindingScopesAndAccount(ctx, t, runner, sharedUID, memberAcct, []string{adminScope, memberScope}, []string{memberResUID})
}

func assertFindingScopesAndAccount(
	ctx context.Context,
	t *testing.T,
	runner *findingBoltRunner,
	findingUID string,
	wantAccountID string,
	wantScopeIDs []string,
	wantTargetUIDs []string,
) {
	t.Helper()
	rows, err := runner.Run(ctx, `MATCH (f:CloudSecurityFinding {uid: $uid})
RETURN f.account_id AS account_id, f.scope_ids AS scope_ids`, map[string]any{"uid": findingUID})
	if err != nil {
		t.Fatalf("readback %s: %v", findingUID, err)
	}
	if len(rows) != 1 {
		t.Fatalf("finding %s count = %d, want 1", findingUID, len(rows))
	}
	if gotAcct, _ := rows[0]["account_id"].(string); gotAcct != wantAccountID {
		t.Fatalf("finding %s account_id = %q, want %q", findingUID, gotAcct, wantAccountID)
	}
	rawScopes, _ := rows[0]["scope_ids"].([]any)
	gotScopes := make([]string, 0, len(rawScopes))
	for _, s := range rawScopes {
		if str, ok := s.(string); ok {
			gotScopes = append(gotScopes, str)
		}
	}
	slices.Sort(gotScopes)
	wantSorted := slices.Clone(wantScopeIDs)
	slices.Sort(wantSorted)
	if !slices.Equal(gotScopes, wantSorted) {
		t.Fatalf("finding %s scope_ids = %v, want %v", findingUID, gotScopes, wantSorted)
	}
	edgeRows, err := runner.Run(ctx, `MATCH (f:CloudSecurityFinding {uid: $uid})-[:AFFECTS]->(r:CloudResource)
RETURN r.uid AS uid ORDER BY r.uid`, map[string]any{"uid": findingUID})
	if err != nil {
		t.Fatalf("readback edges %s: %v", findingUID, err)
	}
	gotTargets := make([]string, 0, len(edgeRows))
	for _, row := range edgeRows {
		if uid, ok := row["uid"].(string); ok {
			gotTargets = append(gotTargets, uid)
		}
	}
	wantTargetsSorted := slices.Clone(wantTargetUIDs)
	slices.Sort(wantTargetsSorted)
	if !slices.Equal(gotTargets, wantTargetsSorted) {
		t.Fatalf("finding %s AFFECTS targets = %v, want %v", findingUID, gotTargets, wantTargetsSorted)
	}
}
