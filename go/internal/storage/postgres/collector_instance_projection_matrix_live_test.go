// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11715 disposable PostgreSQL 18 proof of the collector_instances projection's fail-closed freshness and repair: against a frozen copy of the pre-#11715 upsert, an old writer that changes configuration or inserts a row leaves projection_current false with stale values kept, an old rewrite of the same configuration or a deactivation by either binary keeps it true, a wrong projection_version or a direct INSERT without a projection is not current, and a direct write of projection_current is refused; the repair sweep makes every such row current and a second pass is a no-op; a configuration change that holds the row lock makes the sweep's compare-and-set wait, re-check, and match no row, and a retry with the new digest repairs it; and NewProjectedTerminalFailureAckStore listing under a column-granted reader role equals ListTerminalFailures on seedListFixture and fails closed on a row that is not current; isolated bootstrapped database per test; wall time is logged, not gated
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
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
	store := NewWorkflowControlStore(SQLDB{DB: database})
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
	store := NewWorkflowControlStore(SQLDB{DB: database})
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

// connQueryer runs a store on one pinned connection, so the store reads as
// the role the connection SET ROLE to.
type connQueryer struct{ conn *sql.Conn }

func (c connQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return c.conn.QueryContext(ctx, query, args...)
}

func (c connQueryer) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return c.conn.ExecContext(ctx, query, args...)
}

// terminalFailureReaderGrants are the column grants the projected list needs
// beyond collector_instances. last_failure_message and
// last_failure_status_code carry provider text and are not granted.
var terminalFailureReaderGrants = []string{
	`GRANT SELECT (work_item_id, collector_kind, collector_instance_id, scope_id, status, updated_at,
    last_failure_class, last_failure_operation) ON workflow_work_items TO {role}`,
	`GRANT SELECT (collector_kind, collector_instance_id, scope_id, failure_class, failure_at, acknowledged_at)
    ON collector_terminal_failure_acknowledgements TO {role}`,
}

func TestCollectorInstanceProjectionTerminalFailureListEqualsCoreLive(t *testing.T) {
	f := newTerminalFailureLiveFixture(t, "collector_instance_projection_list")
	seedListFixture(f)
	controlStore := NewWorkflowControlStore(SQLDB{DB: f.database})
	if _, err := controlStore.RepairCollectorInstanceProjections(f.ctx); err != nil {
		t.Fatalf("repair seeded rows: %v", err)
	}
	reader, _ := collectorInstanceProjectionReaderConn(t, f.ctx, f.database, terminalFailureReaderGrants...)
	if _, err := reader.ExecContext(f.ctx, `SELECT last_failure_message FROM workflow_work_items`); sqlState(err) != "42501" {
		t.Fatalf("last_failure_message under the reader role: err = %v, want 42501", err)
	}
	core := f.ackStore()
	projected := NewProjectedTerminalFailureAckStore(connQueryer{conn: reader}, nil)
	projected.now = func() time.Time { return f.asOf }
	for _, instance := range []string{"li", "twin", "off", "gone", "nope"} {
		filter := TerminalFailureListFilter{CollectorKind: "security_alert", InstanceID: instance}
		want, err := core.ListTerminalFailures(f.ctx, filter)
		if err != nil {
			t.Fatalf("ListTerminalFailures(%s) error = %v", instance, err)
		}
		got, err := projected.ListTerminalFailures(f.ctx, filter)
		if err != nil {
			t.Fatalf("projected list(%s) error = %v", instance, err)
		}
		if !slices.Equal(got.Items, want.Items) {
			t.Fatalf("instance %s: projected list %+v, core list %+v; want equal", instance, got.Items, want.Items)
		}
	}
	// A configuration change by a writer without the projection fails the
	// satellite read closed instead of serving the stale window.
	f.exec(`UPDATE collector_instances SET configuration = '{"scan_interval": "6h"}'::jsonb WHERE instance_id = 'li'`)
	if _, err := projected.ListTerminalFailures(f.ctx, TerminalFailureListFilter{CollectorKind: "security_alert", InstanceID: "li"}); !errors.Is(err, ErrCollectorInstanceProjectionNotCurrent) {
		t.Fatalf("projected list on a stale row: err = %v, want the fail-closed refusal", err)
	}
}
