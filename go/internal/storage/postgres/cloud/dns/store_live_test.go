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
	seedScopeGenLive(ctx, t, db, awsScope, "aws", "111122223333:us-east-1:route53", "gen-aws-old", "superseded", "gen-aws-cur", now.Add(-time.Hour))
	seedScopeGenLive(ctx, t, db, awsScope, "aws", "111122223333:us-east-1:route53", "gen-aws-cur", "active", "gen-aws-cur", now)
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
	if err := store.ReplaceGenerationRecords(ctx, awsScope, "gen-aws-old", []clouddns.Record{staleRec}); err != nil {
		t.Fatalf("ReplaceGenerationRecords(old): %v", err)
	}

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

	// Active sibling resource loading excludes superseded generations.
	sibScope := "aws:111122223333:us-west-2:s3"
	seedScopeGenLive(ctx, t, db, sibScope, "aws", "111122223333:us-west-2:s3", "gen-s3-old", "superseded", "gen-s3-cur", now.Add(-time.Hour))
	seedScopeGenLive(ctx, t, db, sibScope, "aws", "111122223333:us-west-2:s3", "gen-s3-cur", "active", "gen-s3-cur", now)
	mustExecDNSSQL(ctx, t, db, "insert s3 superseded", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, 'gen-s3-old', 'aws_resource', 's3-old', 'aws', 's3-old', $3, $3, '{"account_id":"111122223333","resource_type":"aws_s3_bucket","resource_id":"old-bkt"}'::jsonb)`,
		"fact-s3-old", sibScope, now.Add(-time.Hour))
	mustExecDNSSQL(ctx, t, db, "insert s3 active", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, 'gen-s3-cur', 'aws_resource', 's3-cur', 'aws', 's3-cur', $3, $3, '{"account_id":"111122223333","resource_type":"aws_s3_bucket","resource_id":"cur-bkt"}'::jsonb)`,
		"fact-s3-cur", sibScope, now)

	loaded, err := store.LoadActiveAccountResources(ctx, "aws", "111122223333")
	if err != nil {
		t.Fatalf("LoadActiveAccountResources: %v", err)
	}
	if len(loaded) != 1 || loaded[0].FactID != "fact-s3-cur" {
		t.Fatalf("LoadActiveAccountResources = %+v, want only fact-s3-cur", loaded)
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
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'aws_resource', $4, 'aws', $4, $5, $5, jsonb_build_object('account_id', $6::text, 'resource_type', 'aws_elbv2_load_balancer', 'resource_id', $7::text))`,
				fmt.Sprintf("f-%s-%02d", acct, fIdx), scopeID, "gen-cur-"+acct, fmt.Sprintf("sk-%s-%02d", acct, fIdx), now, acct, fmt.Sprintf("alb-%02d", fIdx))
		}
	}
	mustExecDNSSQL(ctx, t, db, "analyze clouddns tables", `ANALYZE dns_records_current, ingestion_scopes, scope_generations, fact_records`)

	q1, a1, err := clouddns.BuildReadDNSRecordsSQLForTest(clouddns.Filter{
		AllScopes: true, Provider: "aws", AccountID: "111122220005", RecordType: "A", RecordName: "svc-010.acct-05.example.com.", Limit: 25,
	}, nil)
	if err != nil {
		t.Fatalf("build fProviderAcct: %v", err)
	}
	p1, _ := explainDNSJSON(t, ctx, db, "provider+account+type+name", q1, a1...)
	assertNoRelationSeqScan(t, "provider+account+type+name", "dns_records_current", p1)
	assertPlanUsesAnyIndex(t, "provider+account+type+name", p1,
		"dns_records_current_provider_account_type_name_idx", "dns_records_current_record_name_idx", "dns_records_current_keyset_idx")

	q2, a2, err := clouddns.BuildReadDNSRecordsSQLForTest(clouddns.Filter{AllScopes: true, HostedZoneID: "Z000501", Limit: 25}, nil)
	if err != nil {
		t.Fatalf("build fZone: %v", err)
	}
	p2, _ := explainDNSJSON(t, ctx, db, "hosted_zone_id", q2, a2...)
	assertNoRelationSeqScan(t, "hosted_zone_id", "dns_records_current", p2)
	assertPlanUsesAnyIndex(t, "hosted_zone_id", p2, "dns_records_current_hosted_zone_id_idx")

	q3, a3, err := clouddns.BuildReadDNSRecordsSQLForTest(clouddns.Filter{AllScopes: true, Target: "alb-010.us-east-1.elb.amazonaws.com", Limit: 25}, nil)
	if err != nil {
		t.Fatalf("build fTarget: %v", err)
	}
	p3, _ := explainDNSJSON(t, ctx, db, "target_filter", q3, a3...)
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
	assertPlanUsesAnyIndex(t, "keyset_page", p4, "dns_records_current_keyset_idx", "dns_records_current_pkey")

	pSib, _ := explainDNSJSON(t, ctx, db, "loadActiveAWSAccountResources", clouddns.LoadActiveAWSAccountResourcesSQLForTest, "111122220005", array.StringArray(clouddns.AWSRelevantResourceTypesForTest))
	assertNoRelationSeqScan(t, "loadActiveAWSAccountResources", "fact_records", pSib)
	assertPlanUsesAnyIndex(t, "loadActiveAWSAccountResources", pSib, "fact_records_scope_generation_idx", "fact_records_collector_status_active_idx")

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
}
