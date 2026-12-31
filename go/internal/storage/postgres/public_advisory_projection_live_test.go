// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11715 disposable PostgreSQL 18 proof that reconcile_public_advisories_v1 (migration 368) projects extension_hosted and the scan interval onto a public-advisory-owned collector_instances row that the migration 254 fence hides from a contracted non-owner coordinator: after one tick the owned row is current with the golden values, the repair sweep finds nothing, and the column-granted reader read equals core's list; and the sweep counts a fenced owned row as suppressed rather than raced and as refused backlog, repairs disabled and deactivated rows without counting them, and finds nothing after the definer backfills the owned row; isolated bootstrapped database per test
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	collectorstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/collector"
	workflowcontrol "github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// publicAdvisoryProjectionFixture is a bootstrapped database with the three
// contracted scanner principals and a store that runs as the non-owner
// authority-control coordinator, the role the 254 fence suppresses.
type publicAdvisoryProjectionFixture struct {
	ctx         context.Context
	admin       *sql.DB
	coordinator *scannerProofRole
	store       *workflowcontrol.WorkflowControlStore
}

func newPublicAdvisoryProjectionFixture(t *testing.T) publicAdvisoryProjectionFixture {
	t.Helper()
	database, _ := openWorkflowControlIntegrationStore(t)
	ctx := context.Background()
	principals := &scannerProofPrincipals{admin: database}
	principals.producer = mustCreateScannerProofRole(t, database, ctx, "producer")
	principals.coordinator = mustCreateScannerProofRole(t, database, ctx, "coordinator")
	principals.worker = mustCreateScannerProofRole(t, database, ctx, "worker")
	mustGrantScannerProofPrivileges(t, database, ctx, principals.producer, "typed-source-producer")
	mustGrantScannerProofPrivileges(t, database, ctx, principals.coordinator, "authority-control")
	mustGrantScannerProofPrivileges(t, database, ctx, principals.worker, "runtime-writer")
	mustSeedScannerProofPolicy(t, database, ctx, principals)
	// The coordinator also runs the ordinary collector upsert and the repair
	// sweep, so it holds plain DML on collector_instances. That table is not
	// in the protected inventory, so the grant leaves the contract intact.
	if _, err := database.ExecContext(ctx, `GRANT SELECT, INSERT, UPDATE ON collector_instances TO "`+principals.coordinator.name+`"`); err != nil {
		t.Fatalf("grant collector_instances DML: %v", err)
	}
	// The repair sweep's #11755 acknowledged-disabled count reads the
	// acknowledgement table, so the coordinator role needs SELECT on it. The
	// table is not in the protected inventory either.
	if _, err := database.ExecContext(ctx, `GRANT SELECT ON collector_terminal_failure_acknowledgements TO "`+principals.coordinator.name+`"`); err != nil {
		t.Fatalf("grant acknowledgement SELECT: %v", err)
	}
	return publicAdvisoryProjectionFixture{
		ctx: ctx, admin: database, coordinator: principals.coordinator,
		store: workflowcontrol.NewWorkflowControlStore(SQLDB{DB: principals.coordinator.db}),
	}
}

// publicAdvisoryOwnedConfiguration is an osv instance whose one configured
// target is also its one public advisory declaration.
const publicAdvisoryOwnedConfiguration = `{"scan_interval":"45m","targets":[{"source":"osv","scope_id":"vuln-intel://osv/npm","ecosystem":"npm","queries":[{"package":{"name":"lodash","ecosystem":"npm"},"version":"4.17.20"}]}],"public_advisory_targets":[{"scope_id":"vuln-intel://osv/npm","max_age_seconds":3600}]}`

func publicAdvisoryOwnedInstance(t *testing.T, configuration string) workflow.DesiredCollectorInstance {
	t.Helper()
	instance := workflow.DesiredCollectorInstance{
		InstanceID: "osv-owned", CollectorKind: scope.CollectorVulnerabilityIntelligence,
		Mode: workflow.CollectorModeContinuous, Enabled: true, ClaimsEnabled: true,
		DisplayName: "osv-owned", Configuration: configuration,
	}
	if err := instance.Validate(); err != nil {
		t.Fatalf("owned fixture invalid: %v", err)
	}
	return instance
}

func (f publicAdvisoryProjectionFixture) reconcileAdvisories(t *testing.T, expected, desired int64, instances ...workflow.DesiredCollectorInstance) {
	t.Helper()
	if err := f.store.ReconcilePublicAdvisoryRegistrations(f.ctx, workflow.PublicAdvisoryPolicyReconcile{
		ExpectedRevision: expected, DesiredRevision: desired,
		ExpectedRoleRevision: scannerProofPolicyRevision, ExpectedDatabaseIdentity: scannerProofDatabaseIdentity,
		Instances: instances,
	}); err != nil {
		t.Fatalf("ReconcilePublicAdvisoryRegistrations(%d->%d): %v", expected, desired, err)
	}
}

// TestPublicAdvisoryProjectionOwnedInstanceCurrentLive is the #11715 P2
// regression: one coordinator tick against a contracted non-owner role leaves
// the public-advisory-owned row current, so the repair sweep has nothing to do
// and the satellite reader's answer equals core's list. Before migration 368
// the definer wrote no projection, the fence dropped the coordinator's upsert
// and repair, and every tick reported {Raced:1 NotCurrent:1}.
func TestPublicAdvisoryProjectionOwnedInstanceCurrentLive(t *testing.T) {
	f := newPublicAdvisoryProjectionFixture(t)
	owned := publicAdvisoryOwnedInstance(t, publicAdvisoryOwnedConfiguration)
	plain := workflow.DesiredCollectorInstance{
		InstanceID: "plain", CollectorKind: scope.CollectorGit,
		Mode: workflow.CollectorModeContinuous, Enabled: true, ClaimsEnabled: true,
		DisplayName: "plain", Configuration: `{"scan_interval":"1h"}`,
	}

	f.reconcileAdvisories(t, 0, 1, owned)
	if err := f.store.ReconcileCollectorInstances(f.ctx, time.Now().UTC(), []workflow.DesiredCollectorInstance{owned, plain}); err != nil {
		t.Fatalf("ReconcileCollectorInstances: %v", err)
	}
	repair, err := f.store.RepairCollectorInstanceProjections(f.ctx)
	if err != nil || repair != (workflow.CollectorInstanceProjectionRepair{}) {
		t.Fatalf("repair after one tick = %+v, %v; want nothing left to repair", repair, err)
	}
	row := projectionRow(t, f.ctx, f.admin, "osv-owned")
	if !row.current || !row.hosted.Valid || row.hosted.Bool ||
		row.intervalNS != (sql.NullInt64{Int64: int64(45 * time.Minute), Valid: true}) ||
		row.version.Int64 != collectorstore.CollectorInstanceProjectionVersion {
		t.Fatalf("owned row projection = %+v, want current, not extension hosted, 45m, version %d", row, collectorstore.CollectorInstanceProjectionVersion)
	}

	reader, _ := collectorInstanceProjectionReaderConn(t, f.ctx, f.admin)
	if projected, core := readProjectedInstances(t, f.ctx, reader), coreInstances(t, f.ctx, f.admin); !slices.Equal(projected, core) {
		t.Fatalf("projected set differs from core's list:\nprojected %+v\ncore      %+v", projected, core)
	}
}

// TestCollectorInstanceProjectionSweepClassifiesFencedAndCountsRefusedRowsLive
// pins the sweep's row outcomes and its backlog count against a contracted
// coordinator: a public-advisory-owned row the 254 fence hides is suppressed,
// not raced, and, being enabled and live, it is backlog; a disabled row and a
// deactivated row that are not current are repaired by the same pass but are
// never backlog, since the satellite reader does not refuse them.
func TestCollectorInstanceProjectionSweepClassifiesFencedAndCountsRefusedRowsLive(t *testing.T) {
	f := newPublicAdvisoryProjectionFixture(t)
	owned := publicAdvisoryOwnedInstance(t, publicAdvisoryOwnedConfiguration)
	// An older binary adopts the instance and sends no projection.
	if err := f.rawReconcile(t, 0, 1, f.rawAdvisoryElement(t, owned, false)); err != nil {
		t.Fatalf("projection-less adopt: %v", err)
	}
	if _, err := f.admin.ExecContext(f.ctx, `
INSERT INTO collector_instances (instance_id, collector_kind, mode, enabled, configuration, last_observed_at, deactivated_at, created_at, updated_at)
VALUES ('disabled', 'git', 'continuous', FALSE, '{"scan_interval":"45m"}', now(), now(), now(), now()),
       ('deactivated', 'git', 'continuous', TRUE, '{"scan_interval":"1h"}', now(), now(), now(), now())`); err != nil {
		t.Fatalf("seed rows without a projection: %v", err)
	}

	for pass := 1; pass <= 2; pass++ {
		got, err := f.store.RepairCollectorInstanceProjections(f.ctx)
		want := workflow.CollectorInstanceProjectionRepair{Suppressed: 1, NotCurrent: 1}
		if pass == 1 {
			want.Repaired = 2
		}
		if err != nil || got != want {
			t.Fatalf("pass %d = %+v, %v; want %+v", pass, got, err, want)
		}
	}
	for _, id := range []string{"disabled", "deactivated"} {
		if row := projectionRow(t, f.ctx, f.admin, id); !row.current {
			t.Fatalf("%s: %+v, want the sweep to repair a row the reader never refuses", id, row)
		}
	}
	if row := projectionRow(t, f.ctx, f.admin, "osv-owned"); row.current || row.hosted.Valid {
		t.Fatalf("owned row: %+v, want the fence to keep the sweep's write out", row)
	}

	// This binary's reconcile projects the owned row through the definer, and
	// the next pass has nothing left.
	f.reconcileAdvisories(t, 0, 1, owned)
	if got, err := f.store.RepairCollectorInstanceProjections(f.ctx); err != nil || got != (workflow.CollectorInstanceProjectionRepair{}) {
		t.Fatalf("pass after the definer backfill = %+v, %v; want nothing to repair", got, err)
	}
}

// publicAdvisorySecondOwnedConfiguration is a second osv instance with its own
// declared target, so two instances can be adopted by the public-advisory policy.
const publicAdvisorySecondOwnedConfiguration = `{"scan_interval":"30m","targets":[{"source":"osv","scope_id":"vuln-intel://osv/pypi","ecosystem":"PyPI","queries":[{"package":{"name":"requests","ecosystem":"PyPI"},"version":"2.0.0"}]}],"public_advisory_targets":[{"scope_id":"vuln-intel://osv/pypi","max_age_seconds":3600}]}`

func secondOwnedInstance(t *testing.T) workflow.DesiredCollectorInstance {
	t.Helper()
	instance := publicAdvisoryOwnedInstance(t, publicAdvisorySecondOwnedConfiguration)
	instance.InstanceID = "osv-owned-2"
	instance.DisplayName = "osv-owned-2"
	if err := instance.Validate(); err != nil {
		t.Fatalf("second owned fixture invalid: %v", err)
	}
	return instance
}

// legacyAckFixture is the terminal-failure fixture over the same database, so
// the live proof can compare the column-granted projected store with core's.
func (f publicAdvisoryProjectionFixture) legacyAckFixture(t *testing.T) *terminalFailureLiveFixture {
	t.Helper()
	tf := &terminalFailureLiveFixture{t: t, ctx: f.ctx, database: f.admin, asOf: time.Now().UTC().Truncate(time.Second)}
	tf.exec(`INSERT INTO workflow_runs (run_id, trigger_kind, status, created_at, updated_at)
VALUES ('run-8803', 'schedule', 'running', $1, $1)`, tf.asOf)
	return tf
}

// ownerBackfill runs the backfill the way bootstrap-data-plane does: over a
// connection whose role owns scanner_advisory_owned_instances.
func (f publicAdvisoryProjectionFixture) ownerBackfill(logs *bytes.Buffer) (workflow.CollectorInstanceProjectionRepair, error) {
	return workflowcontrol.BackfillCollectorInstanceProjections(f.ctx, SQLDB{DB: f.admin}, slog.New(slog.NewTextHandler(logs, nil)))
}

func (f publicAdvisoryProjectionFixture) nonOwnerBackfill(logs *bytes.Buffer) (workflow.CollectorInstanceProjectionRepair, error) {
	return workflowcontrol.BackfillCollectorInstanceProjections(f.ctx, SQLDB{DB: f.coordinator.db}, slog.New(slog.NewTextHandler(logs, nil)))
}

// TestOwnerRoleBackfillProjectsEnabledOwnedRowWithUndeclaredPolicyLive is the
// #11755 class 1 proof: an enabled owned instance an older binary adopted
// without a projection, whose policy is no longer declared so the definer is
// never called again.
func TestOwnerRoleBackfillProjectsEnabledOwnedRowWithUndeclaredPolicyLive(t *testing.T) {
	f := newPublicAdvisoryProjectionFixture(t)
	owned := publicAdvisoryOwnedInstance(t, publicAdvisoryOwnedConfiguration)
	if err := f.rawReconcile(t, 0, 1, f.rawAdvisoryElement(t, owned, false)); err != nil {
		t.Fatalf("projection-less adopt: %v", err)
	}
	tf := f.legacyAckFixture(t)
	tf.item("w1", string(scope.CollectorVulnerabilityIntelligence), "osv-owned", "scope-1", "failed_terminal", "auth_denied", true, 10*time.Minute)
	tf.ack(string(scope.CollectorVulnerabilityIntelligence), "osv-owned", "scope-1", "auth_denied", "w1", 10*time.Minute)
	core := collectorstore.NewTerminalFailureAckStore(SQLDB{DB: tf.database}, SQLDB{DB: tf.database})
	pool := tf.projectedStorePool()
	projected := collectorstore.NewProjectedTerminalFailureAckStore(SQLDB{DB: pool}, SQLDB{DB: pool})
	filter := collectorstore.TerminalFailureListFilter{CollectorKind: string(scope.CollectorVulnerabilityIntelligence), InstanceID: "osv-owned"}

	// The contracted coordinator cannot project the row: suppressed, and being
	// enabled and live it is refused backlog.
	got, err := f.store.RepairCollectorInstanceProjections(f.ctx)
	if want := (workflow.CollectorInstanceProjectionRepair{Suppressed: 1, NotCurrent: 1}); err != nil || got != want {
		t.Fatalf("coordinator sweep = %+v, %v; want %+v", got, err, want)
	}
	if _, err := projected.ListTerminalFailures(f.ctx, filter); !errors.Is(err, collectorstore.ErrCollectorInstanceProjectionNotCurrent) {
		t.Fatalf("projected list before the backfill: %v, want the not-current refusal", err)
	}

	var logs bytes.Buffer
	repair, err := f.ownerBackfill(&logs)
	if err != nil || repair.Repaired < 1 || repair.Suppressed != 0 || repair.NotCurrent != 0 || repair.AckedDisabledNotCurrent != 0 {
		t.Fatalf("owner backfill = %+v, %v; want at least one repaired row and nothing suppressed\nlogs: %s", repair, err, logs.String())
	}
	if row := projectionRow(t, f.ctx, f.admin, "osv-owned"); !row.current || !row.hosted.Valid || row.hosted.Bool ||
		row.intervalNS.Int64 != int64(45*time.Minute) || row.version.Int64 != collectorstore.CollectorInstanceProjectionVersion {
		t.Fatalf("owned row = %+v, want current, not extension hosted, 45m, version %d", row, collectorstore.CollectorInstanceProjectionVersion)
	}

	wantPage, err := core.ListTerminalFailures(f.ctx, filter)
	if err != nil {
		t.Fatalf("core list: %v", err)
	}
	gotPage, err := projected.ListTerminalFailures(f.ctx, filter)
	if err != nil || !slices.Equal(gotPage.Items, wantPage.Items) || gotPage.Truncated != wantPage.Truncated {
		t.Fatalf("projected list = %+v, %v; core %+v", gotPage, err, wantPage)
	}
	wantAcks, err := core.ListTerminalFailureAcks(f.ctx, collectorstore.TerminalFailureAckListFilter{})
	if err != nil {
		t.Fatalf("core acks: %v", err)
	}
	if gotAcks, err := projected.ListTerminalFailureAcks(f.ctx, collectorstore.TerminalFailureAckListFilter{}); err != nil || !slices.Equal(gotAcks, wantAcks) {
		t.Fatalf("projected acks = %+v, %v; core %+v", gotAcks, err, wantAcks)
	}
	if again, err := f.store.RepairCollectorInstanceProjections(f.ctx); err != nil || again != (workflow.CollectorInstanceProjectionRepair{}) {
		t.Fatalf("coordinator sweep after the backfill = %+v, %v; want nothing left", again, err)
	}
}

// TestOwnerRoleBackfillProjectsAcknowledgedDisabledOwnedRowLive is the #11755
// class 2 proof: a disabled owned instance removed from the policy before the
// upgrade, named by a hosted-sensitive acknowledgement, and a second disabled
// owned instance named only by a hosted-insensitive one.
func TestOwnerRoleBackfillProjectsAcknowledgedDisabledOwnedRowLive(t *testing.T) {
	f := newPublicAdvisoryProjectionFixture(t)
	owned, other := publicAdvisoryOwnedInstance(t, publicAdvisoryOwnedConfiguration), secondOwnedInstance(t)
	if err := f.rawReconcile(t, 0, 1, f.rawAdvisoryElement(t, owned, false), f.rawAdvisoryElement(t, other, false)); err != nil {
		t.Fatalf("projection-less adopt: %v", err)
	}
	// An older binary's next policy removed both: the definer disables them.
	if err := f.rawReconcile(t, 1, 2); err != nil {
		t.Fatalf("remove from policy: %v", err)
	}
	for _, id := range []string{"osv-owned", "osv-owned-2"} {
		var enabled bool
		if err := f.admin.QueryRowContext(f.ctx, `SELECT enabled FROM collector_instances WHERE instance_id = $1`, id).Scan(&enabled); err != nil || enabled {
			t.Fatalf("%s enabled = %t, %v; want the definer to have disabled it", id, enabled, err)
		}
	}
	const kind = string(scope.CollectorVulnerabilityIntelligence)
	tf := f.legacyAckFixture(t)
	// vendor_quota_exceeded bounds differently with and without the hosted
	// flag, so it is hosted-sensitive; auth_denied is a common class.
	tf.ack(kind, "osv-owned", "scope-sensitive", "vendor_quota_exceeded", "w-s", 30*time.Minute)
	tf.ack(kind, "osv-owned-2", "scope-insensitive", "auth_denied", "w-i", 30*time.Minute)
	core := collectorstore.NewTerminalFailureAckStore(SQLDB{DB: tf.database}, SQLDB{DB: tf.database})
	pool := tf.projectedStorePool()
	projected := collectorstore.NewProjectedTerminalFailureAckStore(SQLDB{DB: pool}, SQLDB{DB: pool})
	wantAcks, err := core.ListTerminalFailureAcks(f.ctx, collectorstore.TerminalFailureAckListFilter{})
	if err != nil || len(wantAcks) != 2 {
		t.Fatalf("core acks = %+v, %v; want both acknowledgements", wantAcks, err)
	}

	// Before the backfill the acknowledgements read refuses forever, and the
	// coordinator's sweep reports exactly the one hosted-sensitive instance.
	if _, err := projected.ListTerminalFailureAcks(f.ctx, collectorstore.TerminalFailureAckListFilter{}); !errors.Is(err, collectorstore.ErrCollectorInstanceProjectionNotCurrent) {
		t.Fatalf("projected acks before the backfill: %v, want ErrCollectorInstanceProjectionNotCurrent", err)
	}
	got, err := f.store.RepairCollectorInstanceProjections(f.ctx)
	if want := (workflow.CollectorInstanceProjectionRepair{Suppressed: 2, AckedDisabledNotCurrent: 1}); err != nil || got != want {
		t.Fatalf("coordinator sweep = %+v, %v; want %+v (the insensitive acknowledgement counts 0)", got, err, want)
	}

	var logs bytes.Buffer
	repair, err := f.ownerBackfill(&logs)
	if err != nil || repair.Repaired != 2 || repair.Suppressed != 0 || repair.AckedDisabledNotCurrent != 0 {
		t.Fatalf("owner backfill = %+v, %v; want both disabled rows repaired\nlogs: %s", repair, err, logs.String())
	}
	for _, id := range []string{"osv-owned", "osv-owned-2"} {
		if row := projectionRow(t, f.ctx, f.admin, id); !row.current {
			t.Fatalf("%s = %+v, want current after the owner backfill", id, row)
		}
	}
	if gotAcks, err := projected.ListTerminalFailureAcks(f.ctx, collectorstore.TerminalFailureAckListFilter{}); err != nil || !slices.Equal(gotAcks, wantAcks) {
		t.Fatalf("projected acks after the backfill = %+v, %v; core %+v", gotAcks, err, wantAcks)
	}
	if again, err := f.store.RepairCollectorInstanceProjections(f.ctx); err != nil || again != (workflow.CollectorInstanceProjectionRepair{}) {
		t.Fatalf("coordinator sweep after the backfill = %+v, %v; want nothing left and AckedDisabledNotCurrent 0", again, err)
	}
}

// TestNonOwnerBackfillFailsClosedAndOwnerRerunIsIdempotentLive pins the #11755
// fail-closed outcome: a non-owner run over a fence-suppressed row returns the
// typed error, and once the owner backfills, a second owner run repairs and
// suppresses nothing.
func TestNonOwnerBackfillFailsClosedAndOwnerRerunIsIdempotentLive(t *testing.T) {
	f := newPublicAdvisoryProjectionFixture(t)
	owned := publicAdvisoryOwnedInstance(t, publicAdvisoryOwnedConfiguration)
	if err := f.rawReconcile(t, 0, 1, f.rawAdvisoryElement(t, owned, false)); err != nil {
		t.Fatalf("projection-less adopt: %v", err)
	}

	var logs bytes.Buffer
	got, err := f.nonOwnerBackfill(&logs)
	var typed *workflowcontrol.CollectorInstanceProjectionBackfillSuppressedError
	if !errors.Is(err, workflowcontrol.ErrCollectorInstanceProjectionBackfillSuppressed) || !errors.As(err, &typed) || typed.Suppressed != 1 || got.Suppressed != 1 {
		t.Fatalf("non-owner backfill = %+v, %v; want the typed suppressed error with suppressed=1", got, err)
	}
	if row := projectionRow(t, f.ctx, f.admin, "osv-owned"); row.current {
		t.Fatalf("owned row = %+v, want the fence to keep the non-owner out", row)
	}

	logs.Reset()
	if repair, err := f.ownerBackfill(&logs); err != nil || repair.Repaired < 1 || repair.Suppressed != 0 {
		t.Fatalf("owner backfill = %+v, %v; want repaired >= 1 and suppressed 0", repair, err)
	}
	if repair, err := f.ownerBackfill(&logs); err != nil || repair.Repaired != 0 || repair.Suppressed != 0 || repair != (workflow.CollectorInstanceProjectionRepair{}) {
		t.Fatalf("second owner backfill = %+v, %v; want a no-op", repair, err)
	}
	if repair, err := f.nonOwnerBackfill(&logs); err != nil || repair != (workflow.CollectorInstanceProjectionRepair{}) {
		t.Fatalf("non-owner backfill after the owner's = %+v, %v; want nothing suppressed", repair, err)
	}
}
