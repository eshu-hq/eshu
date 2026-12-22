// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11755 disposable PostgreSQL 18 proof of the owner-role collector_instances projection backfill (BackfillCollectorInstanceProjections, run by bootstrap-data-plane) for the two legacy classes the migration 254 fence hides from a contracted non-owner coordinator: an enabled public-advisory-owned row whose policy is no longer declared (coordinator sweep suppressed=1, not_current=1; owner backfill makes it current and the column-granted projected store then equals core's), and a disabled owned row named by a hosted-sensitive acknowledgement (ListTerminalFailureAcks refuses with ErrCollectorInstanceProjectionNotCurrent, the sweep counts acked_disabled_not_current=1 and counts a second disabled owned row that only an insensitive acknowledgement names as 0; the owner backfill clears both and the projected acks read equals core's); a non-owner backfill with a suppressed row fails with the typed error while a second owner backfill is a no-op; isolated bootstrapped database per test
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"bytes"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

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
	return BackfillCollectorInstanceProjections(f.ctx, SQLDB{DB: f.admin}, slog.New(slog.NewTextHandler(logs, nil)))
}

func (f publicAdvisoryProjectionFixture) nonOwnerBackfill(logs *bytes.Buffer) (workflow.CollectorInstanceProjectionRepair, error) {
	return BackfillCollectorInstanceProjections(f.ctx, SQLDB{DB: f.coordinator.db}, slog.New(slog.NewTextHandler(logs, nil)))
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
	core, projected := tf.ackStore(), tf.projectedStore(tf.projectedStorePool())
	filter := TerminalFailureListFilter{CollectorKind: string(scope.CollectorVulnerabilityIntelligence), InstanceID: "osv-owned"}

	// The contracted coordinator cannot project the row: suppressed, and being
	// enabled and live it is refused backlog.
	got, err := f.store.RepairCollectorInstanceProjections(f.ctx)
	if want := (workflow.CollectorInstanceProjectionRepair{Suppressed: 1, NotCurrent: 1}); err != nil || got != want {
		t.Fatalf("coordinator sweep = %+v, %v; want %+v", got, err, want)
	}
	if _, err := projected.ListTerminalFailures(f.ctx, filter); !errors.Is(err, ErrCollectorInstanceProjectionNotCurrent) {
		t.Fatalf("projected list before the backfill: %v, want the not-current refusal", err)
	}

	var logs bytes.Buffer
	repair, err := f.ownerBackfill(&logs)
	if err != nil || repair.Repaired < 1 || repair.Suppressed != 0 || repair.NotCurrent != 0 || repair.AckedDisabledNotCurrent != 0 {
		t.Fatalf("owner backfill = %+v, %v; want at least one repaired row and nothing suppressed\nlogs: %s", repair, err, logs.String())
	}
	if row := projectionRow(t, f.ctx, f.admin, "osv-owned"); !row.current || !row.hosted.Valid || row.hosted.Bool ||
		row.intervalNS.Int64 != int64(45*time.Minute) || row.version.Int64 != CollectorInstanceProjectionVersion {
		t.Fatalf("owned row = %+v, want current, not extension hosted, 45m, version %d", row, CollectorInstanceProjectionVersion)
	}

	wantPage, err := core.ListTerminalFailures(f.ctx, filter)
	if err != nil {
		t.Fatalf("core list: %v", err)
	}
	gotPage, err := projected.ListTerminalFailures(f.ctx, filter)
	if err != nil || !slices.Equal(gotPage.Items, wantPage.Items) || gotPage.Truncated != wantPage.Truncated {
		t.Fatalf("projected list = %+v, %v; core %+v", gotPage, err, wantPage)
	}
	wantAcks, err := core.ListTerminalFailureAcks(f.ctx, TerminalFailureAckListFilter{})
	if err != nil {
		t.Fatalf("core acks: %v", err)
	}
	if gotAcks, err := projected.ListTerminalFailureAcks(f.ctx, TerminalFailureAckListFilter{}); err != nil || !slices.Equal(gotAcks, wantAcks) {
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
	core, projected := tf.ackStore(), tf.projectedStore(tf.projectedStorePool())
	wantAcks, err := core.ListTerminalFailureAcks(f.ctx, TerminalFailureAckListFilter{})
	if err != nil || len(wantAcks) != 2 {
		t.Fatalf("core acks = %+v, %v; want both acknowledgements", wantAcks, err)
	}

	// Before the backfill the acknowledgements read refuses forever, and the
	// coordinator's sweep reports exactly the one hosted-sensitive instance.
	if _, err := projected.ListTerminalFailureAcks(f.ctx, TerminalFailureAckListFilter{}); !errors.Is(err, ErrCollectorInstanceProjectionNotCurrent) {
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
	if gotAcks, err := projected.ListTerminalFailureAcks(f.ctx, TerminalFailureAckListFilter{}); err != nil || !slices.Equal(gotAcks, wantAcks) {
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
	var typed *CollectorInstanceProjectionBackfillSuppressedError
	if !errors.Is(err, ErrCollectorInstanceProjectionBackfillSuppressed) || !errors.As(err, &typed) || typed.Suppressed != 1 || got.Suppressed != 1 {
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
