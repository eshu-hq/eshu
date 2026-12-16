// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"errors"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query"
)

// WorkflowRetireUnclaimed is the never-claimed workflow work item retirement
// (eshu-hq/eshu-api#336), POST /api/v0/admin/workflow-retire-unclaimed.
const WorkflowRetireUnclaimed OperationID = "workflow_retire_unclaimed"

// MountWorkflowRetireUnclaimed registers POST
// /api/v0/admin/workflow-retire-unclaimed on mux behind core's
// RequireSharedPrincipal guard, backed by the Postgres admin store core
// itself uses, over deps.DB. It adds no SQL, auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing. A nil deps.DB still mounts the
// route. Mounting twice on one mux, or on a mux that also carries core's
// full admin Mount, panics in http.ServeMux.
func MountWorkflowRetireUnclaimed(mux *http.ServeMux, deps Deps) error {
	if mux == nil {
		return errors.New("mount workflow retire unclaimed: nil mux")
	}
	handler := &query.AdminHandler{
		Store: query.NewPostgresAdminStore(deps.DB, deps.Instruments),
		Audit: deps.Audit,
	}
	handler.MountRetireUnclaimedWorkflowItems(mux)
	return nil
}

// workflowRetireUnclaimedGrants is the role manifest for the retirement: the
// gate probe and the retire statement, plus the two invoker-rights UPDATE
// triggers on workflow_work_items. The guard trigger's registration read is
// needed only under a generic plan, which is why the live proof pins
// plan_cache_mode. Migration 372 (eshu-hq/eshu#11800) scopes that trigger so
// a retire never enters it; the registrations row stays, marked RetiredBy,
// until 372 is applied in every target environment.
var workflowRetireUnclaimedGrants = []Grant{
	{Kind: ObjectSchema, Schema: "public", Privilege: PrivilegeUsage},
	{
		Kind: ObjectTable, Schema: "public", Table: "collector_instances", Privilege: PrivilegeSelect,
		Columns: []string{"claims_enabled", "collector_kind", "deactivated_at", "enabled", "instance_id"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "workflow_work_items", Privilege: PrivilegeSelect,
		Columns: []string{
			"attempt_count", "collector_instance_id", "collector_kind", "current_claim_id",
			"scope_id", "status", "updated_at", "work_item_id",
		},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "workflow_work_items", Privilege: PrivilegeUpdate,
		Columns: []string{
			"current_claim_id", "current_owner_id", "last_failure_class", "last_failure_message",
			"last_failure_operation", "last_failure_terminal", "lease_expires_at", "status", "updated_at",
		},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "scanner_advisory_public_registrations", Privilege: PrivilegeSelect,
		Columns:   []string{"active", "advisory_scope_id", "collector_instance_id"},
		Trigger:   "scanner_public_advisory_completion_guard",
		RetiredBy: "372_scanner_public_advisory_completion_guard_when.sql",
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "scanner_image_target_attempts", Privilege: PrivilegeSelect,
		Columns: []string{"scan_scope_id", "work_item_id"},
		Trigger: "workflow_scanner_image_attempt_state",
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "scanner_image_target_attempts", Privilege: PrivilegeUpdate,
		Columns: []string{"finished_at", "status"},
		Trigger: "workflow_scanner_image_attempt_state",
	},
}
