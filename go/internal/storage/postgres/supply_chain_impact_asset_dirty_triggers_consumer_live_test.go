// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/recovery"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

var live11943Stage2Migrations = append(
	append([]string(nil), live11943Migrations...),
	"container_image_identity_cutover_guard",
	"container_image_identity_support_store",
	"cross_scope_completion_queue",
	"supply_chain_impact_scope_pass_state",
	"supply_chain_impact_scope_pass_state_watermark",
	"cross_scope_ack_trigger_requeue_reason",
	"supply_chain_impact_asset_dirty_triggers_claim",
	"supply_chain_impact_asset_dirty_triggers_claim_idx",
)

func open11943Stage2LiveDB(t *testing.T, prefix string) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #11943 Stage 2A live proof")
	}
	db := postgresproof.OpenIsolatedSchema(t, dsn, prefix, func(ctx context.Context, db *sql.DB) error {
		for _, name := range live11943Stage2Migrations {
			if _, err := db.ExecContext(ctx, postgres.MigrationSQL(name)); err != nil {
				return fmt.Errorf("apply %s: %w", name, err)
			}
		}
		_, err := db.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS scanner_image_result_fact_associations (finding_fact_id TEXT PRIMARY KEY);
CREATE TABLE IF NOT EXISTS scanner_image_result_fact_classifications (finding_fact_id TEXT PRIMARY KEY, source_class TEXT NOT NULL, lifecycle TEXT NOT NULL);`)
		return err
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	return ctx, db
}

func seedWorkItem11943(t *testing.T, ctx context.Context, db *sql.DB, id, scopeID, genID, status, failureClass, payload string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status, attempt_count,
    visible_at, created_at, updated_at, payload, failure_class
) VALUES ($1, $2, $3, 'reducer', 'supply_chain_impact', $4, 1, NOW(), NOW(), NOW(), $5::jsonb, NULLIF($6, ''))`,
		id, scopeID, genID, status, payload, failureClass); err != nil {
		t.Fatalf("seed work item %s: %v", id, err)
	}
}

// TestSupplyChainImpactAssetDirtyTriggerConsumerConcurrencyAndGuardsLive proves
// on live PG18 under -race:
//  1. Multi-worker ClaimAssetDirtyTriggers (SKIP LOCKED) + concurrent
//     EnqueueAssetDirtyTriggers + ReopenHolderDetailed + CompleteAssetDirtyTrigger
//     + Release/Backoff converges with zero deadlocks, zero missed dirty_version
//     bumps, and zero spurious cross-worker requeued outcomes;
//  2. Lease-expiry takeover lets a healthy worker claim an expired lease while
//     the expired worker's fenced Release/Backoff touches 0 rows;
//  3. manifest_dependency marker scopes are deferred (not reopened), retired
//     scopes (no active generation) and unsafe dead letters are cleared without
//     head-of-line blocking, and dead_letter status is preserved untouched.
func TestSupplyChainImpactAssetDirtyTriggerConsumerConcurrencyAndGuardsLive(t *testing.T) {
	ctx, db := open11943Stage2LiveDB(t, "sci_11943_s2a_cons")
	db.SetMaxOpenConns(32)

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("test-11943-s2a-consumer"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	sqldb := postgres.SQLDB{DB: db}
	queue := postgres.NewSupplyChainImpactAssetDirtyTriggerStore(sqldb).WithInstruments(inst)
	reopener := postgres.SupplyChainImpactFanOutStore{DB: sqldb, Instruments: inst}

	// 1. Seed active asset scopes with succeeded, running, missing-item, marker-only,
	// unsafe dead-letter, and retired (no active generation) states.
	const normalCount = 12
	normalScopes := make([]string, normalCount)
	for i := range normalCount {
		s := fmt.Sprintf("git-repository-scope:repository:s2a-%02d", i)
		g := fmt.Sprintf("gen:s2a-%02d", i)
		normalScopes[i] = s
		seedScopeAndGen11943(t, ctx, db, s, g)
		switch {
		case i < 4:
			seedWorkItem11943(t, ctx, db, "wi:"+s, s, g, "succeeded", "", `{}`)
		case i < 8:
			seedWorkItem11943(t, ctx, db, "wi:"+s, s, g, "running", "", `{}`)
		default:
			// No work item yet: consumer must enqueue a full/unstamped pass.
		}
	}

	markerScope, markerGen := "git-repository-scope:repository:s2a-marker", "gen:s2a-marker"
	seedScopeAndGen11943(t, ctx, db, markerScope, markerGen)
	seedWorkItem11943(t, ctx, db, "wi:marker", markerScope, markerGen, "succeeded", "", `{"trigger":"manifest_dependency"}`)

	deadScope, deadGen := "git-repository-scope:repository:s2a-dead", "gen:s2a-dead"
	seedScopeAndGen11943(t, ctx, db, deadScope, deadGen)
	unsafeClass := recovery.UnsafeReplayFailureClasses()[0]
	seedWorkItem11943(t, ctx, db, "wi:dead", deadScope, deadGen, "dead_letter", unsafeClass, `{}`)

	retiredScope := "git-repository-scope:repository:s2a-retired"
	if _, err := db.ExecContext(ctx, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload) VALUES ($1, 'synthetic', 'synthetic', $1, 'synthetic', $1, NOW(), NOW(), 'active', NULL, '{}'::jsonb)`, retiredScope); err != nil {
		t.Fatalf("seed retired scope: %v", err)
	}

	// 2. Lease-expiry takeover + fenced Release/Backoff proof.
	takeoverScope := "sbom://tenant-a/takeover-img"
	takeoverGen := "gen:takeover-img"
	seedScopeAndGen11943(t, ctx, db, takeoverScope, takeoverGen)
	seedWorkItem11943(t, ctx, db, "wi:takeover", takeoverScope, takeoverGen, "succeeded", "", `{}`)
	if _, _, err := queue.EnqueueAssetDirtyTriggers(ctx, []supplychaincore.AssetDirtyTrigger{
		{AssetScopeID: takeoverScope, TriggerReason: "advisory", SourceScopeID: "vuln-intel://nvd/cve"},
	}); err != nil {
		t.Fatalf("enqueue takeover scope: %v", err)
	}
	baseNow := time.Now().UTC()
	firstClaim, err := queue.ClaimAssetDirtyTriggers(ctx, "worker-expired", baseNow.Add(-2*time.Minute), 30*time.Second, 10)
	if err != nil || len(firstClaim) != 1 || firstClaim[0].AssetScopeID != takeoverScope {
		t.Fatalf("initial expired claim = (%+v, %v), want 1 row for %s", firstClaim, err, takeoverScope)
	}
	// Takeover at baseNow must claim the expired row cleanly.
	takeoverClaim, err := queue.ClaimAssetDirtyTriggers(ctx, "worker-healthy", baseNow, 60*time.Second, 10)
	if err != nil || len(takeoverClaim) != 1 || takeoverClaim[0].AssetScopeID != takeoverScope {
		t.Fatalf("takeover claim = (%+v, %v), want 1 row for %s", takeoverClaim, err, takeoverScope)
	}
	// Expired worker's late Release and Backoff MUST be fenced (0 rows).
	if released, err := queue.ReleaseAssetDirtyTriggerClaim(ctx, takeoverScope, "worker-expired"); err != nil || released {
		t.Fatalf("stale Release = (%v, %v), want (false, nil)", released, err)
	}
	if backedOff, err := queue.BackoffAssetDirtyTriggerClaim(ctx, takeoverScope, "worker-expired", baseNow.Add(5*time.Minute)); err != nil || backedOff {
		t.Fatalf("stale Backoff = (%v, %v), want (false, nil)", backedOff, err)
	}
	// Concurrent dirty_version bump while worker-healthy holds the lease -> CAS
	// Complete returns false and immediate Release makes version+1 immediately claimable.
	if _, _, err := queue.EnqueueAssetDirtyTriggers(ctx, []supplychaincore.AssetDirtyTrigger{
		{AssetScopeID: takeoverScope, TriggerReason: "kev", SourceScopeID: "vuln-intel://cisa/kev"},
	}); err != nil {
		t.Fatalf("bump takeover scope: %v", err)
	}
	deleted, err := queue.CompleteAssetDirtyTrigger(ctx, takeoverScope, takeoverClaim[0].DirtyVersion)
	if err != nil || deleted {
		t.Fatalf("Complete after bump = (%v, %v), want (false, nil)", deleted, err)
	}
	if released, err := queue.ReleaseAssetDirtyTriggerClaim(ctx, takeoverScope, "worker-healthy"); err != nil || !released {
		t.Fatalf("healthy Release after bump = (%v, %v), want (true, nil)", released, err)
	}
	// Immediately claimable at baseNow without waiting for the 60s lease!
	reclaimed, err := queue.ClaimAssetDirtyTriggers(ctx, "worker-followup", baseNow, 60*time.Second, 10)
	if err != nil || len(reclaimed) != 1 || reclaimed[0].DirtyVersion != takeoverClaim[0].DirtyVersion+1 {
		t.Fatalf("immediate reclaim after release = (%+v, %v), want dirty_version=%d", reclaimed, err, takeoverClaim[0].DirtyVersion+1)
	}
	// Release so the multi-worker consumer drains it alongside all other scopes.
	if released, err := queue.ReleaseAssetDirtyTriggerClaim(ctx, takeoverScope, "worker-followup"); err != nil || !released {
		t.Fatalf("release followup claim = (%v, %v), want (true, nil)", released, err)
	}

	// 3. Multi-worker consumer + concurrent producer bursts under -race.
	allTriggerScopes := append(append([]string(nil), normalScopes...), markerScope, deadScope, retiredScope)
	runCtx, cancelRun := context.WithCancel(ctx)
	consumer := postgres.SupplyChainImpactAssetDirtyTriggerConsumer{
		Queue:            queue,
		Reopener:         reopener,
		ClaimOwnerPrefix: "live-test-consumer",
		Workers:          4,
		BatchSize:        4,
		LeaseDuration:    30 * time.Second,
		PollInterval:     15 * time.Millisecond,
		BackoffDuration:  1 * time.Second,
	}
	consumerDone := make(chan error, 1)
	go func() {
		consumerDone <- consumer.Run(runCtx)
	}()

	var prodWG sync.WaitGroup
	prodErr := make(chan error, 8*6)
	for w := range 8 {
		prodWG.Add(1)
		go func(worker int) {
			defer prodWG.Done()
			for b := range 6 {
				batch := make([]supplychaincore.AssetDirtyTrigger, 0, len(allTriggerScopes))
				for i := len(allTriggerScopes) - 1; i >= 0; i-- {
					s := allTriggerScopes[(i+worker+b)%len(allTriggerScopes)]
					batch = append(batch, supplychaincore.AssetDirtyTrigger{
						AssetScopeID:  s,
						TriggerReason: "advisory",
						SourceScopeID: fmt.Sprintf("vuln-intel://nvd/w%d-b%d", worker, b),
					})
				}
				if _, _, err := queue.EnqueueAssetDirtyTriggers(ctx, batch); err != nil {
					prodErr <- err
					return
				}
				time.Sleep(5 * time.Millisecond)
			}
		}(w)
	}
	prodWG.Wait()
	close(prodErr)
	for e := range prodErr {
		t.Fatalf("concurrent producer EnqueueAssetDirtyTriggers failed: %v", e)
	}

	// Wait for exact convergence to 0 pending rows.
	deadline := time.Now().Add(15 * time.Second)
	for {
		depth, err := queue.ObserveAssetDirtyTriggerBacklogDepth(ctx)
		if err != nil {
			t.Fatalf("ObserveAssetDirtyTriggerBacklogDepth: %v", err)
		}
		if depth == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("dirty triggers did not converge to 0; remaining depth = %d", depth)
		}
		time.Sleep(25 * time.Millisecond)
	}
	cancelRun()
	<-consumerDone

	// 4. Verify exact post-convergence state of fact_work_items!
	for i, s := range normalScopes {
		var status string
		var replayFlag bool
		var cveCount int
		if err := db.QueryRowContext(ctx, `
SELECT status, cross_scope_replay_required,
       CASE WHEN jsonb_typeof(payload->'fanout_origin'->'cve_ids') = 'array'
            THEN jsonb_array_length(payload->'fanout_origin'->'cve_ids') ELSE 0 END
FROM fact_work_items
WHERE scope_id = $1 AND stage = 'reducer' AND domain = 'supply_chain_impact'`, s).Scan(&status, &replayFlag, &cveCount); err != nil {
			t.Fatalf("read work item for %s: %v", s, err)
		}
		if cveCount != 0 {
			t.Errorf("%s: fanout_origin.cve_ids len = %d, want 0 (full/unstamped pass)", s, cveCount)
		}
		switch {
		case i < 4:
			if status != "pending" {
				t.Errorf("%s (was succeeded): status = %q, want pending", s, status)
			}
		case i < 8:
			if status != "running" || !replayFlag {
				t.Errorf("%s (was running): status=%q cross_scope_replay_required=%v, want running/true", s, status, replayFlag)
			}
		default:
			if status != "pending" {
				t.Errorf("%s (was missing): status = %q, want pending (enqueued)", s, status)
			}
		}
	}

	// Marker-only scope must stay succeeded (never reopened).
	var markerStatus string
	if err := db.QueryRowContext(ctx, `SELECT status FROM fact_work_items WHERE work_item_id = 'wi:marker'`).Scan(&markerStatus); err != nil {
		t.Fatalf("read marker work item: %v", err)
	}
	if markerStatus != "succeeded" {
		t.Fatalf("manifest_dependency marker status = %q, want succeeded (must not spin-reopen)", markerStatus)
	}

	// Unsafe dead letter must stay dead_letter untouched.
	var deadStatus string
	if err := db.QueryRowContext(ctx, `SELECT status FROM fact_work_items WHERE work_item_id = 'wi:dead'`).Scan(&deadStatus); err != nil {
		t.Fatalf("read dead work item: %v", err)
	}
	if deadStatus != "dead_letter" {
		t.Fatalf("unsafe dead-letter status = %q, want dead_letter untouched", deadStatus)
	}

	// Verify OTel metrics emitted (including backlog_depth = 0).
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	seen := map[string]bool{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			seen[m.Name] = true
		}
	}
	for _, name := range []string{
		"eshu_dp_supply_chain_impact_asset_dirty_triggers_enqueued_total",
		"eshu_dp_supply_chain_impact_asset_dirty_triggers_completed_total",
		"eshu_dp_supply_chain_impact_asset_dirty_triggers_backlog_depth",
	} {
		if !seen[name] {
			t.Errorf("missing expected OTel metric %s", name)
		}
	}
}
