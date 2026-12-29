// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11715 disposable PostgreSQL 18 proof of the collector_instances projection's fail-closed freshness and repair: against a frozen copy of the pre-#11715 upsert, an old writer that changes configuration or inserts a row leaves projection_current false with stale values kept, an old rewrite of the same configuration or a deactivation by either binary keeps it true, a wrong projection_version or a direct INSERT without a projection is not current, and a direct write of projection_current is refused; the repair sweep makes every such row current and a second pass is a no-op; a configuration change that holds the row lock makes the sweep's compare-and-set wait, re-check, and match no row, and a retry with the new digest repairs it; and NewProjectedTerminalFailureAckStore listing under a column-granted reader role equals ListTerminalFailures on seedListFixture and fails closed on a row that is not current; isolated bootstrapped database per test; wall time is logged, not gated
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// preProjectionUpsertCollectorInstanceQuery is a frozen copy of the upsert an
// older coordinator binary runs: it names no projection column. It must never
// be derived from the shipped constant, which now writes the projection.
const preProjectionUpsertCollectorInstanceQuery = `
INSERT INTO collector_instances (
    instance_id,
    collector_kind,
    mode,
    enabled,
    bootstrap,
    claims_enabled,
    display_name,
    configuration,
    last_observed_at,
    deactivated_at,
    created_at,
    updated_at
) VALUES (
    $1, $2, $3, $4, $5, $6, NULLIF($7, ''), $8::jsonb, $9::timestamptz,
    CASE WHEN $4 THEN NULL ELSE $9::timestamptz END,
    $9::timestamptz, $9::timestamptz
)
ON CONFLICT (instance_id) DO UPDATE
SET collector_kind = EXCLUDED.collector_kind,
    mode = EXCLUDED.mode,
    enabled = EXCLUDED.enabled,
    bootstrap = EXCLUDED.bootstrap,
    claims_enabled = EXCLUDED.claims_enabled,
    display_name = EXCLUDED.display_name,
    configuration = EXCLUDED.configuration,
    last_observed_at = EXCLUDED.last_observed_at,
    deactivated_at = EXCLUDED.deactivated_at,
    updated_at = EXCLUDED.updated_at
`

func oldWriterUpsert(t *testing.T, ctx context.Context, database *sql.DB, id, configuration string, at time.Time) {
	t.Helper()
	if _, err := database.ExecContext(ctx, preProjectionUpsertCollectorInstanceQuery,
		id, "git", "continuous", true, false, false, "", configuration, at); err != nil {
		t.Fatalf("old writer upsert %s: %v", id, err)
	}
}

func desiredGit(id, configuration string) workflow.DesiredCollectorInstance {
	return workflow.DesiredCollectorInstance{
		InstanceID: id, CollectorKind: scope.CollectorGit, Mode: workflow.CollectorModeContinuous,
		Enabled: true, Configuration: configuration,
	}
}

func TestCollectorInstanceProjectionOldWriterMatrixAndRepairLive(t *testing.T) {
	started := time.Now()
	database, ctx := openIsolatedLiveDB(t, "collector_instance_projection_matrix", collectorInstanceProjectionLiveSkip)
	store := NewWorkflowControlStore(sqlDB{DB: database})
	now := time.Now().UTC().Truncate(time.Second)
	desired := []workflow.DesiredCollectorInstance{
		desiredGit("changed", `{"scan_interval":"15m"}`),
		desiredGit("same", `{"scan_interval":"20m"}`),
		desiredGit("versioned", `{}`),
		desiredGit("new-deactivated", `{}`),
		desiredGit("old-deactivated", `{}`),
	}
	if err := store.ReconcileCollectorInstances(ctx, now, desired); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	// Deactivation by the new binary: the row it drops stays current.
	if err := store.ReconcileCollectorInstances(ctx, now.Add(time.Minute), desired[:4]); err != nil {
		t.Fatalf("reconcile without old-deactivated: %v", err)
	}
	if row := projectionRow(t, ctx, database, "old-deactivated"); !row.current {
		t.Fatalf("deactivated by the reconcile statement: %+v, want current", row)
	}
	// An old writer changes configuration: not current, stale values kept.
	oldWriterUpsert(t, ctx, database, "changed", `{"runtime":"x","scan_interval":"2h"}`, now.Add(2*time.Minute))
	if row := projectionRow(t, ctx, database, "changed"); row.current || row.hosted.Bool || row.intervalNS.Int64 != int64(15*time.Minute) {
		t.Fatalf("old writer changed configuration: %+v, want not current with the stale 15m projection kept", row)
	}
	// An old writer rewrites the same configuration: still current.
	oldWriterUpsert(t, ctx, database, "same", `{"scan_interval": "20m"}`, now.Add(2*time.Minute))
	if row := projectionRow(t, ctx, database, "same"); !row.current {
		t.Fatalf("old writer same configuration: %+v, want current", row)
	}
	// An old writer inserts a new row: not current.
	oldWriterUpsert(t, ctx, database, "old-insert", `{"scan_interval":"5m"}`, now.Add(2*time.Minute))
	if row := projectionRow(t, ctx, database, "old-insert"); row.current || row.hosted.Valid {
		t.Fatalf("old writer insert: %+v, want not current with no projection", row)
	}
	// Deactivation by an old binary runs the same statement as the new one.
	if _, err := database.ExecContext(ctx, deactivateStaleCollectorInstancesQuery, now.Add(3*time.Minute),
		[]string{"changed", "same", "versioned", "old-insert", "direct"}); err != nil {
		t.Fatalf("old binary deactivation: %v", err)
	}
	if row := projectionRow(t, ctx, database, "new-deactivated"); !row.current {
		t.Fatalf("deactivated by an old binary: %+v, want current", row)
	}
	// A wrong derivation version is not current.
	if _, err := database.ExecContext(ctx, `UPDATE collector_instances SET projection_version = 2 WHERE instance_id = 'versioned'`); err != nil {
		t.Fatalf("set a wrong version: %v", err)
	}
	if row := projectionRow(t, ctx, database, "versioned"); row.current {
		t.Fatalf("wrong projection_version: %+v, want not current", row)
	}
	// A direct INSERT that sets no projection is not current.
	if _, err := database.ExecContext(ctx, `INSERT INTO collector_instances (instance_id, collector_kind, mode, enabled, configuration,
    last_observed_at, created_at, updated_at) VALUES ('direct', 'git', 'continuous', TRUE, '{"publisher": 7}', $1, $1, $1)`, now); err != nil {
		t.Fatalf("direct insert: %v", err)
	}
	if row := projectionRow(t, ctx, database, "direct"); row.current {
		t.Fatalf("direct insert: %+v, want not current", row)
	}
	// projection_current cannot be written.
	if _, err := database.ExecContext(ctx, `UPDATE collector_instances SET projection_current = TRUE`); sqlState(err) != "428C9" {
		t.Fatalf("direct write of projection_current: err = %v, want SQLSTATE 428C9", err)
	}

	repair, err := store.RepairCollectorInstanceProjections(ctx)
	if err != nil {
		t.Fatalf("RepairCollectorInstanceProjections() error = %v", err)
	}
	if want := (workflow.CollectorInstanceProjectionRepair{Repaired: 4}); repair != want {
		t.Fatalf("repair = %+v, want %+v (changed, versioned, old-insert, direct)", repair, want)
	}
	reader, _ := collectorInstanceProjectionReaderConn(t, ctx, database)
	if projected, core := readProjectedInstances(t, ctx, reader), coreInstances(t, ctx, database); !slices.Equal(projected, core) {
		t.Fatalf("after repair the projected set differs from core's list:\nprojected %+v\ncore      %+v", projected, core)
	}
	if row := projectionRow(t, ctx, database, "changed"); !row.hosted.Bool || row.intervalNS.Int64 != int64(2*time.Hour) {
		t.Fatalf("repaired changed row: %+v, want the new configuration's projection", row)
	}
	again, err := store.RepairCollectorInstanceProjections(ctx)
	if err != nil || again != (workflow.CollectorInstanceProjectionRepair{}) {
		t.Fatalf("second pass = %+v, %v; want a no-op", again, err)
	}
	t.Logf("old-writer matrix and repair proof: %s", time.Since(started))
}

func TestCollectorInstanceProjectionRepairCompareAndSetRaceLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "collector_instance_projection_race", collectorInstanceProjectionLiveSkip)
	store := NewWorkflowControlStore(sqlDB{DB: database})
	now := time.Now().UTC()
	oldWriterUpsert(t, ctx, database, "raced", `{"scan_interval":"15m"}`, now)

	page, err := store.listNotCurrentCollectorInstances(ctx, "")
	if err != nil || len(page) != 1 {
		t.Fatalf("read not-current page = %+v, %v; want the one stale row", page, err)
	}
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE collector_instances SET configuration = '{"scan_interval":"4h"}'::jsonb WHERE instance_id = 'raced'`); err != nil {
		t.Fatalf("hold a configuration change: %v", err)
	}
	type outcome struct {
		row    collectorInstanceProjectionRowOutcome
		err    error
		waited time.Duration
	}
	done := make(chan outcome, 1)
	go func() {
		started := time.Now()
		row, err := store.repairCollectorInstanceProjection(ctx, page[0])
		done <- outcome{row: row, err: err, waited: time.Since(started)}
	}()
	const hold = 750 * time.Millisecond
	select {
	case got := <-done:
		t.Fatalf("compare-and-set returned %+v before the configuration change committed; want it to wait on the row lock", got)
	case <-time.After(hold):
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit configuration change: %v", err)
	}
	got := <-done
	if got.err != nil || got.row != collectorInstanceProjectionRowRaced {
		t.Fatalf("compare-and-set after the change = %+v, want a lost race (UPDATE 0)", got)
	}
	if got.waited < hold {
		t.Fatalf("compare-and-set waited %s, want at least the %s hold", got.waited, hold)
	}
	if row := projectionRow(t, ctx, database, "raced"); row.current || row.hosted.Valid {
		t.Fatalf("after the lost race: %+v, want the row still unprojected", row)
	}
	repair, err := store.RepairCollectorInstanceProjections(ctx)
	if err != nil || repair != (workflow.CollectorInstanceProjectionRepair{Repaired: 1}) {
		t.Fatalf("retry with the new digest = %+v, %v; want one repaired row", repair, err)
	}
	if row := projectionRow(t, ctx, database, "raced"); !row.current || row.intervalNS.Int64 != int64(4*time.Hour) {
		t.Fatalf("after the retry: %+v, want current with the 4h projection", row)
	}
	if row, err := store.repairCollectorInstanceProjection(ctx, page[0]); err != nil || row != collectorInstanceProjectionRowRaced {
		t.Fatalf("stale compare-and-set on the current row = %d, %v; want UPDATE 0 classified as raced", row, err)
	}
	t.Logf("compare-and-set race: waited %s on the row lock, then matched no row", got.waited)
}
