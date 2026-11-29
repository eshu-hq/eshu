// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"errors"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query"
	pgstorage "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// CollectorFailuresAcknowledge is the operator acknowledgement of a
// collector terminal failure (eshu-hq/eshu-api#320), POST
// /api/v0/admin/collector-failures/acknowledge.
const CollectorFailuresAcknowledge OperationID = "collector_failures_acknowledge"

// MountCollectorFailuresAcknowledge registers only POST
// /api/v0/admin/collector-failures/acknowledge on mux, behind core's
// RequireSharedPrincipal guard, through core's acknowledgement handler. The
// two acknowledgement reads are not mounted. The store is core's
// TerminalFailureAckStore with the projected instance source
// (pgstorage.NewProjectedTerminalFailureAckStore), so the role never reads
// collector_instances.configuration; the idempotency ledger is core's admin
// store. Both run over deps.DB, as one role. The body's idempotency_key stays
// mandatory. The mount adds no SQL, auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing. A nil deps.DB still mounts
// the route, and a shared principal then gets core's 503 "collector terminal
// failure acknowledgement is not configured". Mounting twice on one mux, or
// on a mux that also carries core's full acknowledgement Mount, panics in
// http.ServeMux.
func MountCollectorFailuresAcknowledge(mux *http.ServeMux, deps Deps) error {
	if mux == nil {
		return errors.New("mount collector failures acknowledge: nil mux")
	}
	handler := &query.AdminTerminalFailureHandler{Audit: deps.Audit, Instruments: deps.Instruments}
	if deps.DB != nil {
		writer := pgstorage.SQLDB{DB: deps.DB}
		handler.Acknowledger = pgstorage.NewProjectedTerminalFailureAckStore(writer, writer)
		handler.Ledger = query.NewPostgresAdminStore(deps.DB, deps.Instruments)
	}
	handler.MountAcknowledge(mux)
	return nil
}

// collectorFailuresAcknowledgeGrants is the role manifest for the
// acknowledgement: the projected instance read and the failure target read
// (before the claim and again inside the transaction), the ledger claim,
// existing-row read and finalize on admin_replay_requests, and the
// acknowledgement upsert. The upsert's ON CONFLICT DO UPDATE reads every
// EXCLUDED column, so the role holds SELECT on all eleven columns it
// inserts, reason and actor_id_hash included. No trigger fires on either
// written table.
var collectorFailuresAcknowledgeGrants = []Grant{
	{Kind: ObjectSchema, Schema: "public", Privilege: PrivilegeUsage},
	{
		Kind: ObjectTable, Schema: "public", Table: "collector_instances", Privilege: PrivilegeSelect,
		Columns: collectorInstanceProjectionColumns(),
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "workflow_work_items", Privilege: PrivilegeSelect,
		Columns: workflowFailureColumns(),
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "collector_terminal_failure_acknowledgements", Privilege: PrivilegeInsert,
		Columns: acknowledgementWriteColumns(),
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "collector_terminal_failure_acknowledgements", Privilege: PrivilegeSelect,
		Columns: acknowledgementWriteColumns(),
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "collector_terminal_failure_acknowledgements", Privilege: PrivilegeUpdate,
		Columns: []string{
			"acknowledged_at", "actor_class", "actor_id_hash", "correlation_id", "failure_at",
			"failure_class", "reason", "work_item_id",
		},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "admin_replay_requests", Privilege: PrivilegeInsert,
		Columns: []string{"created_at", "idempotency_key", "request_fingerprint", "status"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "admin_replay_requests", Privilege: PrivilegeSelect,
		Columns: []string{"idempotency_key", "replayed_count", "request_fingerprint", "status", "work_item_ids"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "admin_replay_requests", Privilege: PrivilegeUpdate,
		Columns: []string{"completed_at", "replayed_count", "status", "work_item_ids"},
	},
}

// collectorInstanceProjectionColumns are the collector_instances columns the
// projected instance read names: the key, the active state, and the
// migration 367 projection. Never configuration or the projection digest.
func collectorInstanceProjectionColumns() []string {
	return []string{
		"collector_kind", "deactivated_at", "enabled", "extension_hosted", "instance_id",
		"projection_current", "scan_interval_ns",
	}
}

// workflowFailureColumns are the workflow_work_items columns the failure
// target and list reads name. Never last_failure_message or
// last_failure_status_code.
func workflowFailureColumns() []string {
	return []string{
		"collector_instance_id", "collector_kind", "last_failure_class", "last_failure_operation",
		"scope_id", "status", "updated_at", "work_item_id",
	}
}

// acknowledgementWriteColumns are the eleven columns the acknowledgement
// upsert inserts.
func acknowledgementWriteColumns() []string {
	return []string{
		"acknowledged_at", "actor_class", "actor_id_hash", "collector_instance_id", "collector_kind",
		"correlation_id", "failure_at", "failure_class", "reason", "scope_id", "work_item_id",
	}
}
