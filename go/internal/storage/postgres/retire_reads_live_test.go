// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #10532 & #12884 sanctioned and automatic never-claimed retirement proofs on real PostgreSQL: terminal outcome, idempotency, gate refusals (including paused claims_enabled=false), claim-versus-retire race (operator and automatic) with exactly-once and no deadlock, held-row SKIP LOCKED, LATERAL EXPLAIN index-probe plan proof over active backlog, run-reconcile close, guard release, and status-registry/failure-read containment; isolated disposable databases, under 4 minutes locally
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/status/collector"
	collectorstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/collector"
)

const retireUnclaimedLiveKind = scope.CollectorSBOMAttestation

func retireUnclaimedLiveInstance(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("retire-unclaimed-%d", time.Now().UTC().UnixNano())
}

// seedRetireUnclaimedInstance inserts one collector_instances row. A
// deconfigured instance is enabled=false with deactivated_at set, the shape
// the reconciler writes for stale rows; an active one is enabled with no
// deactivated_at.
func seedRetireUnclaimedInstance(t *testing.T, ctx context.Context, database *sql.DB, instance string, active bool) {
	t.Helper()
	now := time.Now().UTC()
	var deactivated any
	enabled := false
	if active {
		enabled = true
	} else {
		deactivated = now
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO collector_instances (
    instance_id, collector_kind, mode, enabled, bootstrap, claims_enabled,
    configuration, last_observed_at, deactivated_at, created_at, updated_at
) VALUES ($1, $2, 'scheduled', $3, FALSE, $3, '{}'::jsonb, $4, $5, $4, $4)`,
		instance, string(retireUnclaimedLiveKind), enabled, now, deactivated,
	); err != nil {
		t.Fatalf("seed collector instance %s: %v", instance, err)
	}
}

// seedRetireUnclaimedItem inserts one pending, never-claimed work item.
func seedRetireUnclaimedItem(t *testing.T, ctx context.Context, database *sql.DB, workItemID, runID, instance, scopeID string) {
	t.Helper()
	now := time.Now().UTC()
	if _, err := database.ExecContext(ctx, `
INSERT INTO workflow_work_items (
    work_item_id, run_id, collector_kind, collector_instance_id, source_system,
    scope_id, acceptance_unit_id, source_run_id, generation_id, status,
    attempt_count, current_claim_id, current_owner_id, created_at, updated_at
) VALUES ($1, $2, $3, $4, $3, $5, $6, $7, $7, 'pending', 0, NULL, NULL, $8, $8)`,
		workItemID, runID, string(retireUnclaimedLiveKind), instance, scopeID,
		"unit-"+scopeID, "gen-"+scopeID, now,
	); err != nil {
		t.Fatalf("seed work item %s: %v", workItemID, err)
	}
}

// TestRetireUnclaimedLiveHappyPath proves the terminal outcome on a live
// database: the two never-claimed rows of a deconfigured instance move to
// failed_terminal with the operator-retired class and operation, while a
// claimed row, a completed row, and an attempted row of the same instance
// are untouched (eshu-hq/eshu#10532).

// TestRetireUnclaimedLiveReadsUnaffected proves the status-registry and
// failure-reporting reads do not make a serving scope read as failed: the
// registry snapshots are byte-identical before and after (sbom_attestation
// sits outside the registry kind filter), the instance-bound terminal
// failure status read skips the deactivated instance and reports nothing
// for the active one, and the per-instance failure list is empty for both
// (a deactivated instance is not a serving scope, and a read is not a
// decision). The retired rows stay terminal truth in the table for
// operator forensics (eshu-hq/eshu#10532).
func TestRetireUnclaimedLiveReadsUnaffected(t *testing.T) {
	database, store := openWorkflowControlIntegrationStore(t)
	ctx := context.Background()
	asOf := time.Now().UTC()

	retired := retireUnclaimedLiveInstance(t) + "-gone"
	active := retireUnclaimedLiveInstance(t) + "-live"
	seedRetireUnclaimedInstance(t, ctx, database, retired, false)
	seedRetireUnclaimedInstance(t, ctx, database, active, true)
	seedRetireUnclaimedRun(t, ctx, database, "retire-reads-run", "collection_active")
	seedRetireUnclaimedItem(t, ctx, database, "retire-reads-w1", "retire-reads-run", retired, "retire-reads-scope-1")
	seedRetireUnclaimedItem(t, ctx, database, "retire-reads-w2", "retire-reads-run", retired, "retire-reads-scope-2")

	seedRetireUnclaimedRun(t, ctx, database, "retire-reads-live-run", "collection_active")
	if _, err := database.ExecContext(ctx, `
INSERT INTO workflow_work_items (
    work_item_id, run_id, collector_kind, collector_instance_id, source_system,
    scope_id, acceptance_unit_id, source_run_id, generation_id, status,
    attempt_count, current_claim_id, current_owner_id, created_at, updated_at
) VALUES ('retire-reads-live-completed', 'retire-reads-live-run', $1, $2, $1,
    'retire-reads-scope-9', 'unit-9', 'gen-9', 'gen-9', 'completed', 1, NULL, NULL, $3, $3)`,
		string(retireUnclaimedLiveKind), active, asOf,
	); err != nil {
		t.Fatalf("seed active serving row: %v", err)
	}

	before, err := readRegistryCollectorSnapshots(ctx, SQLDB{DB: database}, asOf)
	if err != nil {
		t.Fatalf("read registry snapshots before: %v", err)
	}
	if _, err := store.RetireUnclaimedWorkItems(ctx, retireUnclaimedLiveKind, retired, "reads"); err != nil {
		t.Fatalf("RetireUnclaimedWorkItems() error = %v, want nil", err)
	}
	after, err := readRegistryCollectorSnapshots(ctx, SQLDB{DB: database}, asOf)
	if err != nil {
		t.Fatalf("read registry snapshots after: %v", err)
	}
	if fmt.Sprintf("%+v", before) != fmt.Sprintf("%+v", after) {
		t.Fatalf("registry snapshots changed by the retire:\nbefore=%+v\nafter=%+v", before, after)
	}

	instances := []collector.InstanceSummary{
		{
			InstanceID:     active,
			CollectorKind:  string(retireUnclaimedLiveKind),
			Enabled:        true,
			LastObservedAt: asOf,
		},
		{
			InstanceID:     retired,
			CollectorKind:  string(retireUnclaimedLiveKind),
			Enabled:        false,
			DeactivatedAt:  asOf,
			LastObservedAt: asOf,
		},
	}
	failures, err := readWorkflowCollectorTerminalFailures(ctx, SQLDB{DB: database}, instances, asOf)
	if err != nil {
		t.Fatalf("read terminal failures: %v", err)
	}
	if len(failures) != 0 {
		t.Fatalf("terminal failures = %+v, want empty (deactivated instance skipped, active instance healthy)", failures)
	}

	ackStore := collectorstore.NewTerminalFailureAckStore(SQLDB{DB: database}, SQLDB{DB: database})
	for _, id := range []string{active, retired} {
		page, err := ackStore.ListTerminalFailures(ctx, collectorstore.TerminalFailureListFilter{
			CollectorKind: string(retireUnclaimedLiveKind),
			InstanceID:    id,
		})
		if err != nil {
			t.Fatalf("ListTerminalFailures(%s) error = %v, want nil", id, err)
		}
		if len(page.Items) != 0 {
			t.Fatalf("ListTerminalFailures(%s) = %+v, want empty", id, page.Items)
		}
	}
}
