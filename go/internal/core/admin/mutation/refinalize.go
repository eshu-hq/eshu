// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query"
)

// Refinalize is the scope projection re-enqueue and rebuild reset
// (eshu-hq/eshu-api#328), POST /api/v0/admin/refinalize.
const Refinalize OperationID = "refinalize"

// MountRefinalize registers POST /api/v0/admin/refinalize on mux behind
// core's RequireSharedPrincipal guard, backed by the recovery port core
// itself uses (query.NewCoreAdminRecovery) over deps.DB. deps.Instruments
// reaches the handler (the skipped-scope counter) and the recovery store
// (the delta-active counter), as in core. The handler appends no audit
// event, so deps.Audit is ignored. It adds no SQL, auth, or telemetry of its
// own, and no drain or fence budget: core's defaults apply.
//
// A nil mux is an error and registers nothing. A nil deps.DB still mounts the
// route, which then answers core's 503 "recovery handler not configured".
// Mounting twice on one mux, or on a mux that also carries core's full admin
// Mount, panics in http.ServeMux.
func MountRefinalize(mux *http.ServeMux, deps Deps) error {
	if mux == nil {
		return errors.New("mount refinalize: nil mux")
	}
	port, err := query.NewCoreAdminRecovery(deps.DB, deps.Instruments)
	if err != nil {
		return fmt.Errorf("mount refinalize: %w", err)
	}
	handler := &query.AdminHandler{Recovery: port, Instruments: deps.Instruments}
	handler.MountRefinalize(mux)
	return nil
}

// refinalizeGrants is the role manifest for core's refinalize transaction,
// which recover-generations runs too: the affected-generation read, the
// in-flight reducer drain and its sample, the reducer claim fence (ordered
// per-target-scope FOR NO KEY UPDATE row locks on fact_work_items), the
// projector re-enqueue upsert with its RETURNING list, the reindex watermark
// upsert for delta-active git scopes, the succeeded-reducer delete, the intent
// reopen, the readiness phase and acceptance deletes, and the relationship
// generation retirement behind its live-lease guard.
//
// The re-enqueue keeps attempt_count, the projector claim fence (#11185): its
// DO UPDATE reads the existing count into replay_attempt_baseline, so the
// role holds SELECT on attempt_count and no UPDATE on it.
//
// The three DELETE rows are table-level because PostgreSQL has no column
// DELETE; the fact_work_items DELETE row authorizes the succeeded-reducer
// delete. No write trigger needs a row; the live proof accounts for each one.
var refinalizeGrants = []Grant{
	{Kind: ObjectSchema, Schema: "public", Privilege: PrivilegeUsage},
	{
		Kind: ObjectTable, Schema: "public", Table: "ingestion_scopes", Privilege: PrivilegeSelect,
		Columns: []string{"active_generation_id", "scope_id", "status"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "scope_generations", Privilege: PrivilegeSelect,
		Columns: []string{"generation_id", "ingested_at", "is_delta", "scope_id", "status"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "fact_work_items", Privilege: PrivilegeSelect,
		Columns: []string{
			"attempt_count", "claim_until", "generation_id", "reopened_at", "scope_id", "stage", "status", "updated_at",
			"visible_at", "work_item_id",
		},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "fact_work_items", Privilege: PrivilegeInsert,
		Columns: []string{
			"admission_wait_attempts", "attempt_count", "claim_until", "created_at", "domain", "failure_class",
			"failure_details", "failure_message", "generation_id", "last_attempt_at", "lease_owner", "next_attempt_at",
			"payload", "scope_id", "source_paced_waits", "stage", "status", "updated_at", "visible_at", "work_item_id",
		},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "fact_work_items", Privilege: PrivilegeUpdate,
		Columns: []string{
			"admission_wait_attempts", "claim_until", "failure_class", "failure_details", "failure_message",
			"lease_owner", "reopened_at", "replay_attempt_baseline", "source_paced_waits", "status", "updated_at",
			"visible_at",
		},
	},
	{Kind: ObjectTable, Schema: "public", Table: "fact_work_items", Privilege: PrivilegeDelete},
	{
		Kind: ObjectTable, Schema: "public", Table: "repository_reindex_requests", Privilege: PrivilegeInsert,
		Columns: []string{"requested_at", "scope_id"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "repository_reindex_requests", Privilege: PrivilegeSelect,
		Columns: []string{"requested_at", "scope_id"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "repository_reindex_requests", Privilege: PrivilegeUpdate,
		Columns: []string{"requested_at"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "shared_projection_intents", Privilege: PrivilegeSelect,
		Columns: []string{"completed_at", "generation_id", "scope_id"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "shared_projection_intents", Privilege: PrivilegeUpdate,
		Columns: []string{"completed_at", "reopened_at"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "graph_projection_phase_state", Privilege: PrivilegeSelect,
		Columns: []string{"generation_id", "keyspace", "scope_id"},
	},
	{Kind: ObjectTable, Schema: "public", Table: "graph_projection_phase_state", Privilege: PrivilegeDelete},
	{
		Kind: ObjectTable, Schema: "public", Table: "shared_projection_acceptance", Privilege: PrivilegeSelect,
		Columns: []string{"generation_id", "scope_id"},
	},
	{Kind: ObjectTable, Schema: "public", Table: "shared_projection_acceptance", Privilege: PrivilegeDelete},
	{
		Kind: ObjectTable, Schema: "public", Table: "relationship_generations", Privilege: PrivilegeSelect,
		Columns: []string{"generation_id", "scope", "status"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "relationship_generations", Privilege: PrivilegeUpdate,
		Columns: []string{"status"},
	},
}
