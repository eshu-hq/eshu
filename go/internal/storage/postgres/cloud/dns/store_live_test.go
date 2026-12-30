// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	clouddns "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func openCloudDNSProofDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_CLOUD_DNS_STORE_PROOF_DSN"))
	optIn := strings.TrimSpace(os.Getenv("ESHU_CLOUD_DNS_STORE_PROOF_DISPOSABLE"))
	if dsn != "" {
		var err error
		dsn, err = postgresproof.WithDatabase(dsn, "postgres")
		if err != nil {
			t.Fatalf("retarget clouddns proof DSN to postgres: %v", err)
		}
	}
	template := postgresproof.OpenBootstrapTemplate(t, dsn, optIn, 5*time.Minute,
		postgresproof.FlavourPublicBootstrap,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		})
	return postgresproof.OpenBootstrapTemplateClone(t, dsn, optIn, 5*time.Minute, template)
}

func mustExecDNSSQL(ctx context.Context, t *testing.T, db *sql.DB, label, stmt string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
		t.Fatalf("%s: %v", label, err)
	}
}

func seedPhaseCommittedLive(ctx context.Context, t *testing.T, db *sql.DB, scopeID, acceptanceUnitPrefix, genID string, now time.Time) {
	t.Helper()
	mustExecDNSSQL(ctx, t, db, "seed canonical_nodes_committed "+scopeID, `
INSERT INTO graph_projection_phase_state (
    scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase, committed_at, updated_at
) VALUES ($1, $2 || $1, $3, $3, 'cloud_resource_uid', 'canonical_nodes_committed', $4, $4)
ON CONFLICT (scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase) DO UPDATE SET
    committed_at = EXCLUDED.committed_at,
    updated_at = EXCLUDED.updated_at`,
		scopeID, acceptanceUnitPrefix, genID, now)
}

func seedScopeGenLive(ctx context.Context, t *testing.T, db *sql.DB, scopeID, sourceSystem, sourceKey, genID, genStatus string, activeGen string, now time.Time) {
	t.Helper()
	mustExecDNSSQL(ctx, t, db, "upsert scope "+scopeID, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'cloud_account', $2, $3, $2, $3, $4, $4, 'active', NULLIF($5, ''), '{}'::jsonb)
ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = NULLIF($5, ''), status = 'active'`,
		scopeID, sourceSystem, sourceKey, now, activeGen)
	mustExecDNSSQL(ctx, t, db, "insert gen "+genID, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
VALUES ($1, $2, 'sync', $3, $3, $3, $4, '{}'::jsonb)
ON CONFLICT (generation_id) DO UPDATE SET status = EXCLUDED.status`,
		genID, scopeID, now, genStatus)
}

func explainDNSJSON(t *testing.T, ctx context.Context, db *sql.DB, label, query string, args ...any) (map[string]any, float64) {
	t.Helper()
	var raw json.RawMessage
	if err := db.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...).Scan(&raw); err != nil {
		t.Fatalf("%s EXPLAIN failed: %v\nSQL: %s", label, err, query)
	}
	var docs []map[string]any
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("%s decode EXPLAIN JSON: %v", label, err)
	}
	plan, _ := docs[0]["Plan"].(map[string]any)
	if plan == nil {
		t.Fatalf("%s EXPLAIN JSON missing Plan", label)
	}
	execMs, _ := docs[0]["Execution Time"].(float64)
	sharedHit, _ := plan["Shared Hit Blocks"].(float64)
	sharedRead, _ := plan["Shared Read Blocks"].(float64)
	tempRead, _ := plan["Temp Read Blocks"].(float64)
	tempWrite, _ := plan["Temp Written Blocks"].(float64)
	t.Logf("PG18 EXPLAIN [%s]: exec_ms=%.3f shared_hit=%.0f shared_read=%.0f temp_read=%.0f temp_written=%.0f root_node=%v index=%v",
		label, execMs, sharedHit, sharedRead, tempRead, tempWrite, plan["Node Type"], plan["Index Name"])
	if tempRead > 0 || tempWrite > 0 {
		t.Errorf("%s spilled to temp blocks (read=%.0f written=%.0f)", label, tempRead, tempWrite)
	}
	return plan, execMs
}

func walkJSONPlan(node map[string]any, visit func(map[string]any)) {
	visit(node)
	plans, _ := node["Plans"].([]any)
	for _, p := range plans {
		if m, ok := p.(map[string]any); ok {
			walkJSONPlan(m, visit)
		}
	}
}

func assertNoRelationSeqScan(t *testing.T, label, relation string, plan map[string]any) {
	t.Helper()
	walkJSONPlan(plan, func(node map[string]any) {
		if node["Node Type"] == "Seq Scan" && node["Relation Name"] == relation {
			raw, _ := json.Marshal(plan)
			t.Errorf("%s unexpectedly Seq Scans %s: %s", label, relation, raw)
		}
	})
}

func assertPlanUsesAnyIndex(t *testing.T, label string, plan map[string]any, candidates ...string) {
	t.Helper()
	var seen []string
	found := false
	walkJSONPlan(plan, func(node map[string]any) {
		if idx, _ := node["Index Name"].(string); idx != "" {
			seen = append(seen, idx)
			if slices.Contains(candidates, idx) {
				found = true
			}
		}
	})
	if !found {
		raw, _ := json.Marshal(plan)
		t.Errorf("%s did not use any index from %v; seen indexes=%v\nplan=%s", label, candidates, seen, raw)
	}
}

func assertPlanNoNodeTypes(t *testing.T, label string, plan map[string]any, forbidden ...string) {
	t.Helper()
	walkJSONPlan(plan, func(node map[string]any) {
		nodeType, _ := node["Node Type"].(string)
		if slices.Contains(forbidden, nodeType) {
			raw, _ := json.Marshal(plan)
			t.Errorf("%s unexpectedly used forbidden node type %q: %s", label, nodeType, raw)
		}
	})
}

func assertPlanExcludesIndexes(t *testing.T, label string, plan map[string]any, forbidden ...string) {
	t.Helper()
	walkJSONPlan(plan, func(node map[string]any) {
		idx, _ := node["Index Name"].(string)
		if idx != "" && slices.Contains(forbidden, idx) {
			raw, _ := json.Marshal(plan)
			t.Errorf("%s unexpectedly scanned forbidden index %q: %s", label, idx, raw)
		}
	})
}

func assertMaxRowsRemovedByFilter(t *testing.T, label, relation string, plan map[string]any, maxRemoved int) {
	t.Helper()
	var totalRemoved float64
	walkJSONPlan(plan, func(node map[string]any) {
		if node["Relation Name"] != relation {
			return
		}
		removed, _ := node["Rows Removed by Filter"].(float64)
		loops, _ := node["Actual Loops"].(float64)
		if loops < 1 {
			loops = 1
		}
		totalRemoved += removed * loops
	})
	if totalRemoved > float64(maxRemoved) {
		raw, _ := json.Marshal(plan)
		t.Errorf("%s removed %.0f rows by filter on %s (budget <= %d): %s", label, totalRemoved, relation, maxRemoved, raw)
	}
}

func TestCloudDNSStoreLiveActiveGenRetryCascadeAndScoping(t *testing.T) {
	ctx, db := openCloudDNSProofDB(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	store := clouddns.NewStore(postgres.SQLDB{DB: db})
	reader := clouddns.NewReader(postgres.SQLDB{DB: db})

	const (
		awsScope = "aws:111122223333:us-east-1:route53"
		gcpScope = "gcp:project:proj-dns-1"
		azScope  = "azure:sub:sub-dns-1"
	)
	seedScopeGenLive(ctx, t, db, awsScope, "aws", "111122223333:us-east-1:route53", "gen-aws-old", "active", "gen-aws-old", now.Add(-time.Hour))
	seedScopeGenLive(ctx, t, db, gcpScope, "gcp", "proj-dns-1", "gen-gcp-cur", "active", "gen-gcp-cur", now)
	seedScopeGenLive(ctx, t, db, azScope, "azure", "sub-dns-1", "gen-az-cur", "active", "gen-az-cur", now)

	ttl := int64(300)
	staleRec := clouddns.Record{
		RecordUID: "dns:aws:111122223333:Z1:stale.example.com:A:", Provider: "aws",
		ScopeID: awsScope, GenerationID: "gen-aws-old", AccountID: "111122223333", Region: "us-east-1",
		HostedZoneID: "Z1", HostedZoneName: "example.com.", RecordName: "stale.example.com.",
		NormalizedRecordName: "stale.example.com", RecordType: "A", TTL: &ttl,
		Targets: []string{"1.2.3.4"}, UpdatedAt: now.Add(-time.Hour),
	}
	// Write while gen-aws-old is active, then activate gen-aws-cur so gen-aws-old becomes superseded.
	if err := store.ReplaceGenerationRecords(ctx, awsScope, "gen-aws-old", []clouddns.Record{staleRec}); err != nil {
		t.Fatalf("ReplaceGenerationRecords(old): %v", err)
	}
	seedScopeGenLive(ctx, t, db, awsScope, "aws", "111122223333:us-east-1:route53", "gen-aws-old", "superseded", "gen-aws-cur", now.Add(-time.Hour))
	seedScopeGenLive(ctx, t, db, awsScope, "aws", "111122223333:us-east-1:route53", "gen-aws-cur", "active", "gen-aws-cur", now)

	curBatch1 := make([]clouddns.Record, 0, 5)
	for i, sub := range []string{"a", "b", "c", "d", "dropme"} {
		repo := ""
		if i == 0 {
			repo = "repo-alpha"
		}
		curBatch1 = append(curBatch1, clouddns.Record{
			RecordUID: fmt.Sprintf("dns:aws:111122223333:Z1:%s.example.com:A:", sub), Provider: "aws",
			ScopeID: awsScope, GenerationID: "gen-aws-cur", AccountID: "111122223333", Region: "us-east-1",
			HostedZoneID: "Z1", HostedZoneName: "example.com.", RecordName: sub + ".example.com.",
			NormalizedRecordName: sub + ".example.com", RecordType: "A", TTL: &ttl,
			Targets: []string{"alb-1.us-east-1.elb.amazonaws.com"}, AliasTargetDNSName: "dualstack.alb-1.us-east-1.elb.amazonaws.com.",
			TargetCloudResourceUID: "aws:111122223333:us-east-1:aws_elbv2_load_balancer:alb-1",
			ZoneCloudResourceUID:   "aws:111122223333:global:aws_route53_hosted_zone:Z1",
			OwningRepoID:           repo, UpdatedAt: now,
		})
	}
	if err := store.ReplaceGenerationRecords(ctx, awsScope, "gen-aws-cur", curBatch1); err != nil {
		t.Fatalf("ReplaceGenerationRecords(cur v1): %v", err)
	}
	// Writing the active generation prunes superseded generations (#13544),
	// and a late retry of the superseded generation must not resurrect stale rows.
	if err := store.ReplaceGenerationRecords(ctx, awsScope, "gen-aws-old", []clouddns.Record{staleRec}); err != nil {
		t.Fatalf("ReplaceGenerationRecords(late superseded retry): %v", err)
	}
	var staleRows int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM dns_records_current WHERE scope_id = $1 AND generation_id = 'gen-aws-old'`, awsScope).Scan(&staleRows); err != nil {
		t.Fatalf("count superseded aws dns rows: %v", err)
	}
	if staleRows != 0 {
		t.Fatalf("superseded gen-aws-old rows in dns_records_current = %d, want 0", staleRows)
	}
	// Retry without dropme converges idempotently.
	if err := store.ReplaceGenerationRecords(ctx, awsScope, "gen-aws-cur", curBatch1[:4]); err != nil {
		t.Fatalf("ReplaceGenerationRecords(cur retry): %v", err)
	}
	// Retry identical batch succeeds cleanly.
	if err := store.ReplaceGenerationRecords(ctx, awsScope, "gen-aws-cur", curBatch1[:4]); err != nil {
		t.Fatalf("ReplaceGenerationRecords(cur idempotent retry): %v", err)
	}

	gcpRec := clouddns.Record{
		RecordUID: "dns:gcp:proj-dns-1:mz1:fp-rec:A:", Provider: "gcp", ScopeID: gcpScope, GenerationID: "gen-gcp-cur",
		AccountID: "proj-dns-1", Region: "global", HostedZoneID: "mz1", HostedZoneName: "gcp.example.",
		RecordName: "hmac-a", NormalizedRecordName: "hmac-a", RecordType: "A",
		Targets: []string{"hmac-t1"}, ZoneCloudResourceUID: "gcp:proj-dns-1:global:dns.googleapis.com/ManagedZone:mz1",
		IsFingerprinted: true, UpdatedAt: now,
	}
	azRec := clouddns.Record{
		RecordUID: "dns:azure:sub-dns-1:az1:fp-rec:AAAA:", Provider: "azure", ScopeID: azScope, GenerationID: "gen-az-cur",
		AccountID: "sub-dns-1", Region: "global", HostedZoneID: "az1", HostedZoneName: "az.example.",
		RecordName: "hmac-z", NormalizedRecordName: "hmac-z", RecordType: "AAAA",
		Targets: []string{"hmac-t2"}, ZoneCloudResourceUID: "azure:sub-dns-1:global:microsoft.network/dnszones:az1",
		IsFingerprinted: true, OwningRepoID: "repo-beta", UpdatedAt: now,
	}
	if err := store.ReplaceGenerationRecords(ctx, gcpScope, "gen-gcp-cur", []clouddns.Record{gcpRec}); err != nil {
		t.Fatalf("ReplaceGenerationRecords(gcp): %v", err)
	}
	if err := store.ReplaceGenerationRecords(ctx, azScope, "gen-az-cur", []clouddns.Record{azRec}); err != nil {
		t.Fatalf("ReplaceGenerationRecords(az): %v", err)
	}

	// Empty scoped grant returns empty with zero leaks.
	emptyPage, err := reader.ReadDNSRecords(ctx, clouddns.Filter{AllScopes: false})
	if err != nil || len(emptyPage.Records) != 0 {
		t.Fatalf("empty grant ReadDNSRecords = (%d, %v), want 0", len(emptyPage.Records), err)
	}

	// Scope + Repo grant isolation: repo-beta owns Azure record; aws scope NOT granted.
	betaPage, err := reader.ReadDNSRecords(ctx, clouddns.Filter{AllScopes: false, AllowedRepoIDs: []string{"repo-beta"}})
	if err != nil || len(betaPage.Records) != 1 || betaPage.Records[0].RecordUID != azRec.RecordUID {
		t.Fatalf("repo-beta ReadDNSRecords = (%+v, %v), want only azure rec", betaPage.Records, err)
	}

	// Deterministic keyset walk across all 6 active rows (superseded + dropme excluded).
	var walked []string
	cursor := ""
	for {
		p, pErr := reader.ReadDNSRecords(ctx, clouddns.Filter{AllScopes: true, Limit: 2, Cursor: cursor})
		if pErr != nil {
			t.Fatalf("keyset walk: %v", pErr)
		}
		for _, r := range p.Records {
			walked = append(walked, r.RecordUID)
		}
		if !p.Truncated {
			break
		}
		cursor = p.NextCursor
	}
	if len(walked) != 6 {
		t.Fatalf("walked %d active rows, want 6: %v", len(walked), walked)
	}
	for _, uid := range walked {
		if strings.Contains(uid, "stale") || strings.Contains(uid, "dropme") {
			t.Fatalf("unexpected retracted/superseded UID %q in active read", uid)
		}
	}

	// Active sibling resource loading excludes uncommitted and superseded generations (P1-1 split-brain guard).
	sibScope := "aws:111122223333:us-west-2:s3"
	seedScopeGenLive(ctx, t, db, sibScope, "aws", "111122223333:us-west-2:s3", "gen-s3-old", "superseded", "gen-s3-cur", now.Add(-time.Hour))
	seedScopeGenLive(ctx, t, db, sibScope, "aws", "111122223333:us-west-2:s3", "gen-s3-cur", "active", "gen-s3-cur", now)
	mustExecDNSSQL(ctx, t, db, "insert s3 superseded", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, 'gen-s3-old', 'aws_resource', fact_domain_family('aws_resource'), 's3-old', 'aws', 's3-old', $3, $3, '{"account_id":"111122223333","resource_type":"aws_s3_bucket","resource_id":"old-bkt"}'::jsonb)`,
		"fact-s3-old", sibScope, now.Add(-time.Hour))
	mustExecDNSSQL(ctx, t, db, "insert s3 active", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, 'gen-s3-cur', 'aws_resource', fact_domain_family('aws_resource'), 's3-cur', 'aws', 's3-cur', $3, $3, '{"account_id":"111122223333","resource_type":"aws_s3_bucket","resource_id":"cur-bkt"}'::jsonb)`,
		"fact-s3-cur", sibScope, now)

	uncommittedSiblings, err := store.ListAccountSiblingScopes(ctx, "aws", "111122223333", awsScope)
	if err != nil {
		t.Fatalf("ListAccountSiblingScopes(uncommitted): %v", err)
	}
	if len(uncommittedSiblings) != 1 || uncommittedSiblings[0].ScopeID != sibScope || !uncommittedSiblings[0].GenerationActive || uncommittedSiblings[0].NodesCommitted {
		t.Fatalf("ListAccountSiblingScopes(uncommitted) = %+v, want [%s active uncommitted]", uncommittedSiblings, sibScope)
	}
	beforeCommit, err := store.LoadActiveAccountResources(ctx, "aws", "111122223333")
	if err != nil {
		t.Fatalf("LoadActiveAccountResources(uncommitted): %v", err)
	}
	if len(beforeCommit) != 0 {
		t.Fatalf("LoadActiveAccountResources(uncommitted) = %+v, want 0 rows before canonical_nodes_committed", beforeCommit)
	}

	seedPhaseCommittedLive(ctx, t, db, sibScope, "aws_resource_materialization:", "gen-s3-cur", now)
	committedSiblings, err := store.ListAccountSiblingScopes(ctx, "aws", "111122223333", awsScope)
	if err != nil {
		t.Fatalf("ListAccountSiblingScopes(committed): %v", err)
	}
	if len(committedSiblings) != 1 || !committedSiblings[0].NodesCommitted {
		t.Fatalf("ListAccountSiblingScopes(committed) = %+v, want NodesCommitted=true", committedSiblings)
	}
	loaded, err := store.LoadActiveAccountResources(ctx, "aws", "111122223333")
	if err != nil {
		t.Fatalf("LoadActiveAccountResources: %v", err)
	}
	if len(loaded) != 1 || loaded[0].FactID != "fact-s3-cur" {
		t.Fatalf("LoadActiveAccountResources = %+v, want only fact-s3-cur", loaded)
	}

	// Case normalization (P2-3): mixed-case AWS CNAME target normalizes cleanly on write & filter,
	// and mixed-case Azure subscription_id joins case-insensitively across scopes.
	cnameScope := "aws:111122223333:us-east-1:route53-cname"
	seedScopeGenLive(ctx, t, db, cnameScope, "aws", "111122223333:us-east-1:route53-cname", "gen-cname-1", "active", "gen-cname-1", now)
	if err := store.ReplaceGenerationRecords(ctx, cnameScope, "gen-cname-1", []clouddns.Record{{
		RecordUID:            "dns:aws:111122223333:Z1:cname-mixed:CNAME:",
		Provider:             "aws",
		AccountID:            "111122223333",
		Region:               "us-east-1",
		HostedZoneID:         "Z1",
		HostedZoneName:       "example.com.",
		RecordName:           "Edge.Example.COM.",
		RecordType:           "CNAME",
		Targets:              []string{"DualStack.MixedALB.us-east-1.elb.amazonaws.com."},
		ZoneCloudResourceUID: "aws:111122223333:global:aws_route53_hosted_zone:Z1",
		UpdatedAt:            now,
	}}); err != nil {
		t.Fatalf("ReplaceGenerationRecords(mixed cname): %v", err)
	}
	cnamePage, err := reader.ReadDNSRecords(ctx, clouddns.Filter{
		AllScopes: true, Provider: "aws", Target: "dualstack.mixedalb.us-east-1.elb.amazonaws.com", Limit: 10,
	})
	if err != nil || len(cnamePage.Records) != 1 || cnamePage.Records[0].Targets[0] != "dualstack.mixedalb.us-east-1.elb.amazonaws.com" {
		t.Fatalf("mixed CNAME ReadDNSRecords = (%+v, %v), want normalized match", cnamePage.Records, err)
	}

	azCaseScope := "azure:sub:mixed-live"
	seedScopeGenLive(ctx, t, db, azCaseScope, "azure", "Sub-Mixed-Live", "gen-az-case", "active", "gen-az-case", now)
	seedPhaseCommittedLive(ctx, t, db, azCaseScope, "azure_resource_materialization:", "gen-az-case", now)
	mustExecDNSSQL(ctx, t, db, "insert mixed azure zone", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ('fact-az-case', $1, 'gen-az-case', 'azure_cloud_resource', fact_domain_family('azure_cloud_resource'), 'az-case', 'azure', 'az-case', $2, $2, '{"subscription_id":"1111-Mixed-Live-Sub","resource_type":"Microsoft.Network/dnsZones","arm_resource_id":"/subscriptions/1111-Mixed-Live-Sub/resourceGroups/RG/providers/Microsoft.Network/dnsZones/mixed.az"}'::jsonb)`,
		azCaseScope, now)
	azLoaded, err := store.LoadActiveAccountResources(ctx, "azure", "1111-mixed-live-sub")
	if err != nil || len(azLoaded) != 1 || azLoaded[0].FactID != "fact-az-case" {
		t.Fatalf("azure mixed-case LoadActiveAccountResources = (%+v, %v), want fact-az-case", azLoaded, err)
	}
	if err := store.ReplaceGenerationRecords(ctx, azCaseScope, "gen-az-case", []clouddns.Record{{
		RecordUID:            "dns:azure:1111-mixed-live-sub:az-case:fp:A:",
		Provider:             "azure",
		AccountID:            "1111-Mixed-Live-Sub",
		Region:               "global",
		HostedZoneID:         "/subscriptions/1111-mixed-live-sub/zones/mixed.az",
		RecordName:           "Fp:Az:Live",
		NormalizedRecordName: "Fp:Az:Live",
		RecordType:           "A",
		Targets:              []string{"Fp:Az:TargetExact"},
		IsFingerprinted:      true,
		ZoneCloudResourceUID: "az:zone:case",
		UpdatedAt:            now,
	}}); err != nil {
		t.Fatalf("ReplaceGenerationRecords(az mixed): %v", err)
	}
	azCasePage, err := reader.ReadDNSRecords(ctx, clouddns.Filter{AllScopes: true, Provider: "azure", AccountID: "1111-MIXED-LIVE-SUB", Limit: 10})
	if err != nil || len(azCasePage.Records) != 1 || azCasePage.Records[0].AccountID != "1111-mixed-live-sub" {
		t.Fatalf("azure mixed-case ReadDNSRecords = (%+v, %v), want lowercased match", azCasePage.Records, err)
	}

	// ON DELETE CASCADE on ingestion_scopes removes dns_records_current rows.
	mustExecDNSSQL(ctx, t, db, "delete az scope", `DELETE FROM ingestion_scopes WHERE scope_id = $1`, azScope)
	var rem int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM dns_records_current WHERE scope_id = $1`, azScope).Scan(&rem); err != nil {
		t.Fatalf("count az rows after cascade: %v", err)
	}
	if rem != 0 {
		t.Fatalf("remaining azure rows after ON DELETE CASCADE = %d, want 0", rem)
	}
}

func TestCloudDNSStoreLiveScaledExplainAndLatency(t *testing.T) {
	ctx, db := openCloudDNSProofDB(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	store := clouddns.NewStore(postgres.SQLDB{DB: db})
	reader := clouddns.NewReader(postgres.SQLDB{DB: db})

	const scopeCount = 24
	const perScope = 100
	for sIdx := 0; sIdx < scopeCount; sIdx++ {
		acct := fmt.Sprintf("11112222%04d", sIdx)
		scopeID := fmt.Sprintf("aws:%s:us-east-1:route53", acct)
		seedScopeGenLive(ctx, t, db, scopeID, "aws", acct+":us-east-1:route53", "gen-old-"+acct, "superseded", "gen-cur-"+acct, now.Add(-time.Hour))
		seedScopeGenLive(ctx, t, db, scopeID, "aws", acct+":us-east-1:route53", "gen-cur-"+acct, "active", "gen-cur-"+acct, now)
		seedPhaseCommittedLive(ctx, t, db, scopeID, "aws_resource_materialization:", "gen-cur-"+acct, now)

		batch := make([]clouddns.Record, 0, perScope)
		for rIdx := 0; rIdx < perScope; rIdx++ {
			zone := fmt.Sprintf("Z%04d%02d", sIdx, rIdx%5)
			recName := fmt.Sprintf("svc-%03d.acct-%02d.example.com.", rIdx, sIdx)
			batch = append(batch, clouddns.Record{
				RecordUID:              fmt.Sprintf("dns:aws:%s:%s:%s:A:", acct, zone, recName),
				Provider:               "aws",
				ScopeID:                scopeID,
				GenerationID:           "gen-cur-" + acct,
				AccountID:              acct,
				Region:                 "us-east-1",
				HostedZoneID:           zone,
				HostedZoneName:         fmt.Sprintf("acct-%02d.example.com.", sIdx),
				RecordName:             recName,
				NormalizedRecordName:   strings.TrimSuffix(recName, "."),
				RecordType:             "A",
				Targets:                []string{fmt.Sprintf("alb-%03d.us-east-1.elb.amazonaws.com", rIdx)},
				AliasTargetDNSName:     fmt.Sprintf("alb-%03d.us-east-1.elb.amazonaws.com.", rIdx),
				TargetCloudResourceUID: fmt.Sprintf("aws:%s:us-east-1:aws_elbv2_load_balancer:alb-%03d", acct, rIdx),
				ZoneCloudResourceUID:   fmt.Sprintf("aws:%s:global:aws_route53_hosted_zone:%s", acct, zone),
				OwningRepoID:           fmt.Sprintf("repo-%02d", sIdx),
				UpdatedAt:              now,
			})
		}
		if err := store.ReplaceGenerationRecords(ctx, scopeID, "gen-cur-"+acct, batch); err != nil {
			t.Fatalf("seed scaled scope %s: %v", scopeID, err)
		}
		for fIdx := 0; fIdx < 20; fIdx++ {
			mustExecDNSSQL(ctx, t, db, "seed scaled fact_records", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'aws_resource', fact_domain_family('aws_resource'), $4, 'aws', $4, $5, $5, jsonb_build_object('account_id', $6::text, 'resource_type', 'aws_elbv2_load_balancer', 'resource_id', $7::text))`,
				fmt.Sprintf("f-%s-%02d", acct, fIdx), scopeID, "gen-cur-"+acct, fmt.Sprintf("sk-%s-%02d", acct, fIdx), now, acct, fmt.Sprintf("alb-%02d", fIdx))
		}
	}
	mustExecDNSSQL(ctx, t, db, "analyze clouddns tables", `ANALYZE dns_records_current, ingestion_scopes, scope_generations, fact_records, graph_projection_phase_state`)

	// Verify redundant PK-prefix index was removed (P2-1).
	var redundantIdx sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT to_regclass('dns_records_current_scope_generation_idx')::text`).Scan(&redundantIdx); err != nil {
		t.Fatalf("check dropped index: %v", err)
	}
	if redundantIdx.Valid {
		t.Fatalf("redundant index dns_records_current_scope_generation_idx still exists: %s", redundantIdx.String)
	}
	var providerKeysetIdx sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT to_regclass(format('%I.dns_records_current_provider_keyset_idx', current_schema()))::text`).Scan(&providerKeysetIdx); err != nil {
		t.Fatalf("check provider keyset index: %v", err)
	}
	if !providerKeysetIdx.Valid {
		t.Fatal("missing migration 005 index dns_records_current_provider_keyset_idx")
	}

	logExplainText := func(label, query string, args ...any) {
		t.Helper()
		rows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
		if err != nil {
			t.Fatalf("%s text EXPLAIN: %v", label, err)
		}
		defer rows.Close()
		var lines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("%s text EXPLAIN scan: %v", label, err)
			}
			lines = append(lines, line)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("%s text EXPLAIN rows: %v", label, err)
		}
		t.Logf("=== EXPLAIN (ANALYZE, BUFFERS) [%s] ===\n%s", label, strings.Join(lines, "\n"))
	}

	q1, a1, err := clouddns.BuildReadDNSRecordsSQLForTest(clouddns.Filter{
		AllScopes: true, Provider: "aws", AccountID: "111122220005", RecordType: "A", RecordName: "svc-010.acct-05.example.com.", Limit: 25,
	}, nil)
	if err != nil {
		t.Fatalf("build fProviderAcct: %v", err)
	}
	p1, _ := explainDNSJSON(t, ctx, db, "provider+account+type+name", q1, a1...)
	logExplainText("provider+account+type+name", q1, a1...)
	assertNoRelationSeqScan(t, "provider+account+type+name", "dns_records_current", p1)
	assertPlanUsesAnyIndex(t, "provider+account+type+name", p1,
		"dns_records_current_provider_account_type_name_idx", "dns_records_current_record_name_idx", "dns_records_current_keyset_idx")

	q2, a2, err := clouddns.BuildReadDNSRecordsSQLForTest(clouddns.Filter{AllScopes: true, HostedZoneID: "Z000501", Limit: 25}, nil)
	if err != nil {
		t.Fatalf("build fZone: %v", err)
	}
	p2, _ := explainDNSJSON(t, ctx, db, "hosted_zone_id", q2, a2...)
	logExplainText("hosted_zone_id", q2, a2...)
	assertNoRelationSeqScan(t, "hosted_zone_id", "dns_records_current", p2)
	assertPlanUsesAnyIndex(t, "hosted_zone_id", p2, "dns_records_current_hosted_zone_id_idx")

	q3, a3, err := clouddns.BuildReadDNSRecordsSQLForTest(clouddns.Filter{AllScopes: true, Target: "alb-010.us-east-1.elb.amazonaws.com", Limit: 25}, nil)
	if err != nil {
		t.Fatalf("build fTarget: %v", err)
	}
	p3, _ := explainDNSJSON(t, ctx, db, "target_filter", q3, a3...)
	logExplainText("target_filter", q3, a3...)
	assertNoRelationSeqScan(t, "target_filter", "dns_records_current", p3)
	assertPlanUsesAnyIndex(t, "target_filter", p3,
		"dns_records_current_targets_gin_idx", "dns_records_current_alias_target_dns_name_idx", "dns_records_current_target_cloud_uid_idx")

	q4, a4, err := clouddns.BuildReadDNSRecordsSQLForTest(clouddns.Filter{AllScopes: true, Limit: 50}, &clouddns.Cursor{
		NormalizedRecordName: "svc-010.acct-05.example.com", RecordType: "A", HostedZoneID: "Z000500", RecordUID: "dns:x",
	})
	if err != nil {
		t.Fatalf("build fKeyset: %v", err)
	}
	p4, _ := explainDNSJSON(t, ctx, db, "keyset_page", q4, a4...)
	logExplainText("keyset_page", q4, a4...)
	assertPlanUsesAnyIndex(t, "keyset_page", p4, "dns_records_current_keyset_idx", "dns_records_current_pkey")

	// Scoped caller EXPLAIN + warm latency (1 of 24 scopes, 100 of 2,400 rows,
	// page size 25): both first page and keyset cursor page must stay anchored
	// on dns_records_current_scope_keyset_idx without BitmapAnd or in-memory Sort.
	const singleSmallScope = "aws:111122220005:us-east-1:route53"
	scopedFilter := clouddns.Filter{
		AllScopes:       false,
		AllowedScopeIDs: []string{singleSmallScope},
		Limit:           25,
	}
	scopedPage1, err := reader.ReadDNSRecords(ctx, scopedFilter)
	if err != nil || len(scopedPage1.Records) != 25 || !scopedPage1.Truncated || scopedPage1.NextCursor == "" {
		t.Fatalf("scoped first page ReadDNSRecords = (len=%d truncated=%v cursor=%q err=%v), want 25 truncated with cursor",
			len(scopedPage1.Records), scopedPage1.Truncated, scopedPage1.NextCursor, err)
	}
	scopedCursor, err := clouddns.DecodeCursor(scopedPage1.NextCursor)
	if err != nil {
		t.Fatalf("decode scoped cursor: %v", err)
	}

	qScoped1, aScoped1, err := clouddns.BuildReadDNSRecordsSQLForTest(scopedFilter, nil)
	if err != nil {
		t.Fatalf("build scopedFirstPage: %v", err)
	}
	pScoped1, _ := explainDNSJSON(t, ctx, db, "scoped_first_page", qScoped1, aScoped1...)
	logExplainText("scoped_first_page", qScoped1, aScoped1...)
	assertNoRelationSeqScan(t, "scoped_first_page", "dns_records_current", pScoped1)
	assertPlanUsesAnyIndex(t, "scoped_first_page", pScoped1, "dns_records_current_scope_keyset_idx")
	assertPlanNoNodeTypes(t, "scoped_first_page", pScoped1, "BitmapAnd", "Sort")
	assertPlanExcludesIndexes(t, "scoped_first_page", pScoped1, "dns_records_current_keyset_idx")
	assertMaxRowsRemovedByFilter(t, "scoped_first_page", "dns_records_current", pScoped1, perScope)

	qScoped2, aScoped2, err := clouddns.BuildReadDNSRecordsSQLForTest(scopedFilter, &scopedCursor)
	if err != nil {
		t.Fatalf("build scopedCursorPage: %v", err)
	}
	pScoped2, _ := explainDNSJSON(t, ctx, db, "scoped_cursor_page", qScoped2, aScoped2...)
	logExplainText("scoped_cursor_page", qScoped2, aScoped2...)
	assertNoRelationSeqScan(t, "scoped_cursor_page", "dns_records_current", pScoped2)
	assertPlanUsesAnyIndex(t, "scoped_cursor_page", pScoped2, "dns_records_current_scope_keyset_idx")
	assertPlanNoNodeTypes(t, "scoped_cursor_page", pScoped2, "BitmapAnd", "Sort")
	assertPlanExcludesIndexes(t, "scoped_cursor_page", pScoped2, "dns_records_current_keyset_idx")
	assertMaxRowsRemovedByFilter(t, "scoped_cursor_page", "dns_records_current", pScoped2, perScope)

	pSib, _ := explainDNSJSON(t, ctx, db, "loadActiveAWSAccountResources", clouddns.LoadActiveAWSAccountResourcesSQLForTest, "111122220005", array.StringArray(clouddns.AWSRelevantResourceTypesForTest))
	logExplainText("loadActiveAWSAccountResources", clouddns.LoadActiveAWSAccountResourcesSQLForTest, "111122220005", array.StringArray(clouddns.AWSRelevantResourceTypesForTest))
	assertNoRelationSeqScan(t, "loadActiveAWSAccountResources", "fact_records", pSib)
	assertNoRelationSeqScan(t, "loadActiveAWSAccountResources", "fact_records_cloud_infra", pSib)
	assertPlanUsesAnyIndex(
		t, "loadActiveAWSAccountResources", pSib,
		"fact_records_scope_generation_idx",
		"fact_records_cloud_infra_scope_id_generation_id_fact_kind_o_idx",
		"fact_records_scope_id_generation_id_fact_k_idx",
		"fact_records_collector_status_active_idx",
		"fact_records_cloud_infra_scope_id_generation_id_source_syst_idx",
	)

	// Warm latency check across 25 reads.
	durations := make([]time.Duration, 0, 25)
	for i := 0; i < 25; i++ {
		start := time.Now()
		res, rErr := reader.ReadDNSRecords(ctx, clouddns.Filter{AllScopes: true, HostedZoneID: "Z000501", Limit: 25})
		if rErr != nil || len(res.Records) != 20 {
			t.Fatalf("warm read %d: len=%d err=%v", i, len(res.Records), rErr)
		}
		durations = append(durations, time.Since(start))
	}
	slices.Sort(durations)
	p95 := durations[len(durations)*95/100]
	t.Logf("WARM LATENCY ReadDNSRecords (2,400 rows / 24 scopes): p50=%s p95=%s", durations[len(durations)/2], p95)
	if p95 >= 500*time.Millisecond {
		t.Errorf("ReadDNSRecords warm p95=%s exceeded 500ms budget", p95)
	}

	scopedFirstDurations := make([]time.Duration, 0, 25)
	for i := 0; i < 25; i++ {
		start := time.Now()
		res, rErr := reader.ReadDNSRecords(ctx, scopedFilter)
		if rErr != nil || len(res.Records) != 25 || !res.Truncated {
			t.Fatalf("warm scoped first page read %d: len=%d truncated=%v err=%v", i, len(res.Records), res.Truncated, rErr)
		}
		scopedFirstDurations = append(scopedFirstDurations, time.Since(start))
	}
	slices.Sort(scopedFirstDurations)
	scopedFirstP95 := scopedFirstDurations[len(scopedFirstDurations)*95/100]
	t.Logf("WARM LATENCY ReadDNSRecords scoped first page (1/24 scopes, 100/2,400 rows): p50=%s p95=%s",
		scopedFirstDurations[len(scopedFirstDurations)/2], scopedFirstP95)
	if scopedFirstP95 >= 500*time.Millisecond {
		t.Errorf("ReadDNSRecords scoped first page warm p95=%s exceeded 500ms budget", scopedFirstP95)
	}

	scopedCursorFilter := scopedFilter
	scopedCursorFilter.Cursor = scopedPage1.NextCursor
	scopedCursorDurations := make([]time.Duration, 0, 25)
	for i := 0; i < 25; i++ {
		start := time.Now()
		res, rErr := reader.ReadDNSRecords(ctx, scopedCursorFilter)
		if rErr != nil || len(res.Records) != 25 || !res.Truncated {
			t.Fatalf("warm scoped cursor page read %d: len=%d truncated=%v err=%v", i, len(res.Records), res.Truncated, rErr)
		}
		scopedCursorDurations = append(scopedCursorDurations, time.Since(start))
	}
	slices.Sort(scopedCursorDurations)
	scopedCursorP95 := scopedCursorDurations[len(scopedCursorDurations)*95/100]
	t.Logf("WARM LATENCY ReadDNSRecords scoped cursor page (1/24 scopes, 100/2,400 rows): p50=%s p95=%s",
		scopedCursorDurations[len(scopedCursorDurations)/2], scopedCursorP95)
	if scopedCursorP95 >= 500*time.Millisecond {
		t.Errorf("ReadDNSRecords scoped cursor page warm p95=%s exceeded 500ms budget", scopedCursorP95)
	}
}

func TestCloudDNSStoreLiveConcurrentSameGenerationReplay(t *testing.T) {
	ctx, db := openCloudDNSProofDB(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	db.SetMaxOpenConns(16)
	store := clouddns.NewStore(postgres.SQLDB{DB: db})
	reader := clouddns.NewReader(postgres.SQLDB{DB: db})

	const (
		scopeID   = "aws:555566667777:us-east-1:route53"
		genID     = "gen-concurrent-1"
		accountID = "555566667777"
		workers   = 8
		rounds    = 8
	)
	seedScopeGenLive(ctx, t, db, scopeID, "aws", accountID+":us-east-1:route53", genID, "active", genID, now)

	makeBatch := func(tag string, count int) []clouddns.Record {
		out := make([]clouddns.Record, 0, count)
		ttl := int64(120)
		for i := 0; i < count; i++ {
			name := fmt.Sprintf("rec-%02d-%s.concurrent.example.com.", i, tag)
			out = append(out, clouddns.Record{
				RecordUID:              fmt.Sprintf("dns:aws:%s:ZCONC:%s:CNAME:", accountID, strings.TrimSuffix(name, ".")),
				Provider:               "aws",
				AccountID:              accountID,
				Region:                 "us-east-1",
				HostedZoneID:           "ZCONC",
				HostedZoneName:         "concurrent.example.com.",
				RecordName:             name,
				RecordType:             "CNAME",
				TTL:                    &ttl,
				Targets:                []string{fmt.Sprintf("DualStack.ALB-%02d.us-east-1.elb.amazonaws.com.", i)},
				TargetCloudResourceUID: fmt.Sprintf("aws:%s:us-east-1:aws_elbv2_load_balancer:alb-%02d", accountID, i),
				ZoneCloudResourceUID:   fmt.Sprintf("aws:%s:aws-global:aws_route53_hosted_zone:ZCONC", accountID),
				UpdatedAt:              now,
			})
		}
		return out
	}

	// Barrier-synchronized contention race: 8 writers calling ReplaceGenerationRecords on
	// the SAME (scope_id, generation_id) across rounds while concurrent readers query the
	// active generation, asserting zero deadlocks/errors and clean convergence.
	for r := 0; r < rounds; r++ {
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make(chan error, workers+4)
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(worker int) {
				defer wg.Done()
				<-start
				batch := makeBatch(fmt.Sprintf("w%d", worker), 6)
				if err := store.ReplaceGenerationRecords(ctx, scopeID, genID, batch); err != nil {
					errs <- fmt.Errorf("round %d worker %d ReplaceGenerationRecords: %w", r, worker, err)
				}
			}(w)
		}
		for rd := 0; rd < 4; rd++ {
			wg.Add(1)
			go func(readerID int) {
				defer wg.Done()
				<-start
				if _, err := reader.ReadDNSRecords(ctx, clouddns.Filter{AllScopes: true, AccountID: accountID, Limit: 50}); err != nil {
					errs <- fmt.Errorf("round %d reader %d ReadDNSRecords: %w", r, readerID, err)
				}
			}(rd)
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatal(err)
		}
	}

	// Converge all 8 concurrent workers simultaneously onto the canonical final batch and verify exact row set.
	finalBatch := makeBatch("final", 5)
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			<-start
			if err := store.ReplaceGenerationRecords(ctx, scopeID, genID, finalBatch); err != nil {
				errs <- fmt.Errorf("final converge worker %d: %w", worker, err)
			}
		}(w)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	page, err := reader.ReadDNSRecords(ctx, clouddns.Filter{AllScopes: true, AccountID: accountID, Limit: 50})
	if err != nil {
		t.Fatalf("final ReadDNSRecords: %v", err)
	}
	if len(page.Records) != len(finalBatch) {
		t.Fatalf("converged record count = %d, want %d: %+v", len(page.Records), len(finalBatch), page.Records)
	}
	for i, got := range page.Records {
		wantUID := finalBatch[i].RecordUID
		if got.RecordUID != wantUID {
			t.Fatalf("converged record[%d].RecordUID = %q, want %q", i, got.RecordUID, wantUID)
		}
		wantTarget := fmt.Sprintf("dualstack.alb-%02d.us-east-1.elb.amazonaws.com", i)
		if len(got.Targets) != 1 || got.Targets[0] != wantTarget {
			t.Fatalf("converged record[%d].Targets = %v, want [%q]", i, got.Targets, wantTarget)
		}
	}
}
