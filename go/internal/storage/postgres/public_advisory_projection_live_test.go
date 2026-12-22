// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11715 disposable PostgreSQL 18 proof that reconcile_public_advisories_v1 (migration 368) projects extension_hosted and the scan interval onto a public-advisory-owned collector_instances row that the migration 254 fence hides from a contracted non-owner coordinator: after one tick the owned row is current with the golden values, the repair sweep finds nothing, and the column-granted reader read equals core's list; and the sweep counts a fenced owned row as suppressed rather than raced and as refused backlog, repairs disabled and deactivated rows without counting them, and finds nothing after the definer backfills the owned row; isolated bootstrapped database per test
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// publicAdvisoryProjectionFixture is a bootstrapped database with the three
// contracted scanner principals and a store that runs as the non-owner
// authority-control coordinator, the role the 254 fence suppresses.
type publicAdvisoryProjectionFixture struct {
	ctx         context.Context
	admin       *sql.DB
	coordinator *scannerProofRole
	store       *WorkflowControlStore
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
		store: NewWorkflowControlStore(SQLDB{DB: principals.coordinator.db}),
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
		row.version.Int64 != CollectorInstanceProjectionVersion {
		t.Fatalf("owned row projection = %+v, want current, not extension hosted, 45m, version %d", row, CollectorInstanceProjectionVersion)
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
