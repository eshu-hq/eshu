// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"testing"
	"time"

	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// hostedActivationConfiguration is a complete component activation
// document: the stored configuration of an extension-hosted instance.
const hostedActivationConfiguration = `{"schema_version":"eshu.component.instance.v1","component_id":"vendor.example",` +
	`"component_version":"1.0.0","manifest_digest":"sha256:abc","config_handle":"h",` +
	`"runtime":{"sdk_protocol":"collector.sdk/v1alpha2","adapter":"oci"}}`

// hostedFailureClass bounds to the extension-defined token on a hosted
// instance and to unknown on a plain one.
const hostedFailureClass = "vendor_quota_exceeded"

const failureKind = "security_alert"

// failureSeed names the rows one collector-failure fixture planted. Every
// instance is security_alert with a 15 minute scan interval unless noted.
type failureSeed struct {
	// live has unresolved failures on scopeA and scopeB and a completed,
	// failure-free scopeNone.
	live, scopeA, scopeB, scopeNone string
	// off is disabled, stale is enabled with a projection made not current
	// after the repair, hosted is extension-hosted with a vendor-class
	// failure on scopeHosted and a hosted-sensitive acknowledgement on
	// scopeHostedAcked.
	off, stale, hosted, scopeHosted, scopeHostedAcked string
}

// seedFailures plants, under prefix, the instances and failed_terminal work
// items the acknowledge and read proofs use, makes every projection current
// through the coordinator's repair sweep, checks the hosted row's
// extension_hosted is TRUE, and then lets an old writer change the stale
// instance's configuration so its projection is no longer current.
func (db *liveDatabase) seedFailures(t *testing.T, prefix string) failureSeed {
	t.Helper()
	s := failureSeed{
		live: prefix + "-live", scopeA: prefix + "-sa", scopeB: prefix + "-sb", scopeNone: prefix + "-none",
		off: prefix + "-off", stale: prefix + "-stale", hosted: prefix + "-hosted",
		scopeHosted: prefix + "-sh", scopeHostedAcked: prefix + "-shk",
	}
	now := time.Now().UTC()
	run := prefix + "-run"
	db.exec(`INSERT INTO workflow_runs (run_id, trigger_kind, status, created_at, updated_at) VALUES ($1, 'schedule', 'running', $2, $2)`, run, now)
	const fifteen = `{"scan_interval": "15m"}`
	for _, inst := range []struct {
		id, configuration string
		enabled           bool
	}{
		{s.live, fifteen, true}, {s.off, fifteen, false}, {s.stale, fifteen, true}, {s.hosted, hostedActivationConfiguration, true},
	} {
		db.exec(`INSERT INTO collector_instances (instance_id, collector_kind, mode, enabled, configuration,
    last_observed_at, created_at, updated_at)
VALUES ($1, $2, 'continuous', $3, $4::jsonb, $5, $5, $5)`, inst.id, failureKind, inst.enabled, inst.configuration, now)
	}
	item := func(id, instance, scope, status, class string, age time.Duration) {
		var lastClass, lastOperation any
		if class != "" {
			lastClass, lastOperation = class, "list_org_alerts"
		}
		at := now.Add(-age)
		db.exec(`INSERT INTO workflow_work_items (work_item_id, run_id, collector_kind, collector_instance_id, scope_id,
    generation_id, status, last_failure_class, last_failure_operation, last_failure_message, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $1, $6, $7, $8, 'provider text that must never be read', $9, $9)`,
			id, run, failureKind, instance, scope, status, lastClass, lastOperation, at)
	}
	item(prefix+"-a1", s.live, s.scopeA, "failed_terminal", "auth_denied", 5*time.Minute)
	item(prefix+"-b1", s.live, s.scopeB, "failed_terminal", "rate_limited", 6*time.Minute)
	item(prefix+"-n1", s.live, s.scopeNone, "completed", "", 4*time.Minute)
	item(prefix+"-o1", s.off, s.scopeA, "failed_terminal", "auth_denied", 5*time.Minute)
	item(prefix+"-s1", s.stale, s.scopeA, "failed_terminal", "auth_denied", 5*time.Minute)
	item(prefix+"-h1", s.hosted, s.scopeHosted, "failed_terminal", hostedFailureClass, 5*time.Minute)
	item(prefix+"-h2", s.hosted, s.scopeHostedAcked, "failed_terminal", hostedFailureClass, 9*time.Minute)
	failureAt := now.Add(-9 * time.Minute)
	db.exec(`INSERT INTO collector_terminal_failure_acknowledgements (collector_kind, collector_instance_id, scope_id,
    failure_class, failure_at, work_item_id, reason, actor_class, actor_id_hash, acknowledged_at)
VALUES ($1, $2, $3, $4, $5, $6, 'expected on purpose', 'admin_token', 'hash-1', $7)`,
		failureKind, s.hosted, s.scopeHostedAcked, hostedFailureClass, failureAt, prefix+"-h2", failureAt.Add(time.Minute))

	if _, err := storagepostgres.NewWorkflowControlStore(storagepostgres.SQLDB{DB: db.admin}).RepairCollectorInstanceProjections(db.ctx); err != nil {
		t.Fatalf("repair seeded projections: %v", err)
	}
	var hosted, current bool
	if err := db.admin.QueryRowContext(db.ctx, `SELECT COALESCE(extension_hosted, FALSE), projection_current
FROM collector_instances WHERE instance_id = $1`, s.hosted).Scan(&hosted, &current); err != nil {
		t.Fatalf("read hosted projection: %v", err)
	}
	if !hosted || !current {
		t.Fatalf("hosted instance extension_hosted=%t projection_current=%t, want both TRUE", hosted, current)
	}
	db.makeNotCurrent(t, s.stale)
	db.exec(`ANALYZE collector_instances, workflow_work_items, collector_terminal_failure_acknowledgements, admin_replay_requests`)
	return s
}

// makeNotCurrent changes an instance's configuration the way an older
// writer does, leaving its projection stale, and checks it is not current.
func (db *liveDatabase) makeNotCurrent(t *testing.T, instance string) {
	t.Helper()
	db.exec(`UPDATE collector_instances SET configuration = configuration || '{"note": "old writer"}'::jsonb WHERE instance_id = $1`, instance)
	var current bool
	if err := db.admin.QueryRowContext(db.ctx, `SELECT projection_current FROM collector_instances WHERE instance_id = $1`, instance).Scan(&current); err != nil {
		t.Fatalf("read projection_current of %s: %v", instance, err)
	}
	if current {
		t.Fatalf("instance %s is still projection_current after an old-writer change", instance)
	}
}

// ackRowCount counts the acknowledgement rows of one instance as the admin.
func (db *liveDatabase) ackRowCount(t *testing.T, instance string) int {
	t.Helper()
	var n int
	if err := db.admin.QueryRowContext(db.ctx,
		`SELECT count(*) FROM collector_terminal_failure_acknowledgements WHERE collector_instance_id = $1`, instance).Scan(&n); err != nil {
		t.Fatalf("count acknowledgements of %s: %v", instance, err)
	}
	return n
}

// ledgerKeyStatus is the admin_replay_requests status of key, or "" with no row.
func (db *liveDatabase) ledgerKeyStatus(t *testing.T, key string) string {
	t.Helper()
	var status string
	err := db.admin.QueryRowContext(db.ctx, `SELECT COALESCE(max(status), '') FROM admin_replay_requests WHERE idempotency_key = $1`, key).Scan(&status)
	if err != nil {
		t.Fatalf("read ledger row %s: %v", key, err)
	}
	return status
}
