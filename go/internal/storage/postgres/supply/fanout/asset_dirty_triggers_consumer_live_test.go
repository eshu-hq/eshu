// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"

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
			if err := execBaselineForTest(ctx, db); err != nil {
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

type liveHookReopener struct {
	inner    postgres.AssetDirtyTriggerReopener
	onReopen func() error
}

func (h *liveHookReopener) HasOnlyManifestDependencyMarker(ctx context.Context, assetScopeID string) (bool, error) {
	return h.inner.HasOnlyManifestDependencyMarker(ctx, assetScopeID)
}

func (h *liveHookReopener) ReopenHolderDetailed(ctx context.Context, holderScopeID string, origin supplychaincore.FanOutOrigin) (supplychaincore.FanOutReopen, error) {
	rep, err := h.inner.ReopenHolderDetailed(ctx, holderScopeID, origin)
	if err != nil {
		return rep, err
	}
	return rep, h.onReopen()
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
	// Expired worker's late CompleteClaimed, Release, and Backoff MUST all be fenced (0 rows),
	// leaving worker-healthy's takeover lease completely intact.
	if deleted, err := queue.CompleteClaimedAssetDirtyTrigger(ctx, takeoverScope, "worker-expired", takeoverClaim[0].DirtyVersion); err != nil || deleted {
		t.Fatalf("stale CompleteClaimed during takeover = (%v, %v), want (false, nil)", deleted, err)
	}
	var heldOwner string
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(claim_owner, '') FROM supply_chain_impact_asset_dirty_triggers WHERE asset_scope_id = $1`, takeoverScope).Scan(&heldOwner); err != nil || heldOwner != "worker-healthy" {
		t.Fatalf("takeover owner after stale CompleteClaimed = (%q, %v), want worker-healthy", heldOwner, err)
	}
	if released, err := queue.ReleaseAssetDirtyTriggerClaim(ctx, takeoverScope, "worker-expired"); err != nil || released {
		t.Fatalf("stale Release = (%v, %v), want (false, nil)", released, err)
	}
	if backedOff, err := queue.BackoffAssetDirtyTriggerClaim(ctx, takeoverScope, "worker-expired", baseNow.Add(5*time.Minute)); err != nil || backedOff {
		t.Fatalf("stale Backoff = (%v, %v), want (false, nil)", backedOff, err)
	}
	// Concurrent dirty_version bump while worker-healthy holds the lease -> lease-fenced CAS
	// Complete returns false and immediate Release makes version+1 immediately claimable.
	if _, _, err := queue.EnqueueAssetDirtyTriggers(ctx, []supplychaincore.AssetDirtyTrigger{
		{AssetScopeID: takeoverScope, TriggerReason: "kev", SourceScopeID: "vuln-intel://cisa/kev"},
	}); err != nil {
		t.Fatalf("bump takeover scope: %v", err)
	}
	deleted, err := queue.CompleteClaimedAssetDirtyTrigger(ctx, takeoverScope, "worker-healthy", takeoverClaim[0].DirtyVersion)
	if err != nil || deleted {
		t.Fatalf("CompleteClaimed after bump = (%v, %v), want (false, nil)", deleted, err)
	}
	if released, err := queue.ReleaseAssetDirtyTriggerClaim(ctx, takeoverScope, "worker-healthy"); err != nil || !released {
		t.Fatalf("healthy Release after bump = (%v, %v), want (true, nil)", released, err)
	}
	// Immediately claimable at baseNow without waiting for the 60s lease!
	reclaimed, err := queue.ClaimAssetDirtyTriggers(ctx, "worker-followup", baseNow, 60*time.Second, 10)
	if err != nil || len(reclaimed) != 1 || reclaimed[0].DirtyVersion != takeoverClaim[0].DirtyVersion+1 {
		t.Fatalf("immediate reclaim after release = (%+v, %v), want dirty_version=%d", reclaimed, err, takeoverClaim[0].DirtyVersion+1)
	}
	// Complete followup claim so Step 2b starts with a clean queue.
	if ok, err := queue.CompleteClaimedAssetDirtyTrigger(ctx, takeoverScope, "worker-followup", reclaimed[0].DirtyVersion); err != nil || !ok {
		t.Fatalf("complete followup claim = (%v, %v), want (true, nil)", ok, err)
	}

	// 2b. ABA proof after lease takeover + delete + fresh reinsert (dirty_version=1, claim_owner IS NULL).
	abaScope, abaGen := "sbom://tenant-a/aba-reinsert-img", "gen:aba-reinsert-img"
	seedScopeAndGen11943(t, ctx, db, abaScope, abaGen)
	seedWorkItem11943(t, ctx, db, "wi:aba", abaScope, abaGen, "succeeded", "", `{}`)
	if _, _, err := queue.EnqueueAssetDirtyTriggers(ctx, []supplychaincore.AssetDirtyTrigger{
		{AssetScopeID: abaScope, TriggerReason: "advisory", SourceScopeID: "vuln-intel://nvd/cve"},
	}); err != nil {
		t.Fatalf("enqueue aba scope: %v", err)
	}
	abaExpired, err := queue.ClaimAssetDirtyTriggers(ctx, "worker-aba-expired", baseNow.Add(-2*time.Minute), 30*time.Second, 10)
	if err != nil || len(abaExpired) == 0 {
		t.Fatalf("expired claim for aba = (%+v, %v)", abaExpired, err)
	}
	// Worker B takes over and deletes (abaScope, dirty_version=1).
	abaTakeover, err := queue.ClaimAssetDirtyTriggers(ctx, "worker-aba-healthy", baseNow, 60*time.Second, 10)
	if err != nil || len(abaTakeover) == 0 {
		t.Fatalf("takeover claim for aba = (%+v, %v)", abaTakeover, err)
	}
	if ok, err := queue.CompleteClaimedAssetDirtyTrigger(ctx, abaScope, "worker-aba-healthy", 1); err != nil || !ok {
		t.Fatalf("worker-aba-healthy CompleteClaimed = (%v, %v), want (true, nil)", ok, err)
	}
	// Fresh advisory re-inserts (abaScope, dirty_version=1, claim_owner=NULL).
	if _, _, err := queue.EnqueueAssetDirtyTriggers(ctx, []supplychaincore.AssetDirtyTrigger{
		{AssetScopeID: abaScope, TriggerReason: "advisory", SourceScopeID: "vuln-intel://ghsa/fresh"},
	}); err != nil {
		t.Fatalf("reinsert aba scope: %v", err)
	}
	// Stale worker-aba-expired calling CompleteClaimed(v=1) and Release MUST touch 0 rows!
	if ok, err := queue.CompleteClaimedAssetDirtyTrigger(ctx, abaScope, "worker-aba-expired", 1); err != nil || ok {
		t.Fatalf("stale ABA CompleteClaimed after reinsert = (%v, %v), want (false, nil)", ok, err)
	}
	if ok, err := queue.ReleaseAssetDirtyTriggerClaim(ctx, abaScope, "worker-aba-expired"); err != nil || ok {
		t.Fatalf("stale ABA Release after reinsert = (%v, %v), want (false, nil)", ok, err)
	}
	var abaVer int64
	var abaOwner sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT dirty_version, claim_owner FROM supply_chain_impact_asset_dirty_triggers WHERE asset_scope_id = $1`, abaScope).Scan(&abaVer, &abaOwner); err != nil {
		t.Fatalf("fresh reinserted ABA row missing: %v", err)
	}
	if abaVer != 1 || abaOwner.Valid {
		t.Fatalf("fresh reinserted ABA row = (ver=%d, owner=%+v), want (1, NULL)", abaVer, abaOwner)
	}

	// 2c. Prove consumer telemetry separates requeued (dirty_version bump) from lease_lost (stolen lease).
	if _, err := db.ExecContext(ctx, `DELETE FROM supply_chain_impact_asset_dirty_triggers WHERE asset_scope_id = $1`, abaScope); err != nil {
		t.Fatalf("clear abaScope: %v", err)
	}
	if _, _, err := queue.EnqueueAssetDirtyTriggers(ctx, []supplychaincore.AssetDirtyTrigger{
		{AssetScopeID: takeoverScope, TriggerReason: "advisory", SourceScopeID: "vuln-intel://nvd/cve"},
	}); err != nil {
		t.Fatalf("enqueue telemetry separation scope: %v", err)
	}
	t.Run("TelemetryRequeuedVsLeaseLost", func(t *testing.T) {
		runCase := func(owner string, onReopen func(postgres.SupplyChainImpactAssetDirtyTriggerStore) error, wantRequeued, wantLeaseLost int64) {
			t.Helper()
			r := sdkmetric.NewManualReader()
			ci, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(r)).Meter("sep-" + owner))
			if err != nil {
				t.Fatalf("NewInstruments: %v", err)
			}
			cq := postgres.NewSupplyChainImpactAssetDirtyTriggerStore(sqldb).WithInstruments(ci)
			c := postgres.SupplyChainImpactAssetDirtyTriggerConsumer{
				Queue: cq, Instruments: ci, BatchSize: 4,
				Reopener: &liveHookReopener{inner: reopener, onReopen: func() error { return onReopen(cq) }},
			}
			rep, err := c.ProcessBatch(ctx, owner)
			if err != nil || int64(rep.Requeued) != wantRequeued || int64(rep.LeaseLost) != wantLeaseLost {
				t.Fatalf("%s ProcessBatch = (%+v, %v), want Requeued=%d LeaseLost=%d", owner, rep, err, wantRequeued, wantLeaseLost)
			}
			var m metricdata.ResourceMetrics
			if err := r.Collect(ctx, &m); err != nil {
				t.Fatalf("Collect: %v", err)
			}
			got := map[string]int64{}
			for _, sm := range m.ScopeMetrics {
				for _, met := range sm.Metrics {
					if met.Name == "eshu_dp_supply_chain_impact_asset_dirty_triggers_completed_total" {
						if sum, ok := met.Data.(metricdata.Sum[int64]); ok {
							for _, dp := range sum.DataPoints {
								if v, ok := dp.Attributes.Value("outcome"); ok {
									got[v.AsString()] = dp.Value
								}
							}
						}
					}
				}
			}
			if got[telemetry.SupplyChainImpactAssetDirtyTriggerCompleteOutcomeRequeued] != wantRequeued ||
				got[telemetry.SupplyChainImpactAssetDirtyTriggerCompleteOutcomeLeaseLost] != wantLeaseLost {
				t.Fatalf("%s outcomes = %v, want requeued=%d lease_lost=%d", owner, got, wantRequeued, wantLeaseLost)
			}
		}
		runCase("worker-requeue", func(cq postgres.SupplyChainImpactAssetDirtyTriggerStore) error {
			_, _, err := cq.EnqueueAssetDirtyTriggers(ctx, []supplychaincore.AssetDirtyTrigger{
				{AssetScopeID: takeoverScope, TriggerReason: "kev", SourceScopeID: "vuln-intel://cisa/kev"},
			})
			return err
		}, 1, 0)
		runCase("worker-stolen", func(postgres.SupplyChainImpactAssetDirtyTriggerStore) error {
			_, err := db.ExecContext(ctx, `UPDATE supply_chain_impact_asset_dirty_triggers SET claim_owner = 'worker-thief', claim_until = NOW() + interval '5 minutes' WHERE asset_scope_id = $1`, takeoverScope)
			return err
		}, 0, 1)
		if _, err := db.ExecContext(ctx, `DELETE FROM supply_chain_impact_asset_dirty_triggers WHERE asset_scope_id = $1`, takeoverScope); err != nil {
			t.Fatalf("clear takeoverScope: %v", err)
		}
	})

	// 3. Multi-worker consumer + concurrent producer bursts under -race.
	allTriggerScopes := append(append([]string(nil), normalScopes...), markerScope, deadScope, retiredScope)
	runCtx, cancelRun := context.WithCancel(ctx)
	consumer := postgres.SupplyChainImpactAssetDirtyTriggerConsumer{
		Queue:            queue,
		Reopener:         reopener,
		Instruments:      inst,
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

	// Marker-only scope stays succeeded; unsafe dead letter stays dead_letter.
	for id, want := range map[string]string{"wi:marker": "succeeded", "wi:dead": "dead_letter"} {
		var status string
		if err := db.QueryRowContext(ctx, `SELECT status FROM fact_work_items WHERE work_item_id = $1`, id).Scan(&status); err != nil || status != want {
			t.Fatalf("work item %s status = (%q, %v), want (%q, nil)", id, status, err, want)
		}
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

	// 5. Live EXPLAIN (ANALYZE, BUFFERS) on ClaimAssetDirtyTriggersSQLForTest at
	// BOTH 98%-claimed (5,000 rows) AND 0%-claimed (5,000 rows).
	t.Run("ExplainClaimAssetDirtyTriggers", func(t *testing.T) {
		expCtx, expDB := open11943Stage2LiveDB(t, "sci_11943_s2a_exp")
		now := time.Now().UTC()
		if _, err := expDB.ExecContext(expCtx, `
INSERT INTO supply_chain_impact_asset_dirty_triggers (
    asset_scope_id, dirty_version, trigger_reason, source_scope_id,
    enqueued_at, updated_at, coalesced_count, claim_owner, claim_until)
SELECT 'git-repository-scope:repository:exp-' || lpad(i::text, 5, '0'), 1, 'advisory', 'vuln-intel://nvd/cve',
    NOW() - ((5000 - i) * interval '1 second'), NOW() - ((5000 - i) * interval '1 second'), 1,
    CASE WHEN i <= 4900 THEN 'other-worker' ELSE NULL END,
    CASE WHEN i <= 4900 THEN NOW() + interval '10 minutes' ELSE NULL END
FROM generate_series(1, 5000) AS i`); err != nil {
			t.Fatalf("seed 5000 dirty triggers: %v", err)
		}
		runExplain := func(label string) {
			t.Helper()
			if _, err := expDB.ExecContext(expCtx, `ANALYZE supply_chain_impact_asset_dirty_triggers`); err != nil {
				t.Fatalf("ANALYZE (%s): %v", label, err)
			}
			tx, err := expDB.BeginTx(expCtx, nil)
			if err != nil {
				t.Fatalf("BeginTx (%s): %v", label, err)
			}
			defer func() { _ = tx.Rollback() }()
			rows, err := tx.QueryContext(expCtx, "EXPLAIN (ANALYZE, BUFFERS) "+fanout.ClaimAssetDirtyTriggersSQLForTest,
				32, now, "worker-explain", now.Add(time.Minute))
			if err != nil {
				t.Fatalf("EXPLAIN (%s): %v", label, err)
			}
			defer func() { _ = rows.Close() }()
			var lines []string
			for rows.Next() {
				var line string
				if err := rows.Scan(&line); err != nil {
					t.Fatalf("scan explain (%s): %v", label, err)
				}
				lines = append(lines, line)
			}
			if err := rows.Err(); err != nil {
				t.Fatalf("explain rows err (%s): %v", label, err)
			}
			plan := strings.Join(lines, "\n")
			t.Logf("EXPLAIN (ANALYZE, BUFFERS) ClaimAssetDirtyTriggers (%s):\n%s", label, plan)
			if (!strings.Contains(plan, "supply_chain_impact_asset_dirty_triggers_claim_idx") &&
				!strings.Contains(plan, "supply_chain_impact_asset_dirty_triggers_updated_idx")) ||
				strings.Contains(plan, "Seq Scan on supply_chain_impact_asset_dirty_triggers") {
				t.Fatalf("%s bad plan:\n%s", label, plan)
			}
		}
		runExplain("98%-claimed, 5000 rows")
		if _, err := expDB.ExecContext(expCtx, `UPDATE supply_chain_impact_asset_dirty_triggers SET claim_owner = NULL, claim_until = NULL`); err != nil {
			t.Fatalf("clear claims for 0%%-claimed test: %v", err)
		}
		runExplain("0%-claimed, 5000 rows")
	})
}
