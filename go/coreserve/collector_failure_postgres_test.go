// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	apilibadmin "github.com/eshu-hq/eshu/go/apilib/admin"

	"github.com/eshu-hq/eshu/go/coreserve"
)

const (
	failureKind       = "security_alert"
	ackCounter        = "eshu_dp_collector_terminal_failure_acknowledgements_total"
	fifteenMinutesNS  = int64(15 * time.Minute)
	failureConfigJSON = `{"scan_interval": "15m"}`
)

// TestAdminCollectorFailureConsumerLive mounts the acknowledgement over its
// own role and reads through NewCollectorFailureReader over the read-only
// reader role, both built from the exported surface only. The reader lists
// the failure unacknowledged, the acknowledgement is recorded once and then
// answered as a duplicate, the reader then lists it, and a write through the
// reader pool is refused with 42501.
//
// The migration 367 projection is written by SQL here, as a consumer
// fixture; core's own proofs derive it with the coordinator's repair sweep
// and stay the derivation authority. It needs a database already
// bootstrapped by core at the pinned parent commit and the disposable
// opt-in; see openLiveConsumer.
func TestAdminCollectorFailureConsumerLive(t *testing.T) {
	c := openLiveConsumer(t)
	ctx := c.ctx
	instruments, metrics := meteredInstruments(t)
	audit := c.auditAppender(t, instruments)
	ackMux := http.NewServeMux()
	deps := coreserve.AdminMutationDeps{
		DB:          c.rolePool(t, operationGrants(t, coreserve.AdminMutationCollectorFailuresAcknowledge)),
		Audit:       audit,
		Instruments: instruments,
	}
	if err := coreserve.MountAdminCollectorFailuresAcknowledge(ackMux, deps); err != nil {
		t.Fatalf("mount acknowledge: %v", err)
	}
	readerPool := c.rolePool(t, coreserve.CollectorFailureReadGrants())
	store := coreserve.NewCollectorFailureReader(readerPool)

	prefix := "coreserve-" + randomSuffix(t)
	instance, scope, item := seedCollectorFailure(t, c, prefix)
	listFilter := apilibadmin.TerminalFailureListFilter{CollectorKind: failureKind, InstanceID: instance}

	page, err := store.ListTerminalFailures(ctx, listFilter)
	if err != nil {
		t.Fatalf("ListTerminalFailures before acknowledge: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].WorkItemID != item || page.Items[0].Acknowledged {
		t.Fatalf("failures before acknowledge = %+v; want one unacknowledged item %s", page.Items, item)
	}
	if page.Items[0].FailureClass != "auth_denied" || page.Items[0].FailureOperation != "list_org_alerts" {
		t.Errorf("listed class/operation = %q/%q; want auth_denied/list_org_alerts", page.Items[0].FailureClass, page.Items[0].FailureOperation)
	}

	auditBefore := countRows(ctx, t, c.admin, `SELECT count(*) FROM governance_audit_events`)
	ackBody := map[string]any{
		"collector_kind": failureKind, "instance_id": instance, "scope_id": scope,
		"reason": "expected during the coreserve consumer proof", "idempotency_key": prefix + "-ack",
	}
	for _, want := range []string{"acknowledged", "duplicate"} {
		code, body := postAdminLive(t, ackMux, acknowledgeRoute, ackBody)
		var resp struct {
			Status string `json:"status"`
		}
		if err := json.Unmarshal(body, &resp); err != nil || code != http.StatusOK || resp.Status != want {
			t.Fatalf("acknowledge = %d %s (%v); want 200 status %q", code, body, err, want)
		}
	}
	if got := countRowsArg(t, c, `SELECT count(*) FROM collector_terminal_failure_acknowledgements WHERE collector_instance_id = $1`, instance); got != 1 {
		t.Errorf("acknowledgement rows = %d; want 1", got)
	}

	acks, err := store.ListTerminalFailureAcks(ctx, apilibadmin.TerminalFailureAckListFilter{CollectorKind: failureKind, InstanceID: instance})
	if err != nil {
		t.Fatalf("ListTerminalFailureAcks: %v", err)
	}
	if len(acks) != 1 || acks[0].WorkItemID != item || acks[0].ScopeID != scope || acks[0].Reason != ackBody["reason"] {
		t.Fatalf("acknowledgements = %+v; want one for %s on %s with the operator reason", acks, item, scope)
	}
	page, err = store.ListTerminalFailures(ctx, listFilter)
	if err != nil {
		t.Fatalf("ListTerminalFailures after acknowledge: %v", err)
	}
	if len(page.Items) != 1 || !page.Items[0].Acknowledged {
		t.Fatalf("failures after acknowledge = %+v; want the item acknowledged", page.Items)
	}

	if got := countRows(ctx, t, c.admin, `SELECT count(*) FROM governance_audit_events`) - auditBefore; got != 2 {
		t.Errorf("governance audit events grew by %d; want 2 (acknowledged, duplicate)", got)
	}
	if got := counterSum(t, metrics, ackCounter); got != 2 {
		t.Errorf("%s = %d; want 2 (acknowledged, duplicate)", ackCounter, got)
	}

	_, err = readerPool.ExecContext(ctx, `UPDATE collector_terminal_failure_acknowledgements SET reason = 'edited' WHERE work_item_id = $1`, item)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("write through the reader pool = %v; want SQLSTATE 42501", err)
	}
}

// seedCollectorFailure plants one enabled security_alert instance with a
// current migration 367 projection and one failed_terminal work item five
// minutes old, and returns the instance, scope, and work item ids. It fails
// unless projection_current is TRUE before any request.
func seedCollectorFailure(t *testing.T, c *liveConsumer, prefix string) (instance, scope, item string) {
	t.Helper()
	instance, scope, item = prefix+"-instance", prefix+"-scope", prefix+"-item"
	run := prefix + "-run"
	now := time.Now().UTC()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := c.admin.ExecContext(c.ctx, query, args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	exec(`INSERT INTO workflow_runs (run_id, trigger_kind, status, created_at, updated_at) VALUES ($1, 'schedule', 'running', $2, $2)`, run, now)
	exec(`INSERT INTO collector_instances (instance_id, collector_kind, mode, enabled, configuration, last_observed_at,
    created_at, updated_at, extension_hosted, scan_interval_ns, projection_version, projection_source_sha256)
VALUES ($1, $2, 'continuous', TRUE, $3::jsonb, $4, $4, $4, FALSE, $5, 1, collector_instance_configuration_sha256($3::jsonb))`,
		instance, failureKind, failureConfigJSON, now, fifteenMinutesNS)
	var current bool
	if err := c.admin.QueryRowContext(c.ctx, `SELECT projection_current FROM collector_instances WHERE instance_id = $1`, instance).Scan(&current); err != nil {
		t.Fatalf("read projection_current: %v", err)
	}
	if !current {
		t.Fatal("seeded instance projection_current = FALSE; the migration 367 fixture no longer matches the pinned core")
	}
	at := now.Add(-5 * time.Minute)
	exec(`INSERT INTO workflow_work_items (work_item_id, run_id, collector_kind, collector_instance_id, scope_id,
    generation_id, status, last_failure_class, last_failure_operation, last_failure_message, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $1, 'failed_terminal', 'auth_denied', 'list_org_alerts', 'provider text that must never be read', $6, $6)`,
		item, run, failureKind, instance, scope, at)
	return instance, scope, item
}
