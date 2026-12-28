// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/correlation/cloudinventory"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	graphowner "github.com/eshu-hq/eshu/go/internal/graph/owner"
	reducercloudinventory "github.com/eshu-hq/eshu/go/internal/reducer/cloudinventory"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	pgcloudflare "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudflare"
	ownerstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/jackc/pgx/v5/pgconn"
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
    fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key,
    observed_at, ingested_at, is_tombstone, payload
) VALUES ($1, $2, $3, $4, fact_domain_family($4), $5, $6, $5, $7, $7, $8, $9::jsonb)`,
		factID, scopeID, genID, factKind, stableKey, sourceSystem, now, tombstone, string(raw))
}

func TestCloudflareStoreLiveOriginCandidatesMigrationsAndTruncation(t *testing.T) {
	ctx, db := openCloudflareProofDB(t)
	now := time.Now().UTC().Truncate(time.Microsecond)

	// Verify migrations 462-465 schema invariants are live on PG18.
	var cfDNSConstraintCount int
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM pg_constraint
WHERE conrelid = 'dns_records_current'::regclass
  AND contype = 'c'
  AND pg_get_constraintdef(oid) LIKE '%cloudflare%'`).Scan(&cfDNSConstraintCount); err != nil {
		t.Fatalf("check migration 462 constraint: %v", err)
	}
	if cfDNSConstraintCount == 0 {
		t.Fatal("migration 462 constraint admitting cloudflare provider missing on dns_records_current")
	}

	var v5IdxExists, v3IdxExists int
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM pg_indexes WHERE tablename = 'fact_work_items' AND indexname = 'fact_work_items_cross_scope_source_v5_idx'`).Scan(&v5IdxExists); err != nil {
		t.Fatalf("check cross_scope_source v5 index: %v", err)
	}
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM pg_indexes WHERE tablename = 'fact_work_items' AND indexname = 'fact_work_items_cross_scope_source_v3_idx'`).Scan(&v3IdxExists); err != nil {
		t.Fatalf("check migration 464 dropped index: %v", err)
	}
	if v5IdxExists != 1 || v3IdxExists != 0 {
		t.Fatalf("cross_scope_source index state v5=%d v3=%d, want 1/0", v5IdxExists, v3IdxExists)
	}

	var cfProducerConstraintCount int
	var cfProducerValidated bool
	if err := db.QueryRowContext(ctx, `
SELECT count(*), bool_and(convalidated) FROM pg_constraint
WHERE conrelid = 'cross_scope_completion_events'::regclass
  AND conname = 'cross_scope_completion_events_producer_domain_check'
  AND contype = 'c'
  AND pg_get_constraintdef(oid) LIKE '%cloudflare_resource_materialization%'`).Scan(&cfProducerConstraintCount, &cfProducerValidated); err != nil {
		t.Fatalf("check migration 465 producer constraint: %v", err)
	}
	if cfProducerConstraintCount == 0 || !cfProducerValidated {
		t.Fatalf("migration 465 producer constraint missing or unvalidated: count=%d validated=%v", cfProducerConstraintCount, cfProducerValidated)
	}
	var cfTriggerCount int
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM pg_trigger
WHERE tgrelid = 'fact_work_items'::regclass
  AND tgname = 'fact_work_items_cross_scope_completion'
  AND NOT tgisinternal
  AND pg_get_triggerdef(oid) LIKE '%cloudflare_resource_materialization%'`).Scan(&cfTriggerCount); err != nil {
		t.Fatalf("check migration 465 trigger: %v", err)
	}
	if cfTriggerCount == 0 {
		t.Fatal("migration 465 trigger missing cloudflare_resource_materialization")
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
	gotIDs := make([]string, 0, res.Facts.Len())
	for f := range res.Facts.All() {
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

	// Add second committed endpoint and invalidate cache so Step 1 overflows MaxRows=1 -> CandidatesTruncated=true.
	seedCFFactLive(ctx, t, db, "f-cf-cur", awsReadyScope, "gen-alb-cur", "aws_resource", "aws", "k-cf-cur", false, map[string]any{
		"resource_type": "aws_cloudfront_distribution", "arn": "arn:aws:cloudfront::123030001:distribution/ELIVE",
	}, now)
	store.InvalidateCache()
	step1TruncRes, err := store.LoadOriginCandidates(ctx)
	if err != nil {
		t.Fatalf("LoadOriginCandidates(MaxRows=1 step1) error = %v", err)
	}
	if !step1TruncRes.Truncated || !step1TruncRes.CandidatesTruncated {
		t.Fatalf("step1 MaxRows=1 flags = (Truncated=%v, Candidates=%v), want true/true",
			step1TruncRes.Truncated, step1TruncRes.CandidatesTruncated)
	}

	t.Run("watermark_invalidates_cross_scope_commit_rollover_retire_without_manual_invalidation", func(t *testing.T) {
		wmStore := pgcloudflare.NewOriginCandidateStore(postgres.SQLDB{DB: db})

		// 1. Prime cache while awsPendingScope is uncommitted (f-alb-pending absent).
		r0, err := wmStore.LoadOriginCandidates(ctx)
		if err != nil {
			t.Fatalf("prime LoadOriginCandidates() error = %v", err)
		}
		hasFact := func(set pgcloudflare.OriginCandidateSet, factID string) bool {
			for f := range set.Facts.All() {
				if f.FactID == factID {
					return true
				}
			}
			return false
		}
		if hasFact(r0, "f-alb-pending") {
			t.Fatalf("uncommitted scope fact f-alb-pending must not appear before commit")
		}

		// 2. Commit canonical_nodes_committed for awsPendingScope WITHOUT calling InvalidateCache().
		seedCFPhaseCommittedLive(ctx, t, db, awsPendingScope, "aws_resource_materialization:", "gen-alb-pending", now.Add(time.Second))
		r1, err := wmStore.LoadOriginCandidates(ctx)
		if err != nil {
			t.Fatalf("post-commit LoadOriginCandidates() error = %v", err)
		}
		if !hasFact(r1, "f-alb-pending") {
			t.Fatalf("cache returned stale snapshot after cross-scope commit without InvalidateCache")
		}

		// 3. Roll awsPendingScope to gen-alb-pending-v2 with f-alb-pending-v2 WITHOUT calling InvalidateCache().
		seedCFScopeGenLive(ctx, t, db, awsPendingScope, "cloud_account", "aws", "123030002:us-east-1:elbv2", "gen-alb-pending", "superseded", "gen-alb-pending-v2", now.Add(2*time.Second))
		seedCFScopeGenLive(ctx, t, db, awsPendingScope, "cloud_account", "aws", "123030002:us-east-1:elbv2", "gen-alb-pending-v2", "active", "gen-alb-pending-v2", now.Add(2*time.Second))
		seedCFFactLive(ctx, t, db, "f-alb-pending-v2", awsPendingScope, "gen-alb-pending-v2", "aws_resource", "aws", "k-alb-pending-v2", false, map[string]any{
			"resource_type": "aws_elbv2_load_balancer", "arn": "arn:aws:elasticloadbalancing:us-east-1:123030002:loadbalancer/app/pending/2",
		}, now.Add(2*time.Second))
		seedCFPhaseCommittedLive(ctx, t, db, awsPendingScope, "aws_resource_materialization:", "gen-alb-pending-v2", now.Add(2*time.Second))
		r2, err := wmStore.LoadOriginCandidates(ctx)
		if err != nil {
			t.Fatalf("post-rollover LoadOriginCandidates() error = %v", err)
		}
		if hasFact(r2, "f-alb-pending") || !hasFact(r2, "f-alb-pending-v2") {
			t.Fatalf("cache returned stale snapshot after generation rollover without InvalidateCache: v1=%v v2=%v",
				hasFact(r2, "f-alb-pending"), hasFact(r2, "f-alb-pending-v2"))
		}

		// 4. Same-generation phase re-commit (updated_at advances) WITHOUT calling InvalidateCache().
		seedCFFactLive(ctx, t, db, "f-alb-pending-v2b", awsPendingScope, "gen-alb-pending-v2", "aws_resource", "aws", "k-alb-pending-v2b", false, map[string]any{
			"resource_type": "aws_cloudfront_distribution", "arn": "arn:aws:cloudfront::123030002:distribution/EV2B",
		}, now.Add(3*time.Second))
		seedCFPhaseCommittedLive(ctx, t, db, awsPendingScope, "aws_resource_materialization:", "gen-alb-pending-v2", now.Add(3*time.Second))
		r3, err := wmStore.LoadOriginCandidates(ctx)
		if err != nil {
			t.Fatalf("post-recommit LoadOriginCandidates() error = %v", err)
		}
		if !hasFact(r3, "f-alb-pending-v2b") {
			t.Fatalf("cache returned stale snapshot after same-generation phase updated_at advance without InvalidateCache")
		}

		// 5. Retire awsPendingScope WITHOUT calling InvalidateCache().
		mustExecCFSQL(ctx, t, db, "retire awsPendingScope", `UPDATE ingestion_scopes SET status = 'retired', active_generation_id = NULL WHERE scope_id = $1`, awsPendingScope)
		r4, err := wmStore.LoadOriginCandidates(ctx)
		if err != nil {
			t.Fatalf("post-retire LoadOriginCandidates() error = %v", err)
		}
		if hasFact(r4, "f-alb-pending-v2") || hasFact(r4, "f-alb-pending-v2b") {
			t.Fatalf("cache returned retired scope facts after scope retirement without InvalidateCache")
		}
	})

	t.Run("migration_462_populated_first_and_repeated_apply", func(t *testing.T) {
		var mig462SQL string
		for _, def := range migrations.BootstrapDefinitions() {
			if def.Name == "dns_records_current_cloudflare_provider" {
				mig462SQL = def.SQL
				break
			}
		}
		if mig462SQL == "" {
			t.Fatal("missing dns_records_current_cloudflare_provider definition in BootstrapDefinitions()")
		}

		const migScope = "cloudflare:mig462-pop:global"
		seedCFScopeGenLive(ctx, t, db, migScope, "cloud_account", "cloudflare", "mig462-pop", "gen-mig-1", "active", "gen-mig-1", now)
		t.Cleanup(func() {
			_, _ = db.ExecContext(context.Background(), `DELETE FROM ingestion_scopes WHERE scope_id = $1`, migScope)
		})

		// Revert dns_records_current.provider CHECK back to 448's three-provider constraint,
		// populate 99 aws/gcp/azure rows, then verify first and repeated migration 462 execution.
		mustExecCFSQL(ctx, t, db, "seed populated aws/gcp/azure rows in dns_records_current", `
INSERT INTO dns_records_current (record_uid, provider, scope_id, generation_id, account_id, hosted_zone_id, record_name, normalized_record_name, record_type)
SELECT 'rec-pop-' || i,
       (ARRAY['aws','gcp','azure'])[1 + (i % 3)],
       $1,
       'gen-mig-1',
       'acct-pop',
       'z-pop',
       'host-' || i || '.example.com',
       'host-' || i || '.example.com',
       'A'
FROM generate_series(1, 99) AS i`, migScope)

		mustExecCFSQL(ctx, t, db, "reset constraint to pre-462 3-provider CHECK", `
ALTER TABLE dns_records_current DROP CONSTRAINT IF EXISTS dns_records_current_provider_check;
ALTER TABLE dns_records_current ADD CONSTRAINT dns_records_current_provider_check CHECK (provider IN ('aws', 'gcp', 'azure'));`)

		_, preErr := db.ExecContext(ctx, `
INSERT INTO dns_records_current (record_uid, provider, scope_id, generation_id)
VALUES ('rec-cf-pre462', 'cloudflare', $1, 'gen-mig-1')`, migScope)
		var prePGErr *pgconn.PgError
		if !errors.As(preErr, &prePGErr) || prePGErr.Code != "23514" {
			t.Fatalf("pre-462 insert cloudflare err = %v, want SQLSTATE 23514 check_violation", preErr)
		}

		// First application of migration 462 on populated dns_records_current.
		mustExecCFSQL(ctx, t, db, "apply migration 462 first pass on populated table", mig462SQL)

		var conValidated bool
		var conDef string
		if err := db.QueryRowContext(ctx, `
SELECT convalidated, pg_get_constraintdef(oid)
FROM pg_constraint
WHERE conrelid = 'dns_records_current'::regclass
  AND conname = 'dns_records_current_provider_check'`).Scan(&conValidated, &conDef); err != nil {
			t.Fatalf("inspect migrated constraint: %v", err)
		}
		if !conValidated || !strings.Contains(conDef, "cloudflare") {
			t.Fatalf("after migration 462 first pass: convalidated=%v def=%q, want validated constraint permitting cloudflare", conValidated, conDef)
		}

		mustExecCFSQL(ctx, t, db, "insert cloudflare row after migration 462", `
INSERT INTO dns_records_current (record_uid, provider, scope_id, generation_id, account_id, hosted_zone_id, record_name, normalized_record_name, record_type)
VALUES ('rec-cf-post462', 'cloudflare', $1, 'gen-mig-1', 'cf-mig', 'z-cf', 'edge.example.com', 'edge.example.com', 'A')`, migScope)

		_, invalidErr := db.ExecContext(ctx, `
INSERT INTO dns_records_current (record_uid, provider, scope_id, generation_id)
VALUES ('rec-bad-provider', 'invalid-provider', $1, 'gen-mig-1')`, migScope)
		var invalidPGErr *pgconn.PgError
		if !errors.As(invalidErr, &invalidPGErr) || invalidPGErr.Code != "23514" {
			t.Fatalf("invalid provider insert err = %v, want SQLSTATE 23514 check_violation", invalidErr)
		}

		// Repeated application of migration 462 on the populated table must be idempotent.
		mustExecCFSQL(ctx, t, db, "apply migration 462 repeated pass on populated table", mig462SQL)
		var rowCount int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM dns_records_current WHERE scope_id = $1`, migScope).Scan(&rowCount); err != nil {
			t.Fatalf("count populated dns_records_current rows: %v", err)
		}
		if err := db.QueryRowContext(ctx, `
SELECT convalidated, pg_get_constraintdef(oid)
FROM pg_constraint
WHERE conrelid = 'dns_records_current'::regclass
  AND conname = 'dns_records_current_provider_check'`).Scan(&conValidated, &conDef); err != nil {
			t.Fatalf("re-inspect constraint after repeated apply: %v", err)
		}
		if rowCount != 100 || !conValidated || !strings.Contains(conDef, "cloudflare") {
			t.Fatalf("after repeated apply: rows=%d convalidated=%v def=%q, want rows=100 validated=true", rowCount, conValidated, conDef)
		}
		t.Logf("migration 462 populated PG18 check: first+repeated apply passed, populated_rows=%d, convalidated=%v, def=%s", rowCount, conValidated, conDef)

		mustExecCFSQL(ctx, t, db, "cleanup migration 462 test scope", `DELETE FROM ingestion_scopes WHERE scope_id = $1`, migScope)
	})

	t.Run("scaled_2k_explain_and_cache_latency", func(t *testing.T) {
		seedScaledCloudflareOriginCorpus(ctx, t, db, now)

		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatalf("open pinned sql.Conn: %v", err)
		}
		defer func() {
			_, _ = conn.ExecContext(context.Background(), `RESET plan_cache_mode`)
			_ = conn.Close()
		}()

		const (
			wantStep1Rows   = 2000
			wantStep2aRows  = 1600
			wantStep2bRows  = 600
			wantTotalScaled = wantStep1Rows + wantStep2aRows + wantStep2bRows
		)
		scaledALBIDs := make([]string, 600)
		scaledSGIDs := make([]string, 600)
		scaledListenerIDs := make([]string, 600)
		for i := 1; i <= 600; i++ {
			scaledALBIDs[i-1] = fmt.Sprintf("arn:aws:elasticloadbalancing:us-east-1:12303scaled:loadbalancer/app/scaled-alb-%d", i)
			scaledSGIDs[i-1] = fmt.Sprintf("sg-scaled-%d", i)
			scaledListenerIDs[i-1] = fmt.Sprintf("arn:aws:elasticloadbalancing:us-east-1:12303scaled:listener/app/scaled-alb-%d/443", i)
		}

		// Custom EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) across watermark + all three shipped queries.
		runCFExplainJSON(ctx, t, db,
			"custom loadOriginCandidateWatermarkSQL (32 scopes metadata watermark)",
			pgcloudflare.LoadOriginCandidateWatermarkSQL,
			[]string{"fact_records"},
			1000,
		)
		runCFExplainJSON(ctx, t, db,
			"custom loadOriginEndpointCandidatesSQL (2,000 active endpoints / 7,700 total facts)",
			pgcloudflare.LoadOriginEndpointCandidatesSQL,
			[]string{"fact_records"},
			12000,
			array.StringArray(pgcloudflare.AWSOriginEndpointResourceTypes),
			array.StringArray(pgcloudflare.GCPOriginAssetTypes),
			pgcloudflare.DefaultMaxOriginCandidateRows+1,
		)
		runCFExplainJSON(ctx, t, db,
			"custom loadMatchedOriginListenersAndSGSQL (1,600 listener/ingress SG rows)",
			pgcloudflare.LoadMatchedOriginListenersAndSGSQL,
			[]string{"fact_records"},
			12000,
			array.StringArray(scaledALBIDs),
			array.StringArray(scaledSGIDs),
			pgcloudflare.DefaultMaxOriginCandidateRows+1,
		)
		runCFExplainJSON(ctx, t, db,
			"custom loadMatchedALBListenerRulesSQL (600 ALB rule rows)",
			pgcloudflare.LoadMatchedALBListenerRulesSQL,
			[]string{"fact_records"},
			6000,
			array.StringArray(scaledListenerIDs),
			pgcloudflare.DefaultMaxOriginCandidateRows+1,
		)

		// Force generic plans to verify plan stability under prepared-statement execution.
		if _, err := conn.ExecContext(ctx, `SET plan_cache_mode = force_generic_plan`); err != nil {
			t.Fatalf("SET plan_cache_mode: %v", err)
		}
		if _, err := conn.ExecContext(ctx, `PREPARE cf_watermark_gen AS `+pgcloudflare.LoadOriginCandidateWatermarkSQL); err != nil {
			t.Fatalf("PREPARE cf_watermark_gen: %v", err)
		}
		if _, err := conn.ExecContext(ctx, `PREPARE cf_step1_gen (text[], text[], integer) AS `+pgcloudflare.LoadOriginEndpointCandidatesSQL); err != nil {
			t.Fatalf("PREPARE cf_step1_gen: %v", err)
		}
		if _, err := conn.ExecContext(ctx, `PREPARE cf_step2a_gen (text[], text[], integer) AS `+pgcloudflare.LoadMatchedOriginListenersAndSGSQL); err != nil {
			t.Fatalf("PREPARE cf_step2a_gen: %v", err)
		}
		if _, err := conn.ExecContext(ctx, `PREPARE cf_step2b_gen (text[], integer) AS `+pgcloudflare.LoadMatchedALBListenerRulesSQL); err != nil {
			t.Fatalf("PREPARE cf_step2b_gen: %v", err)
		}

		awsTypesLiteral := "ARRAY['" + strings.Join(pgcloudflare.AWSOriginEndpointResourceTypes, "','") + "']::text[]"
		gcpTypesLiteral := "ARRAY['" + strings.Join(pgcloudflare.GCPOriginAssetTypes, "','") + "']::text[]"
		albLiteral := "ARRAY['" + strings.Join(scaledALBIDs, "','") + "']::text[]"
		sgLiteral := "ARRAY['" + strings.Join(scaledSGIDs, "','") + "']::text[]"
		listenerLiteral := "ARRAY['" + strings.Join(scaledListenerIDs, "','") + "']::text[]"

		runCFExplainJSON(ctx, t, conn,
			"generic loadOriginCandidateWatermarkSQL (32 scopes metadata watermark)",
			"EXECUTE cf_watermark_gen",
			[]string{"fact_records"},
			1000,
		)
		runCFExplainJSON(ctx, t, conn,
			"generic loadOriginEndpointCandidatesSQL (2,000 rows)",
			fmt.Sprintf("EXECUTE cf_step1_gen(%s, %s, %d)", awsTypesLiteral, gcpTypesLiteral, pgcloudflare.DefaultMaxOriginCandidateRows+1),
			[]string{"fact_records"},
			12000,
		)
		runCFExplainJSON(ctx, t, conn,
			"generic loadMatchedOriginListenersAndSGSQL (1,600 rows)",
			fmt.Sprintf("EXECUTE cf_step2a_gen(%s, %s, %d)", albLiteral, sgLiteral, pgcloudflare.DefaultMaxOriginCandidateRows+1),
			[]string{"fact_records"},
			12000,
		)
		runCFExplainJSON(ctx, t, conn,
			"generic loadMatchedALBListenerRulesSQL (600 rows)",
			fmt.Sprintf("EXECUTE cf_step2b_gen(%s, %d)", listenerLiteral, pgcloudflare.DefaultMaxOriginCandidateRows+1),
			[]string{"fact_records"},
			6000,
		)

		// Verify production LoadOriginCandidates returns the exact 4,200 rows cleanly, then measure
		// 25 uncached iterations (CacheTTL=-1) vs 25 cached iterations (30s TTL).
		uncachedStore := &pgcloudflare.OriginCandidateStore{
			DB:       postgres.SQLDB{DB: db},
			CacheTTL: -1,
		}
		uncachedTimes := make([]time.Duration, 0, 25)
		for i := 0; i < 25; i++ {
			start := time.Now()
			got, loadErr := uncachedStore.LoadOriginCandidates(ctx)
			if loadErr != nil || got.Truncated || got.Facts.Len() != wantTotalScaled {
				t.Fatalf("uncached LoadOriginCandidates iter %d: err=%v truncated=%v facts=%d, want %d",
					i, loadErr, got.Truncated, got.Facts.Len(), wantTotalScaled)
			}
			uncachedTimes = append(uncachedTimes, time.Since(start))
		}
		uncachedP50 := percentileDuration(uncachedTimes, 50)
		uncachedP95 := percentileDuration(uncachedTimes, 95)

		cachedStore := pgcloudflare.NewOriginCandidateStore(postgres.SQLDB{DB: db})
		warm, err := cachedStore.LoadOriginCandidates(ctx)
		if err != nil || warm.Truncated || warm.Facts.Len() != wantTotalScaled {
			t.Fatalf("cached prime LoadOriginCandidates: err=%v truncated=%v facts=%d", err, warm.Truncated, warm.Facts.Len())
		}
		cachedTimes := make([]time.Duration, 0, 25)
		for i := 0; i < 25; i++ {
			start := time.Now()
			got, loadErr := cachedStore.LoadOriginCandidates(ctx)
			if loadErr != nil || got.Truncated || got.Facts.Len() != wantTotalScaled {
				t.Fatalf("cached LoadOriginCandidates iter %d: err=%v truncated=%v facts=%d",
					i, loadErr, got.Truncated, got.Facts.Len())
			}
			cachedTimes = append(cachedTimes, time.Since(start))
		}
		cachedP50 := percentileDuration(cachedTimes, 50)
		cachedP95 := percentileDuration(cachedTimes, 95)

		maxUncachedP95 := uncachedOriginCandidatesBudget(50 * time.Millisecond)
		const maxCachedP95 = 10 * time.Millisecond
		t.Logf("SCALED ORIGIN CANDIDATE LATENCY (25 runs, 2,000 endpoints + 1,600 listeners/SGs + 600 ALB rules = 4,200 returned facts / 7,700+ seeded rows across 32 scopes): uncached p50=%s p95=%s (budget <%s); cached(30s TTL + PG watermark check) p50=%s p95=%s (budget <%s; SQL EXPLAIN budget <50ms)",
			uncachedP50, uncachedP95, maxUncachedP95, cachedP50, cachedP95, maxCachedP95)

		if uncachedP95 >= maxUncachedP95 {
			t.Errorf("uncached LoadOriginCandidates p95=%s exceeded %s budget", uncachedP95, maxUncachedP95)
		}
		if cachedP95 >= maxCachedP95 {
			t.Errorf("cached LoadOriginCandidates p95=%s exceeded %s budget", cachedP95, maxCachedP95)
		}
	})
}

type cfExplainQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func runCFExplainJSON(
	ctx context.Context,
	t *testing.T,
	q cfExplainQueryer,
	label, query string,
	forbiddenRelationsForSeqScan []string,
	maxSharedBuffers int,
	args ...any,
) {
	t.Helper()
	var raw []byte
	rows, err := q.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...)
	if err != nil {
		t.Fatalf("%s explain json: %v", label, err)
	}
	defer rows.Close()
	if !rows.Next() {
		t.Fatalf("%s explain json returned 0 rows", label)
	}
	if err := rows.Scan(&raw); err != nil {
		t.Fatalf("%s scan explain json: %v", label, err)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("%s explain json rows.Err: %v", label, err)
	}

	var docs []struct {
		Plan            map[string]any `json:"Plan"`
		PlanningTimeMS  float64        `json:"Planning Time"`
		ExecutionTimeMS float64        `json:"Execution Time"`
	}
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("%s unmarshal explain json: %v (%d docs)", label, err, len(docs))
	}

	usedIndexes := make(map[string]struct{})
	seqScanRelations := make(map[string]int)
	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		nodeType, _ := node["Node Type"].(string)
		rel, _ := node["Relation Name"].(string)
		idx, _ := node["Index Name"].(string)
		if idx != "" {
			usedIndexes[idx] = struct{}{}
		}
		if nodeType == "Seq Scan" && rel != "" {
			seqScanRelations[rel]++
		}
		if children, ok := node["Plans"].([]any); ok {
			for _, child := range children {
				if m, ok := child.(map[string]any); ok {
					walk(m)
				}
			}
		}
	}
	walk(docs[0].Plan)

	for _, rel := range forbiddenRelationsForSeqScan {
		if count := seqScanRelations[rel]; count > 0 {
			t.Errorf("%s unexpectedly performed %d Seq Scan(s) on %s (plan json: %s)", label, count, rel, string(raw))
		}
	}
	tempRead, _ := docs[0].Plan["Temp Read Blocks"].(float64)
	tempWritten, _ := docs[0].Plan["Temp Written Blocks"].(float64)
	if tempRead > 0 || tempWritten > 0 {
		t.Errorf("%s spilled to temp storage: read=%.0f written=%.0f", label, tempRead, tempWritten)
	}
	hit, _ := docs[0].Plan["Shared Hit Blocks"].(float64)
	read, _ := docs[0].Plan["Shared Read Blocks"].(float64)
	totalBuffers := int(hit + read)
	if totalBuffers == 0 || totalBuffers > maxSharedBuffers {
		t.Errorf("%s shared buffers=%d, want in [1, %d]", label, totalBuffers, maxSharedBuffers)
	}
	const maxExplainExecutionMS = 50.0
	if docs[0].ExecutionTimeMS >= maxExplainExecutionMS {
		t.Errorf("%s SQL execution_ms=%.3f exceeded %.1fms budget", label, docs[0].ExecutionTimeMS, maxExplainExecutionMS)
	}
	idxNames := make([]string, 0, len(usedIndexes))
	for k := range usedIndexes {
		idxNames = append(idxNames, k)
	}
	slices.Sort(idxNames)
	t.Logf("%s summary: indexes=%v seq_scans=%v shared_buffers=%d planning_ms=%.3f execution_ms=%.3f",
		label, idxNames, seqScanRelations, totalBuffers, docs[0].PlanningTimeMS, docs[0].ExecutionTimeMS)
}

func percentileDuration(samples []time.Duration, pct int) time.Duration {
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	idx := (len(sorted)*pct+99)/100 - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func seedScaledCloudflareOriginCorpus(ctx context.Context, t *testing.T, db *sql.DB, now time.Time) {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx scaled cloudflare origin corpus: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Clean any earlier synthetic facts from the non-scaled part of this test so counts are exact.
	if _, err := tx.ExecContext(ctx, `DELETE FROM fact_records`); err != nil {
		t.Fatalf("clear prior facts: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM graph_projection_phase_state`); err != nil {
		t.Fatalf("clear prior phases: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM scope_generations`); err != nil {
		t.Fatalf("clear prior gens: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM ingestion_scopes`); err != nil {
		t.Fatalf("clear prior scopes: %v", err)
	}

	// 20 active AWS scopes + 10 active GCP scopes + 2 decoy scopes (pending uncommitted + inactive).
	if _, err := tx.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
SELECT 'aws:12303scaled' || lpad(s::text, 2, '0') || ':us-east-1:net', 'cloud_account', 'aws', '12303scaled:' || s, 'aws', 'aws:12303scaled' || s, $1::timestamptz, $1::timestamptz, 'active', 'gen-scaled-aws-' || s, '{}'::jsonb
FROM generate_series(1, 20) AS s
UNION ALL
SELECT 'gcp:12303scaled-proj-' || lpad(s::text, 2, '0'), 'cloud_account', 'gcp', '12303scaled-proj-' || s, 'gcp', 'gcp:12303scaled-proj-' || s, $1::timestamptz, $1::timestamptz, 'active', 'gen-scaled-gcp-' || s, '{}'::jsonb
FROM generate_series(1, 10) AS s
UNION ALL
SELECT 'aws:12303decoypending:us-east-1:net', 'cloud_account', 'aws', '12303decoypending', 'aws', 'aws:12303decoypending', $1::timestamptz, $1::timestamptz, 'active', 'gen-decoy-pending', '{}'::jsonb
UNION ALL
SELECT 'aws:12303decoyinact:us-east-1:net', 'cloud_account', 'aws', '12303decoyinact', 'aws', 'aws:12303decoyinact', $1::timestamptz, $1::timestamptz, 'retired', NULL, '{}'::jsonb`, now); err != nil {
		t.Fatalf("seed scaled scopes: %v", err)
	}

	if _, err := tx.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
SELECT active_generation_id, scope_id, 'sync', $1::timestamptz, $1::timestamptz, $1::timestamptz, 'active', '{}'::jsonb
FROM ingestion_scopes WHERE active_generation_id IS NOT NULL
UNION ALL
SELECT replace(active_generation_id, 'gen-scaled-', 'gen-sup-'), scope_id, 'sync', $1::timestamptz, $1::timestamptz, $1::timestamptz, 'superseded', '{}'::jsonb
FROM ingestion_scopes WHERE active_generation_id LIKE 'gen-scaled-%'
UNION ALL
SELECT 'gen-decoy-inact', 'aws:12303decoyinact:us-east-1:net', 'sync', $1::timestamptz, $1::timestamptz, $1::timestamptz, 'superseded', '{}'::jsonb`, now); err != nil {
		t.Fatalf("seed scaled generations: %v", err)
	}

	if _, err := tx.ExecContext(ctx, `
INSERT INTO graph_projection_phase_state (scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase, committed_at, updated_at)
SELECT scope_id,
       CASE WHEN source_system = 'aws' THEN 'aws_resource_materialization:' ELSE 'gcp_resource_materialization:' END || scope_id,
       active_generation_id, active_generation_id, 'cloud_resource_uid', 'canonical_nodes_committed', $1::timestamptz, $1::timestamptz
FROM ingestion_scopes
WHERE active_generation_id LIKE 'gen-scaled-%'`, now); err != nil {
		t.Fatalf("seed scaled committed phases: %v", err)
	}

	// Seed 2,000 active committed endpoints: 600 AWS ALBs + 400 AWS CloudFront + 1,000 GCP ForwardingRules.
	if _, err := tx.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'f-sc-alb-' || i,
       'aws:12303scaled' || lpad(((i - 1) % 20 + 1)::text, 2, '0') || ':us-east-1:net',
       'gen-scaled-aws-' || ((i - 1) % 20 + 1),
       'aws_resource', fact_domain_family('aws_resource'), 'sc-alb-' || i, 'aws', 'sc-alb-' || i, $1::timestamptz, $1::timestamptz, FALSE,
       jsonb_build_object(
           'resource_type', 'aws_elbv2_load_balancer',
           'arn', 'arn:aws:elasticloadbalancing:us-east-1:12303scaled:loadbalancer/app/scaled-alb-' || i,
           'resource_id', 'arn:aws:elasticloadbalancing:us-east-1:12303scaled:loadbalancer/app/scaled-alb-' || i,
           'attributes', jsonb_build_object('dns_name', 'scaled-alb-' || i || '.us-east-1.elb.amazonaws.com', 'security_groups', jsonb_build_array('sg-scaled-' || i))
       )
FROM generate_series(1, 600) AS i
UNION ALL
SELECT 'f-sc-cf-' || i,
       'aws:12303scaled' || lpad(((i - 1) % 20 + 1)::text, 2, '0') || ':us-east-1:net',
       'gen-scaled-aws-' || ((i - 1) % 20 + 1),
       'aws_resource', fact_domain_family('aws_resource'), 'sc-cf-' || i, 'aws', 'sc-cf-' || i, $1::timestamptz, $1::timestamptz, FALSE,
       jsonb_build_object('resource_type', 'aws_cloudfront_distribution', 'arn', 'arn:aws:cloudfront::12303scaled:distribution/ESC' || i)
FROM generate_series(1, 400) AS i
UNION ALL
SELECT 'f-sc-gcp-' || i,
       'gcp:12303scaled-proj-' || lpad(((i - 1) % 10 + 1)::text, 2, '0'),
       'gen-scaled-gcp-' || ((i - 1) % 10 + 1),
       'gcp_cloud_resource', fact_domain_family('gcp_cloud_resource'), 'sc-gcp-' || i, 'gcp', 'sc-gcp-' || i, $1::timestamptz, $1::timestamptz, FALSE,
       jsonb_build_object(
           'asset_type', CASE WHEN i % 2 = 0 THEN 'compute.googleapis.com/ForwardingRule' ELSE 'compute.googleapis.com/GlobalForwardingRule' END,
           'name', '//compute.googleapis.com/projects/p/global/forwardingRules/fr-' || i
       )
FROM generate_series(1, 1000) AS i`, now); err != nil {
		t.Fatalf("seed 2,000 scaled origin endpoints: %v", err)
	}

	// Seed 1,600 Step 2a matching listeners/SG ingress rules + 600 Step 2b matching ALB rules.
	if _, err := tx.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'f-sc-list-' || i,
       'aws:12303scaled' || lpad(((i - 1) % 20 + 1)::text, 2, '0') || ':us-east-1:net',
       'gen-scaled-aws-' || ((i - 1) % 20 + 1),
       'aws_resource', fact_domain_family('aws_resource'), 'sc-list-' || i, 'aws', 'sc-list-' || i, $1::timestamptz, $1::timestamptz, FALSE,
       jsonb_build_object(
           'resource_type', 'aws_elbv2_listener',
           'arn', 'arn:aws:elasticloadbalancing:us-east-1:12303scaled:listener/app/scaled-alb-' || i || '/443',
           'resource_id', 'arn:aws:elasticloadbalancing:us-east-1:12303scaled:listener/app/scaled-alb-' || i || '/443',
           'attributes', jsonb_build_object('load_balancer_arn', 'arn:aws:elasticloadbalancing:us-east-1:12303scaled:loadbalancer/app/scaled-alb-' || i)
       )
FROM generate_series(1, 600) AS i
UNION ALL
SELECT 'f-sc-sgr-' || i,
       'aws:12303scaled' || lpad(((i - 1) % 20 + 1)::text, 2, '0') || ':us-east-1:net',
       'gen-scaled-aws-' || ((i - 1) % 20 + 1),
       'aws_security_group_rule', fact_domain_family('aws_security_group_rule'), 'sc-sgr-' || i, 'aws', 'sc-sgr-' || i, $1::timestamptz, $1::timestamptz, FALSE,
       jsonb_build_object('group_id', 'sg-scaled-' || i, 'direction', 'ingress', 'source_kind', 'cidr_ipv4', 'source_value', '103.21.244.0/22')
FROM generate_series(1, 600) AS i
UNION ALL
SELECT 'f-sc-ec2sg-' || i,
       'aws:12303scaled' || lpad(((i - 1) % 20 + 1)::text, 2, '0') || ':us-east-1:net',
       'gen-scaled-aws-' || ((i - 1) % 20 + 1),
       'aws_resource', fact_domain_family('aws_resource'), 'sc-ec2sg-' || i, 'aws', 'sc-ec2sg-' || i, $1::timestamptz, $1::timestamptz, FALSE,
       jsonb_build_object('resource_type', 'aws_ec2_security_group_rule', 'attributes', jsonb_build_object('group_id', 'sg-scaled-' || i, 'is_egress', 'false', 'cidr_ipv4', '173.245.48.0/20'))
FROM generate_series(1, 400) AS i
UNION ALL
SELECT 'f-sc-rule-' || i,
       'aws:12303scaled' || lpad(((i - 1) % 20 + 1)::text, 2, '0') || ':us-east-1:net',
       'gen-scaled-aws-' || ((i - 1) % 20 + 1),
       'aws_resource', fact_domain_family('aws_resource'), 'sc-rule-' || i, 'aws', 'sc-rule-' || i, $1::timestamptz, $1::timestamptz, FALSE,
       jsonb_build_object('resource_type', 'aws_elbv2_rule', 'attributes', jsonb_build_object('listener_arn', 'arn:aws:elasticloadbalancing:us-east-1:12303scaled:listener/app/scaled-alb-' || i || '/443', 'priority', '1'))
FROM generate_series(1, 600) AS i`, now); err != nil {
		t.Fatalf("seed scaled listener/SG/rule facts: %v", err)
	}

	// Seed 3,500+ decoys across non-origin types, egress rules, unmatched listener rules,
	// superseded generations, tombstones, uncommitted scopes, and inactive scopes.
	if _, err := tx.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'f-dec-ec2-' || i,
       'aws:12303scaled' || lpad(((i - 1) % 20 + 1)::text, 2, '0') || ':us-east-1:net',
       'gen-scaled-aws-' || ((i - 1) % 20 + 1),
       'aws_resource', fact_domain_family('aws_resource'), 'dec-ec2-' || i, 'aws', 'dec-ec2-' || i, $1::timestamptz, $1::timestamptz, FALSE,
       jsonb_build_object('resource_type', 'aws_ec2_instance', 'resource_id', 'i-dec-' || i)
FROM generate_series(1, 1000) AS i
UNION ALL
SELECT 'f-dec-gcpsub-' || i,
       'gcp:12303scaled-proj-' || lpad(((i - 1) % 10 + 1)::text, 2, '0'),
       'gen-scaled-gcp-' || ((i - 1) % 10 + 1),
       'gcp_cloud_resource', fact_domain_family('gcp_cloud_resource'), 'dec-gcpsub-' || i, 'gcp', 'dec-gcpsub-' || i, $1::timestamptz, $1::timestamptz, FALSE,
       jsonb_build_object('asset_type', 'compute.googleapis.com/Subnetwork', 'name', 'sub-' || i)
FROM generate_series(1, 500) AS i
UNION ALL
SELECT 'f-dec-sup-' || i,
       'aws:12303scaled' || lpad(((i - 1) % 20 + 1)::text, 2, '0') || ':us-east-1:net',
       'gen-sup-aws-' || ((i - 1) % 20 + 1),
       'aws_resource', fact_domain_family('aws_resource'), 'dec-sup-' || i, 'aws', 'dec-sup-' || i, $1::timestamptz, $1::timestamptz, FALSE,
       jsonb_build_object('resource_type', 'aws_elbv2_load_balancer', 'arn', 'arn:aws:elasticloadbalancing:us-east-1:12303scaled:loadbalancer/app/sup-' || i)
FROM generate_series(1, 500) AS i
UNION ALL
SELECT 'f-dec-tomb-' || i,
       'aws:12303scaled' || lpad(((i - 1) % 20 + 1)::text, 2, '0') || ':us-east-1:net',
       'gen-scaled-aws-' || ((i - 1) % 20 + 1),
       'aws_resource', fact_domain_family('aws_resource'), 'dec-tomb-' || i, 'aws', 'dec-tomb-' || i, $1::timestamptz, $1::timestamptz, TRUE,
       jsonb_build_object('resource_type', 'aws_elbv2_load_balancer', 'arn', 'arn:aws:elasticloadbalancing:us-east-1:12303scaled:loadbalancer/app/tomb-' || i)
FROM generate_series(1, 300) AS i
UNION ALL
SELECT 'f-dec-pend-' || i,
       'aws:12303decoypending:us-east-1:net',
       'gen-decoy-pending',
       'aws_resource', fact_domain_family('aws_resource'), 'dec-pend-' || i, 'aws', 'dec-pend-' || i, $1::timestamptz, $1::timestamptz, FALSE,
       jsonb_build_object('resource_type', 'aws_elbv2_load_balancer', 'arn', 'arn:aws:elasticloadbalancing:us-east-1:12303decoypending:loadbalancer/app/p-' || i)
FROM generate_series(1, 200) AS i
UNION ALL
SELECT 'f-dec-egress-' || i,
       'aws:12303scaled' || lpad(((i - 1) % 20 + 1)::text, 2, '0') || ':us-east-1:net',
       'gen-scaled-aws-' || ((i - 1) % 20 + 1),
       'aws_resource', fact_domain_family('aws_resource'), 'dec-egr-' || i, 'aws', 'dec-egr-' || i, $1::timestamptz, $1::timestamptz, FALSE,
       jsonb_build_object('resource_type', 'aws_ec2_security_group_rule', 'attributes', jsonb_build_object('group_id', 'sg-scaled-' || i, 'is_egress', 'true', 'cidr_ipv4', '0.0.0.0/0'))
FROM generate_series(1, 400) AS i
UNION ALL
SELECT 'f-dec-rule-' || i,
       'aws:12303scaled' || lpad(((i - 1) % 20 + 1)::text, 2, '0') || ':us-east-1:net',
       'gen-scaled-aws-' || ((i - 1) % 20 + 1),
       'aws_resource', fact_domain_family('aws_resource'), 'dec-rule-' || i, 'aws', 'dec-rule-' || i, $1::timestamptz, $1::timestamptz, FALSE,
       jsonb_build_object('resource_type', 'aws_elbv2_rule', 'attributes', jsonb_build_object('listener_arn', 'arn:aws:elasticloadbalancing:us-east-1:12303scaled:listener/app/unmatched-' || i || '/443', 'priority', '1'))
FROM generate_series(1, 200) AS i
UNION ALL
SELECT 'f-dec-inact-' || i,
       'aws:12303decoyinact:us-east-1:net',
       'gen-decoy-inact',
       'aws_resource', fact_domain_family('aws_resource'), 'dec-inact-' || i, 'aws', 'dec-inact-' || i, $1::timestamptz, $1::timestamptz, FALSE,
       jsonb_build_object('resource_type', 'aws_elbv2_load_balancer', 'arn', 'arn:aws:elasticloadbalancing:us-east-1:12303decoyinact:loadbalancer/app/inact-' || i)
FROM generate_series(1, 400) AS i`, now); err != nil {
		t.Fatalf("seed scaled decoy facts: %v", err)
	}

	if err := tx.Commit(); err != nil {
		t.Fatalf("commit scaled cloudflare origin corpus: %v", err)
	}
	mustExecCFSQL(ctx, t, db, "ANALYZE scaled cloudflare origin corpus", `ANALYZE`)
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

	// Verify all three UIDs landed in reducer_cloud_resource_identity and are returned alive by LiveAdmissionCloudUIDsForScope.
	alive, err := postgres.LiveAdmissionCloudUIDsForScope(ctx, postgres.SQLDB{DB: db}, postgres.CloudAdmissionDrainFilter{}, []string{sharedUID, accessUID, logpushUID, deadUID})
	if err != nil {
		t.Fatalf("LiveAdmissionCloudUIDsForScope() error = %v", err)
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
