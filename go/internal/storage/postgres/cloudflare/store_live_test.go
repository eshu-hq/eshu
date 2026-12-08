// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/correlation/cloudinventory"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/graphowner"
	reducercloudinventory "github.com/eshu-hq/eshu/go/internal/reducer/cloudinventory"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	pgcloudflare "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudflare"
	ownerstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func openCloudflareProofDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_CLOUDFLARE_STORE_PROOF_DSN"))
	optIn := strings.TrimSpace(os.Getenv("ESHU_CLOUDFLARE_STORE_PROOF_DISPOSABLE"))
	if dsn != "" {
		var err error
		dsn, err = postgresproof.WithDatabase(dsn, "postgres")
		if err != nil {
			t.Fatalf("retarget cloudflare proof DSN to postgres: %v", err)
		}
	}
	template := postgresproof.OpenBootstrapTemplate(t, dsn, optIn, 5*time.Minute,
		postgresproof.FlavourPublicBootstrap,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		})
	return postgresproof.OpenBootstrapTemplateClone(t, dsn, optIn, 5*time.Minute, template)
}

func mustExecCFSQL(ctx context.Context, t *testing.T, db *sql.DB, label, stmt string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
		t.Fatalf("%s: %v", label, err)
	}
}

func seedCFScopeGenLive(
	ctx context.Context,
	t *testing.T,
	db *sql.DB,
	scopeID, scopeKind, sourceSystem, sourceKey, genID, genStatus, activeGen string,
	now time.Time,
) {
	t.Helper()
	mustExecCFSQL(ctx, t, db, "upsert scope "+scopeID, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, $2, $3, $4, $3, $4, $5, $5, 'active', NULLIF($6, ''), '{}'::jsonb)
ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = NULLIF($6, ''), status = 'active'`,
		scopeID, scopeKind, sourceSystem, sourceKey, now, activeGen)
	mustExecCFSQL(ctx, t, db, "upsert generation "+genID, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
VALUES ($1, $2, 'sync', $3, $3, $3, $4, '{}'::jsonb)
ON CONFLICT (generation_id) DO UPDATE SET status = EXCLUDED.status`,
		genID, scopeID, now, genStatus)
}

func seedCFPhaseCommittedLive(
	ctx context.Context,
	t *testing.T,
	db *sql.DB,
	scopeID, acceptanceUnitPrefix, genID string,
	now time.Time,
) {
	t.Helper()
	mustExecCFSQL(ctx, t, db, "seed canonical_nodes_committed "+scopeID, `
INSERT INTO graph_projection_phase_state (
    scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase, committed_at, updated_at
) VALUES ($1, $2 || $1, $3, $3, 'cloud_resource_uid', 'canonical_nodes_committed', $4, $4)
ON CONFLICT (scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase) DO UPDATE SET
    committed_at = EXCLUDED.committed_at,
    updated_at = EXCLUDED.updated_at`,
		scopeID, acceptanceUnitPrefix, genID, now)
}

func seedCFFactLive(
	ctx context.Context,
	t *testing.T,
	db *sql.DB,
	factID, scopeID, genID, factKind, sourceSystem, stableKey string,
	tombstone bool,
	payload map[string]any,
	now time.Time,
) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload for %s: %v", factID, err)
	}
	mustExecCFSQL(ctx, t, db, "insert fact "+factID, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key,
    observed_at, ingested_at, is_tombstone, payload
) VALUES ($1, $2, $3, $4, $5, $6, $5, $7, $7, $8, $9::jsonb)`,
		factID, scopeID, genID, factKind, stableKey, sourceSystem, now, tombstone, string(raw))
}

func TestCloudflareStoreLiveOriginCandidatesMigrationsAndTruncation(t *testing.T) {
	ctx, db := openCloudflareProofDB(t)
	now := time.Now().UTC().Truncate(time.Microsecond)

	// Verify migrations 460-463 schema invariants are live on PG18.
	var cfDNSConstraintCount int
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM pg_constraint
WHERE conrelid = 'dns_records_current'::regclass
  AND contype = 'c'
  AND pg_get_constraintdef(oid) LIKE '%cloudflare%'`).Scan(&cfDNSConstraintCount); err != nil {
		t.Fatalf("check migration 460 constraint: %v", err)
	}
	if cfDNSConstraintCount == 0 {
		t.Fatal("migration 460 constraint admitting cloudflare provider missing on dns_records_current")
	}

	var v4IdxExists, v3IdxExists int
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM pg_indexes WHERE tablename = 'fact_work_items' AND indexname = 'fact_work_items_cross_scope_source_v4_idx'`).Scan(&v4IdxExists); err != nil {
		t.Fatalf("check migration 461 index: %v", err)
	}
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM pg_indexes WHERE tablename = 'fact_work_items' AND indexname = 'fact_work_items_cross_scope_source_v3_idx'`).Scan(&v3IdxExists); err != nil {
		t.Fatalf("check migration 462 dropped index: %v", err)
	}
	if v4IdxExists != 1 || v3IdxExists != 0 {
		t.Fatalf("cross_scope_source index state v4=%d v3=%d, want 1/0", v4IdxExists, v3IdxExists)
	}

	var cfProducerConstraintCount int
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM pg_constraint
WHERE conrelid = 'cross_scope_completion_events'::regclass
  AND conname = 'cross_scope_completion_events_producer_domain_check'
  AND contype = 'c'
  AND pg_get_constraintdef(oid) LIKE '%cloudflare_resource_materialization%'`).Scan(&cfProducerConstraintCount); err != nil {
		t.Fatalf("check migration 463 producer constraint: %v", err)
	}
	if cfProducerConstraintCount == 0 {
		t.Fatal("migration 463 producer constraint missing cloudflare_resource_materialization")
	}
	var cfTriggerCount int
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM pg_trigger
WHERE tgrelid = 'fact_work_items'::regclass
  AND tgname = 'fact_work_items_cross_scope_completion'
  AND NOT tgisinternal
  AND pg_get_triggerdef(oid) LIKE '%cloudflare_resource_materialization%'`).Scan(&cfTriggerCount); err != nil {
		t.Fatalf("check migration 463 trigger: %v", err)
	}
	if cfTriggerCount == 0 {
		t.Fatal("migration 463 trigger missing cloudflare_resource_materialization")
	}

	const (
		awsReadyScope   = "aws:123030001:us-east-1:elbv2"
		awsPendingScope = "aws:123030002:us-east-1:elbv2"
		albARN          = "arn:aws:elasticloadbalancing:us-east-1:123030001:loadbalancer/app/live-alb/1"
		listenerARN     = "arn:aws:elasticloadbalancing:us-east-1:123030001:listener/app/live-alb/1/443"
	)
	seedCFScopeGenLive(ctx, t, db, awsReadyScope, "cloud_account", "aws", "123030001:us-east-1:elbv2", "gen-alb-old", "superseded", "gen-alb-cur", now.Add(-time.Hour))
	seedCFScopeGenLive(ctx, t, db, awsReadyScope, "cloud_account", "aws", "123030001:us-east-1:elbv2", "gen-alb-cur", "active", "gen-alb-cur", now)
	seedCFPhaseCommittedLive(ctx, t, db, awsReadyScope, "aws_resource_materialization:", "gen-alb-cur", now)

	// Uncommitted sibling scope MUST be filtered out by canonical_nodes_committed readiness gate.
	seedCFScopeGenLive(ctx, t, db, awsPendingScope, "cloud_account", "aws", "123030002:us-east-1:elbv2", "gen-alb-pending", "active", "gen-alb-pending", now)

	// Active, committed ALB + listener + listener rule + ingress SGs (including malformed is_egress text) + egress exclusion.
	seedCFFactLive(ctx, t, db, "f-alb-stale", awsReadyScope, "gen-alb-old", "aws_resource", "aws", "k-alb-old", false, map[string]any{
		"resource_type": "aws_elbv2_load_balancer", "arn": "arn:aws:elasticloadbalancing:us-east-1:123030001:loadbalancer/app/stale/0",
	}, now.Add(-time.Hour))
	seedCFFactLive(ctx, t, db, "f-alb-tomb", awsReadyScope, "gen-alb-cur", "aws_resource", "aws", "k-alb-tomb", true, map[string]any{
		"resource_type": "aws_elbv2_load_balancer", "arn": "arn:aws:elasticloadbalancing:us-east-1:123030001:loadbalancer/app/tomb/0",
	}, now)
	seedCFFactLive(ctx, t, db, "f-alb-pending", awsPendingScope, "gen-alb-pending", "aws_resource", "aws", "k-alb-pending", false, map[string]any{
		"resource_type": "aws_elbv2_load_balancer", "arn": "arn:aws:elasticloadbalancing:us-east-1:123030002:loadbalancer/app/pending/0",
	}, now)
	seedCFFactLive(ctx, t, db, "f-alb-cur", awsReadyScope, "gen-alb-cur", "aws_resource", "aws", "k-alb-cur", false, map[string]any{
		"resource_type": "aws_elbv2_load_balancer", "arn": albARN, "resource_id": albARN,
		"attributes": map[string]any{"dns_name": "live-alb.us-east-1.elb.amazonaws.com", "security_groups": []string{"sg-live-1"}},
	}, now)
	seedCFFactLive(ctx, t, db, "f-listener-cur", awsReadyScope, "gen-alb-cur", "aws_resource", "aws", "k-list-cur", false, map[string]any{
		"resource_type": "aws_elbv2_listener", "arn": listenerARN, "resource_id": listenerARN,
		"attributes": map[string]any{"load_balancer_arn": albARN},
	}, now)
	seedCFFactLive(ctx, t, db, "f-rule-cur", awsReadyScope, "gen-alb-cur", "aws_resource", "aws", "k-rule-cur", false, map[string]any{
		"resource_type": "aws_elbv2_rule", "attributes": map[string]any{"listener_arn": listenerARN, "priority": "1"},
	}, now)
	// Defensive text check: malformed non-boolean is_egress string ("not-a-bool") must NOT fail ::boolean cast.
	seedCFFactLive(ctx, t, db, "f-ec2sg-malformed", awsReadyScope, "gen-alb-cur", "aws_resource", "aws", "k-sgr-malformed", false, map[string]any{
		"resource_type": "aws_ec2_security_group_rule",
		"attributes":    map[string]any{"group_id": "sg-live-1", "is_egress": "not-a-bool", "cidr_ipv4": "173.245.48.0/20"},
	}, now)
	seedCFFactLive(ctx, t, db, "f-ec2sg-egress", awsReadyScope, "gen-alb-cur", "aws_resource", "aws", "k-sgr-egress", false, map[string]any{
		"resource_type": "aws_ec2_security_group_rule",
		"attributes":    map[string]any{"group_id": "sg-live-1", "is_egress": "TRUE", "cidr_ipv4": "0.0.0.0/0"},
	}, now)
	seedCFFactLive(ctx, t, db, "f-sgr-ingress", awsReadyScope, "gen-alb-cur", "aws_security_group_rule", "aws", "k-sgr-ing", false, map[string]any{
		"group_id": "sg-live-1", "direction": "ingress", "source_kind": "cidr_ipv4", "source_value": "103.21.244.0/22",
	}, now)

	store := pgcloudflare.NewOriginCandidateStore(postgres.SQLDB{DB: db})
	res, err := store.LoadOriginCandidates(ctx)
	if err != nil {
		t.Fatalf("LoadOriginCandidates() error = %v", err)
	}
	if res.Truncated || res.CandidatesTruncated || res.SecurityEvidenceTruncated {
		t.Fatalf("unexpected truncation flags on small live dataset: %+v", res)
	}
	gotIDs := make([]string, 0, len(res.Facts))
	for _, f := range res.Facts {
		gotIDs = append(gotIDs, f.FactID)
	}
	wantIDs := []string{"f-alb-cur", "f-ec2sg-malformed", "f-listener-cur", "f-sgr-ingress", "f-rule-cur"}
	slices.Sort(gotIDs)
	slices.Sort(wantIDs)
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("loaded fact IDs = %v, want %v (must exclude stale, tombstone, egress, and uncommitted pending scope)", gotIDs, wantIDs)
	}

	// Prove MaxRows=1 Step 2 truncation (1 ALB endpoint + >1 attached listener/SG row) marks SecurityEvidenceTruncated without CandidatesTruncated.
	store.MaxRows = 1
	step2TruncRes, err := store.LoadOriginCandidates(ctx)
	if err != nil {
		t.Fatalf("LoadOriginCandidates(MaxRows=1 step2) error = %v", err)
	}
	if !step2TruncRes.Truncated || step2TruncRes.CandidatesTruncated || !step2TruncRes.SecurityEvidenceTruncated {
		t.Fatalf("step2 MaxRows=1 flags = (Truncated=%v, Candidates=%v, Security=%v), want true/false/true",
			step2TruncRes.Truncated, step2TruncRes.CandidatesTruncated, step2TruncRes.SecurityEvidenceTruncated)
	}

	// Add second committed endpoint so Step 1 overflows MaxRows=1 -> CandidatesTruncated=true.
	seedCFFactLive(ctx, t, db, "f-cf-cur", awsReadyScope, "gen-alb-cur", "aws_resource", "aws", "k-cf-cur", false, map[string]any{
		"resource_type": "aws_cloudfront_distribution", "arn": "arn:aws:cloudfront::123030001:distribution/ELIVE",
	}, now)
	step1TruncRes, err := store.LoadOriginCandidates(ctx)
	if err != nil {
		t.Fatalf("LoadOriginCandidates(MaxRows=1 step1) error = %v", err)
	}
	if !step1TruncRes.Truncated || !step1TruncRes.CandidatesTruncated {
		t.Fatalf("step1 MaxRows=1 flags = (Truncated=%v, Candidates=%v), want true/true",
			step1TruncRes.Truncated, step1TruncRes.CandidatesTruncated)
	}
}

func TestCloudflareStoreLiveCloudInventoryAdmissionAndLiveness(t *testing.T) {
	ctx, db := openCloudflareProofDB(t)
	now := time.Now().UTC().Truncate(time.Microsecond)

	const (
		accountID = "cf-live-acct"
		scopeA    = "cloudflare:" + accountID + ":global:a"
		scopeB    = "cloudflare:" + accountID + ":global:b"
		genA1     = "gen-cf-a1"
		genA2     = "gen-cf-a2"
		genB1     = "gen-cf-b1"
	)

	sharedRaw := "cloudflare:" + accountID + ":global:cloudflare_zone:z-shared"
	deadRaw := "cloudflare:" + accountID + ":global:cloudflare_zero_trust_tunnel:tun-dead"
	accessRaw := "cloudflare:" + accountID + ":global:cloudflare_access_app:app-live"
	logpushRaw := "cloudflare:" + accountID + ":global:cloudflare_logpush_job:job-live"

	sharedUID := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderCloudflare, sharedRaw).CloudResourceUID
	deadUID := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderCloudflare, deadRaw).CloudResourceUID
	accessUID := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderCloudflare, accessRaw).CloudResourceUID
	logpushUID := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderCloudflare, logpushRaw).CloudResourceUID

	seedCFScopeGenLive(ctx, t, db, scopeA, "cloudflare", "cloudflare", accountID+":a", genA1, "superseded", genA2, now.Add(-time.Hour))
	seedCFScopeGenLive(ctx, t, db, scopeA, "cloudflare", "cloudflare", accountID+":a", genA2, "active", genA2, now)
	seedCFScopeGenLive(ctx, t, db, scopeB, "cloudflare", "cloudflare", accountID+":b", genB1, "active", genB1, now)

	// Scope A gen-1 had z-shared + tun-dead; Scope A gen-2 keeps neither.
	seedCFFactLive(ctx, t, db, "f-a1-shared", scopeA, genA1, cloud.CloudflareZoneFactKind, "cloudflare", "z-shared", false, map[string]any{
		"account_id": accountID, "zone_id": "z-shared", "zone_name": "shared.example.com", "status": "active",
	}, now.Add(-time.Hour))
	seedCFFactLive(ctx, t, db, "f-a1-dead", scopeA, genA1, cloud.CloudflareZeroTrustTunnelFactKind, "cloudflare", "tun-dead", false, map[string]any{
		"account_id": accountID, "tunnel_id": "tun-dead", "name": "dead", "status": "down",
	}, now.Add(-time.Hour))

	// Sibling Scope B active genB1 holds z-shared + cloudflare_access_app + cloudflare_logpush_job.
	seedCFFactLive(ctx, t, db, "f-b1-shared", scopeB, genB1, cloud.CloudflareZoneFactKind, "cloudflare", "z-shared", false, map[string]any{
		"account_id": accountID, "zone_id": "z-shared", "zone_name": "shared.example.com", "status": "active",
	}, now)
	seedCFFactLive(ctx, t, db, "f-b1-access", scopeB, genB1, cloud.CloudflareAccessAppFactKind, "cloudflare", "app-live", false, map[string]any{
		"account_id": accountID, "app_id": "app-live", "name": "Portal", "app_type": "self_hosted",
	}, now)
	seedCFFactLive(ctx, t, db, "f-b1-logpush", scopeB, genB1, cloud.CloudflareLogpushJobFactKind, "cloudflare", "job-live", false, map[string]any{
		"account_id": accountID, "job_id": "job-live", "dataset": "http_requests", "enabled": true, "destination_scheme": "s3",
	}, now)

	admHandler := reducercloudinventory.CloudInventoryAdmissionHandler{
		EvidenceLoader: postgres.PostgresCloudInventoryEvidenceLoader{DB: postgres.SQLDB{DB: db}},
		Writer:         reducercloudinventory.PostgresCloudInventoryAdmissionWriter{DB: db},
	}
	resB, err := admHandler.Handle(ctx, reducercontract.Intent{
		IntentID: "adm-b1", Domain: reducercontract.DomainCloudInventoryAdmission, ScopeID: scopeB, GenerationID: genB1, SourceSystem: "cloudflare",
	})
	if err != nil {
		t.Fatalf("admission Handle(scopeB) error = %v", err)
	}
	if resB.CanonicalWrites != 3 {
		t.Fatalf("admission CanonicalWrites(scopeB) = %d, want 3 (zone + access_app + logpush_job)", resB.CanonicalWrites)
	}

	// Verify all three UIDs landed in reducer_cloud_resource_identity and are returned alive by LiveAdmissionCloudUIDs.
	alive, err := postgres.LiveAdmissionCloudUIDs(ctx, postgres.SQLDB{DB: db}, []string{sharedUID, accessUID, logpushUID, deadUID})
	if err != nil {
		t.Fatalf("LiveAdmissionCloudUIDs() error = %v", err)
	}
	_, sharedAlive := alive[sharedUID]
	_, accessAlive := alive[accessUID]
	_, logpushAlive := alive[logpushUID]
	_, deadAlive := alive[deadUID]
	if !sharedAlive || !accessAlive || !logpushAlive || deadAlive {
		t.Fatalf("LiveAdmissionCloudUIDs() = %#v, want shared/access/logpush alive and dead absent", alive)
	}

	// Seed owner ledger rows for sharedUID and deadUID and invoke real CloudResourceRetracter.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin seed owner tx: %v", err)
	}
	if _, _, err := ownerstore.NewGraphNodeOwnerStore().ResolveOwnedUIDs(ctx, postgres.SQLTx{Tx: tx}, []ownerstore.GraphNodeOwnerEntry{
		{UID: sharedUID, SourceOrderKey: "2026-12-07T00:00:00Z|f-1", WinningRow: []byte(`{}`)},
		{UID: deadUID, SourceOrderKey: "2026-12-07T00:00:00Z|f-2", WinningRow: []byte(`{}`)},
	}, now); err != nil {
		t.Fatalf("ResolveOwnedUIDs() error = %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit owner tx: %v", err)
	}

	var deletedUIDs []string
	gate := graphowner.NewGate(postgres.SQLDB{DB: db})
	retracter := graphowner.NewCloudResourceRetracter(gate, func(_ context.Context, uids []string, _ string) error {
		deletedUIDs = append(deletedUIDs, uids...)
		return nil
	})
	retracted, err := retracter.RetractDeadCloudResourceNodes(ctx, []string{deadUID, sharedUID}, "reducer/cloudflare-resource")
	if err != nil {
		t.Fatalf("RetractDeadCloudResourceNodes() error = %v", err)
	}
	if retracted != 1 || !slices.Equal(deletedUIDs, []string{deadUID}) {
		t.Fatalf("RetractDeadCloudResourceNodes() = (retracted=%d, deleted=%v), want (1, [%s]) so sibling scopeB shared node %s survives",
			retracted, deletedUIDs, deadUID, sharedUID)
	}

	var sharedLedgerCount, deadLedgerCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM graph_node_owner WHERE uid = $1`, sharedUID).Scan(&sharedLedgerCount); err != nil {
		t.Fatalf("count shared owner row: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM graph_node_owner WHERE uid = $1`, deadUID).Scan(&deadLedgerCount); err != nil {
		t.Fatalf("count dead owner row: %v", err)
	}
	if sharedLedgerCount != 1 || deadLedgerCount != 0 {
		t.Fatalf("ledger counts shared=%d dead=%d, want 1/0", sharedLedgerCount, deadLedgerCount)
	}
}
