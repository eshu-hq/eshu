// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"errors"
	"net/http"
	"slices"

	"github.com/eshu-hq/eshu/go/internal/query"
)

// ScopeRetirements is the operator standalone non-repository collector scope
// retirement route (#12770), POST /api/v0/admin/scope-retirements and
// GET /api/v0/admin/scope-retirements/{id}.
const ScopeRetirements OperationID = "scope_retirements"

// MountScopeRetirements registers POST /api/v0/admin/scope-retirements and
// GET /api/v0/admin/scope-retirements/{id} on mux behind core's
// RequireSharedPrincipal guard, backed by query.NewCoreAdminScopeRetirementHandler.
// The API process never writes to Neo4j: dry-run previews return Postgres counts
// (graph nil here), and dry_run=false marks and fences tombstones in Postgres
// for the reducer lease runner to retract and purge asynchronously.
func MountScopeRetirements(mux *http.ServeMux, deps Deps) error {
	if mux == nil {
		return errors.New("mount scope retirements: nil mux")
	}
	query.NewCoreAdminScopeRetirementHandler(deps.DB, nil, deps.Audit).
		MountScopeRetirements(mux)
	return nil
}

// scopeRetirementsGrants is the least-privilege Postgres role manifest for
// standalone collector scope retirement (#12770): dry-run preview counts,
// orphan precondition checks, FOR NO KEY UPDATE scope fencing, tombstone
// insert/resume, status readback, and the SECURITY INVOKER trigger fired when
// nulling ingestion_scopes.active_generation_id. No DELETE grants are held
// because Postgres purge executes in the reducer runner.
var scopeRetirementsGrants = slices.Concat(
	scopeRetirementTombstoneGrants,
	scopeRetirementScopeAndPreviewGrants,
	retirementFenceTriggerGrants,
)

var scopeRetirementTombstoneGrants = []Grant{
	{Kind: ObjectSchema, Schema: "public", Privilege: PrivilegeUsage},
	{
		Kind: ObjectTable, Schema: "public", Table: "scope_retirements", Privilege: PrivilegeInsert,
		Columns: []string{
			"actor_class", "actor_id_hash", "captured_generation_ids", "collector_kind",
			"generation_ids_hash", "idempotency_key_hash", "next_attempt_at", "phase",
			"reason_code", "reason_hash", "requested_at", "retirement_id", "scope_id",
			"scope_id_hash", "state", "updated_at",
		},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "scope_retirements", Privilege: PrivilegeSelect,
		Columns: []string{
			"attempt_count", "captured_generation_ids", "collector_kind", "graph_nodes_deleted",
			"graph_relationships_deleted", "graph_step_cursor", "idempotency_key_hash",
			"last_error_class", "phase", "requested_at", "retired_at", "retirement_id",
			"rows_deleted", "scope_id", "scope_id_hash", "state", "updated_at",
		},
	},
}

var scopeRetirementScopeAndPreviewGrants = []Grant{
	{
		Kind: ObjectTable, Schema: "public", Table: "ingestion_scopes", Privilege: PrivilegeSelect,
		Columns: []string{"collector_kind", "parent_scope_id", "scope_id", "scope_kind"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "ingestion_scopes", Privilege: PrivilegeUpdate,
		Columns: []string{"active_generation_id"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "scope_generations", Privilege: PrivilegeSelect,
		Columns: []string{"generation_id", "scope_id", "status"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "scope_generations", Privilege: PrivilegeUpdate,
		Columns: []string{"status", "superseded_at"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "fact_records", Privilege: PrivilegeSelect,
		Columns: []string{"scope_id"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "fact_work_items", Privilege: PrivilegeSelect,
		Columns: []string{"scope_id", "status"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "workflow_work_items", Privilege: PrivilegeSelect,
		Columns: []string{"scope_id", "status"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "shared_projection_intents", Privilege: PrivilegeSelect,
		Columns: []string{"scope_id"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "shared_projection_unroutable_intents", Privilege: PrivilegeSelect,
		Columns: []string{"scope_id"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "collector_generation_dead_letters", Privilege: PrivilegeSelect,
		Columns: []string{"scope_id"},
	},
}
