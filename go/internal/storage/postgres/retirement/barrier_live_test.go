// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	runner "github.com/eshu-hq/eshu/go/internal/reducer/retirement/runner"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
	retirementstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement/store"
)

// liveRunner builds the S2 runner over the fixture the way cmd/reducer
// wires it, with a chunk size of two so the 2b delete loop is observable
// and a one-hour stage backoff so parked rows stay parked until made due.
func (f *liveStoreFixture) liveRunner() *runner.Runner {
	sqlDB := postgres.SQLDB{DB: f.db}
	barrierStore := retirementstore.NewRetirementBarrierStore(sqlDB)
	return &runner.Runner{
		Store: f.store,
		Stages: []runner.Stage{
			&runner.QuiesceStage{
				Store: f.store,
				Reassert: func(ctx context.Context, scopeIDs []string) (runner.QuiesceCounts, error) {
					counts, err := retirementstore.ReassertScopesQuiesced(ctx, sqlDB, scopeIDs)
					if err != nil {
						return runner.QuiesceCounts{}, err
					}
					return runner.QuiesceCounts{
						LiveGenerations:       counts.LiveGenerations,
						ActionableReducerRows: counts.ActionableReducerRows,
						LiveReducerLeases:     counts.LiveReducerLeases,
						LiveProjectorLeases:   counts.LiveProjectorLeases,
					}, nil
				},
				Backoff: time.Hour,
			},
			&runner.BarrierStage{
				Store: f.store,
				CountPreBarrierLeases: func(ctx context.Context, domains []string, barrier time.Time) (int64, runner.BlockingLease, error) {
					count, oldest, err := barrierStore.CountPreBarrierLeases(ctx, domains, barrier)
					if err != nil {
						return 0, runner.BlockingLease{}, err
					}
					return count, runner.BlockingLease{
						Domain: oldest.Domain, PartitionID: oldest.PartitionID,
						LeaseOwner: oldest.LeaseOwner, ClaimedAt: oldest.ClaimedAt,
					}, nil
				},
				BatchSize: 2,
				Backoff:   time.Hour,
			},
		},
		Config: runner.Config{
			LeaseOwner: "owner-live", LeaseTTL: time.Minute,
			HeartbeatInterval: 10 * time.Millisecond, EmptyStagesBackoff: time.Second,
		},
	}
}

func (f *liveStoreFixture) seedScope(t *testing.T, scopeID, partition string) {
	t.Helper()
	f.exec(t, `INSERT INTO ingestion_scopes
		(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
		 observed_at, ingested_at, status, active_generation_id, payload)
		VALUES ($1, 'git', 'git', $2, 'git', $3, NOW(), NOW(), 'active', $4, '{}'::jsonb)`,
		scopeID, scopeID+"-key", partition, scopeID+"-gen-1")
	// The work-item generation, already superseded so only the seeded
	// work rows (never this generation) move the 2q counts.
	f.exec(t, `INSERT INTO scope_generations
		(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
		VALUES ($1, $2, 'manual', NOW(), NOW(), 'superseded')`,
		scopeID+"-gen-1", scopeID)
}

func (f *liveStoreFixture) seedLiveWorkItem(t *testing.T, id, scopeID, stage string) {
	t.Helper()
	f.exec(t, `INSERT INTO fact_work_items
		(work_item_id, scope_id, generation_id, stage, domain, status,
		 lease_owner, claim_until, payload, created_at, updated_at)
		VALUES ($1, $2, $3, $4, 'code_calls', 'claimed', 'live-worker',
		 NOW() + INTERVAL '5 minutes', '{}'::jsonb, NOW(), NOW())`,
		id, scopeID, scopeID+"-gen-1", stage)
}

func (f *liveStoreFixture) seedPartitionLease(t *testing.T, domain string, partitionID int, claimedAgo string) {
	t.Helper()
	f.exec(t, `INSERT INTO shared_projection_partition_leases
		(projection_domain, partition_id, partition_count, lease_owner, lease_expires_at, updated_at, claimed_at)
		VALUES ($1, $2, 4, 'lease-worker', NOW() + INTERVAL '10 minutes', NOW(), NOW() - $3::interval)`,
		domain, partitionID, claimedAgo)
}

func (f *liveStoreFixture) makeDue(t *testing.T, id string) {
	t.Helper()
	f.exec(t, `UPDATE repository_retirements SET next_attempt_at = NOW() - INTERVAL '1 second'
		WHERE retirement_id = $1`, id)
}

type liveRow struct {
	state, phase, blockedReason, failureClass string
	intentBarrierAt                           sql.NullTime
	rowsDeleted                               map[string]int64
}

func (f *liveStoreFixture) readRow(t *testing.T, id string) liveRow {
	t.Helper()
	var row liveRow
	var ledger string
	if err := f.db.QueryRowContext(f.ctx, `SELECT state, phase, blocked_reason, failure_class,
		intent_barrier_at, rows_deleted::text FROM repository_retirements WHERE retirement_id = $1`, id).
		Scan(&row.state, &row.phase, &row.blockedReason, &row.failureClass, &row.intentBarrierAt, &ledger); err != nil {
		t.Fatalf("read row %s: %v", id, err)
	}
	if err := json.Unmarshal([]byte(ledger), &row.rowsDeleted); err != nil {
		t.Fatalf("decode rows_deleted %s: %v", id, err)
	}
	return row
}

func (f *liveStoreFixture) runOnce(t *testing.T, r *runner.Runner) runner.CycleResult {
	t.Helper()
	res, err := r.RunOnce(f.ctx)
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if !res.Claimed {
		t.Fatal("RunOnce claimed nothing with a due tombstone seeded")
	}
	return res
}

// TestRetirementQuiesceBarrierStagesLive drives the real Runner.RunOnce
// through 2q and 2b/2b' on live PostgreSQL: live stage leases park, a
// live generation fails closed, quiet scopes delete intents in chunks
// and stamp the barrier, a pre-barrier writer lease holds 2b' while a
// maintenance lease never does, and a resume preserves the stamp.
func TestRetirementQuiesceBarrierStagesLive(t *testing.T) {
	f := openLiveStore(t)
	r := f.liveRunner()
	f.seedScope(t, "scope-rr_qb", "repo-rr_qb")
	f.seedTombstone(t, "rr_qb", "pending", true)

	// 2q: a live projector lease parks blocked at fenced.
	f.seedLiveWorkItem(t, "qb-projector-1", "scope-rr_qb", "projector")
	if res := f.runOnce(t, r); !res.Parked || res.Failed {
		t.Fatalf("projector cycle = %+v, want parked only", res)
	}
	if row := f.readRow(t, "rr_qb"); row.state != "blocked" || row.blockedReason != "projector_lease_live" || row.phase != "fenced" {
		t.Fatalf("projector row = %+v, want blocked/projector_lease_live at fenced", row)
	}

	// 2q: a live reducer lease parks the same way.
	f.exec(t, `DELETE FROM fact_work_items WHERE work_item_id = 'qb-projector-1'`)
	f.seedLiveWorkItem(t, "qb-reducer-1", "scope-rr_qb", "reducer")
	f.makeDue(t, "rr_qb")
	if res := f.runOnce(t, r); !res.Parked {
		t.Fatalf("reducer cycle = %+v, want parked", res)
	}
	if row := f.readRow(t, "rr_qb"); row.state != "blocked" || row.blockedReason != "reducer_lease_live" || row.phase != "fenced" {
		t.Fatalf("reducer row = %+v, want blocked/reducer_lease_live at fenced", row)
	}

	// Quiet scopes: 5 intents per table (chunk size 2) plus an unrelated
	// row per table that must survive. The unroutable rows key on scope
	// alone (a foreign repository id) to prove the scope arm of 2b.
	f.exec(t, `DELETE FROM fact_work_items WHERE work_item_id = 'qb-reducer-1'`)
	for i := range 5 {
		f.exec(t, `INSERT INTO shared_projection_intents
			(intent_id, projection_domain, partition_key, scope_id, repository_id,
			 source_run_id, generation_id, payload, created_at)
			VALUES ($1, 'code_calls', 'repo-rr_qb', 'scope-rr_qb', 'repo-rr_qb', 'run-1', 'gen-1', '{}'::jsonb, NOW())`,
			fmt.Sprintf("qb-intent-%d", i))
		f.exec(t, `INSERT INTO shared_projection_unroutable_intents
			(intent_id, projection_domain, partition_key, repository_id, scope_id,
			 generation_id, evidence_source, reason, decided_at)
			VALUES ($1, 'code_calls', 'other', 'repo-other', 'scope-rr_qb', 'gen-1', 'test', 'no-route', NOW())`,
			fmt.Sprintf("qb-unroutable-%d", i))
	}
	f.exec(t, `INSERT INTO shared_projection_intents
		(intent_id, projection_domain, partition_key, scope_id, repository_id,
		 source_run_id, generation_id, payload, created_at)
		VALUES ('qb-keep', 'code_calls', 'repo-keep', 'scope-keep', 'repo-keep', 'run-1', 'gen-1', '{}'::jsonb, NOW())`)
	// Pre-barrier leases: a writer lease blocks 2b', a maintenance lease
	// must not. Both are claimed before the stamp below.
	f.seedPartitionLease(t, "code_calls", 0, "1 hour")
	f.seedPartitionLease(t, "generation_retention", 0, "1 hour")
	f.makeDue(t, "rr_qb")
	if res := f.runOnce(t, r); !res.Parked || res.StagesRun != 1 {
		t.Fatalf("barrier-wait cycle = %+v, want quiesce run then parked", res)
	}
	row := f.readRow(t, "rr_qb")
	if row.state != "blocked" || row.blockedReason != "shared_lease_live" || row.phase != "barrier" || !row.intentBarrierAt.Valid {
		t.Fatalf("barrier-wait row = %+v, want blocked/shared_lease_live at barrier with a stamp", row)
	}
	if row.rowsDeleted["shared_projection_intents"] != 5 || row.rowsDeleted["shared_projection_unroutable_intents"] != 5 {
		t.Fatalf("rows_deleted = %v, want the chunked 2b totals 5 and 5", row.rowsDeleted)
	}
	var sharedLeft, keepLeft int
	if err := f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM shared_projection_intents WHERE scope_id = 'scope-rr_qb'`).Scan(&sharedLeft); err != nil {
		t.Fatalf("count deleted intents: %v", err)
	}
	if err := f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM shared_projection_intents WHERE intent_id = 'qb-keep'`).Scan(&keepLeft); err != nil {
		t.Fatalf("count unrelated intent: %v", err)
	}
	if sharedLeft != 0 || keepLeft != 1 {
		t.Fatalf("intents left: scoped=%d unrelated=%d, want 0 and 1", sharedLeft, keepLeft)
	}
	stamped := row.intentBarrierAt.Time

	// Resume with the writer lease still pre-barrier: parks again and
	// preserves the stamp instead of pushing it forward.
	f.makeDue(t, "rr_qb")
	if res := f.runOnce(t, r); !res.Parked {
		t.Fatalf("resume cycle = %+v, want parked", res)
	}
	if row := f.readRow(t, "rr_qb"); !row.intentBarrierAt.Time.Equal(stamped) {
		t.Fatalf("resume moved the barrier: %v, want %v preserved", row.intentBarrierAt.Time, stamped)
	}

	// The writer re-claims after the barrier; the maintenance lease is
	// still pre-barrier and live, and must not hold 2b'. The row advances
	// to graph_retract and parks pending for the S3 stage.
	f.exec(t, `UPDATE shared_projection_partition_leases
		SET claimed_at = $1::timestamptz + INTERVAL '1 minute', lease_expires_at = NOW() + INTERVAL '10 minutes'
		WHERE projection_domain = 'code_calls'`, stamped)
	f.makeDue(t, "rr_qb")
	if res := f.runOnce(t, r); !res.Parked || res.StagesRun != 2 {
		t.Fatalf("advance cycle = %+v, want both stages run then parked", res)
	}
	if row := f.readRow(t, "rr_qb"); row.phase != "graph_retract" || row.state != "pending" || !row.intentBarrierAt.Time.Equal(stamped) {
		t.Fatalf("advanced row = %+v, want graph_retract/pending with the original stamp", row)
	}

	// A live generation after the fence fails closed.
	f.exec(t, `UPDATE repository_retirements SET next_attempt_at = NOW() + INTERVAL '1 hour' WHERE retirement_id = 'rr_qb'`)
	f.seedScope(t, "scope-rr_genfail", "repo-rr_genfail")
	f.seedTombstone(t, "rr_genfail", "pending", true)
	f.exec(t, `UPDATE scope_generations SET status = 'active' WHERE generation_id = 'scope-rr_genfail-gen-1'`)
	if res := f.runOnce(t, r); !res.Failed || res.RetirementID != "rr_genfail" {
		t.Fatalf("generation cycle = %+v, want rr_genfail failed", res)
	}
	if row := f.readRow(t, "rr_genfail"); row.state != "failed" || row.failureClass != "quiesce_not_reached" || row.phase != "fenced" {
		t.Fatalf("generation row = %+v, want failed/quiesce_not_reached at fenced", row)
	}
}

// TestBarrierStoreStaleOwnerLive proves the S2 lease-guarded writes
// reject a stale owner after takeover while the new owner advances,
// stamps, and records the ledger.
func TestBarrierStoreStaleOwnerLive(t *testing.T) {
	f := openLiveStore(t)
	f.exec(t, `INSERT INTO repository_retirements
		(retirement_id, repo_id, scope_id, state, phase, reason_code, reason_hash,
		 actor_class, idempotency_key_hash, scope_id_hash, generation_ids_hash,
		 fenced_at, lease_owner, lease_epoch, claim_until, attempt_count,
		 next_attempt_at, requested_at, updated_at)
		VALUES ('rr_stale', 'repo-stale', 'scope-stale', 'running', 'fenced', 'operator_retired', 'rh',
		 'operator', 'key-stale', '', '', NOW(), 'owner-old', 7, NOW() - interval '1 minute', 3,
		 NOW() - interval '1 minute', NOW() - interval '1 hour', NOW())`)
	rec, err := f.store.ClaimNext(f.ctx, "owner-new", time.Minute)
	if err != nil || rec == nil || rec.LeaseEpoch != 8 {
		t.Fatalf("takeover claim = %+v, %v", rec, err)
	}
	stale := map[string]func() error{
		"advance phase": func() error {
			return f.store.AdvancePhase(f.ctx, "rr_stale", "owner-old", 7, "fenced", "barrier")
		},
		"stamp barrier": func() error {
			_, err := f.store.StampIntentBarrier(f.ctx, "rr_stale", "owner-old", 7)
			return err
		},
	}
	for name, mutate := range stale {
		if err := mutate(); !errors.Is(err, retirement.ErrLeaseLost) {
			t.Fatalf("stale %s err = %v, want ErrLeaseLost", name, err)
		}
	}
	// Stale owner cannot delete shared or unroutable intents after takeover
	// and gets ErrLeaseLost with zero ledger writes.
	f.exec(t, `INSERT INTO shared_projection_intents
		(intent_id, projection_domain, partition_key, scope_id, repository_id,
		 source_run_id, generation_id, payload, created_at)
		VALUES ('stale-intent-1', 'code_calls', 'repo-stale', 'scope-stale', 'repo-stale', 'run-1', 'gen-1', '{}'::jsonb, NOW())`)
	f.exec(t, `INSERT INTO shared_projection_unroutable_intents
		(intent_id, projection_domain, partition_key, repository_id, scope_id,
		 generation_id, evidence_source, reason, decided_at)
		VALUES ('stale-unroutable-1', 'code_calls', 'repo-stale', 'repo-stale', 'scope-stale', 'gen-1', 'test', 'no-route', NOW())`)
	if shared, unroutable, err := f.store.DeleteSharedIntentsBatch(f.ctx, "rr_stale", "owner-old", 7, "repo-stale", []string{"scope-stale"}, 10); !errors.Is(err, retirement.ErrLeaseLost) || shared != 0 || unroutable != 0 {
		t.Fatalf("stale delete intents = %d, %d, %v; want 0, 0, ErrLeaseLost", shared, unroutable, err)
	}
	// The new owner drives the full S2 write path, including atomic
	// multi-chunk delete + rows_deleted ledger accumulation.
	f.exec(t, `INSERT INTO shared_projection_intents
		(intent_id, projection_domain, partition_key, scope_id, repository_id,
		 source_run_id, generation_id, payload, created_at)
		VALUES ('stale-intent-2', 'code_calls', 'repo-stale', 'scope-stale', 'repo-stale', 'run-1', 'gen-1', '{}'::jsonb, NOW())`)
	if shared, unroutable, err := f.store.DeleteSharedIntentsBatch(f.ctx, "rr_stale", "owner-new", 8, "repo-stale", []string{"scope-stale"}, 1); err != nil || shared != 1 || unroutable != 1 {
		t.Fatalf("live owner delete chunk 1 = %d, %d, %v; want 1, 1, nil", shared, unroutable, err)
	}
	if shared, unroutable, err := f.store.DeleteSharedIntentsBatch(f.ctx, "rr_stale", "owner-new", 8, "repo-stale", []string{"scope-stale"}, 1); err != nil || shared != 1 || unroutable != 0 {
		t.Fatalf("live owner delete chunk 2 = %d, %d, %v; want 1, 0, nil", shared, unroutable, err)
	}
	if err := f.store.AdvancePhase(f.ctx, "rr_stale", "owner-new", 8, "barrier", "graph_retract"); !errors.Is(err, retirement.ErrPhaseMismatch) {
		t.Fatalf("wrong-phase advance err = %v, want ErrPhaseMismatch", err)
	}
	if err := f.store.AdvancePhase(f.ctx, "rr_stale", "owner-new", 8, "fenced", "barrier"); err != nil {
		t.Fatalf("advance: %v", err)
	}
	stamped, err := f.store.StampIntentBarrier(f.ctx, "rr_stale", "owner-new", 8)
	if err != nil || stamped.IsZero() {
		t.Fatalf("stamp = %v, %v", stamped, err)
	}
	if row := f.readRow(t, "rr_stale"); row.phase != "barrier" || !row.intentBarrierAt.Valid ||
		row.rowsDeleted["shared_projection_intents"] != 2 ||
		row.rowsDeleted["shared_projection_unroutable_intents"] != 1 {
		t.Fatalf("row = %+v, want barrier with stamp and additive ledger 2/1", row)
	}
}
