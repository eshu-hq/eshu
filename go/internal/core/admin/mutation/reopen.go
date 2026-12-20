// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"errors"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query"
)

// Reopen is the completed reducer and shared-projection work reopen
// (eshu-hq/eshu-api#330), POST /api/v0/admin/reopen.
const Reopen OperationID = "reopen"

// MountReopen registers POST /api/v0/admin/reopen on mux behind core's
// RequireSharedPrincipal guard, backed by the Postgres admin store core
// itself uses, over deps.DB. deps.Instruments reaches the handler and the
// store (the reducer requeue counter), as in core. It adds no SQL, auth, or
// telemetry of its own.
//
// A nil mux is an error and registers nothing. A nil deps.DB still mounts the
// route. Mounting twice on one mux, or on a mux that also carries core's
// full admin Mount, panics in http.ServeMux.
func MountReopen(mux *http.ServeMux, deps Deps) error {
	if mux == nil {
		return errors.New("mount reopen: nil mux")
	}
	handler := &query.AdminHandler{
		Store:       query.NewPostgresAdminStore(deps.DB, deps.Instruments),
		Audit:       deps.Audit,
		Instruments: deps.Instruments,
	}
	handler.MountReopen(mux)
	return nil
}

// reopenGrants is the role manifest for the reopen: the scope selector, the
// active-generation resolve, the rollover fence, the reducer path (succeeded
// rows back to pending) and the intent path (one completed intent per
// accepted unit reopened), plus the shared ledger. The fence is SELECT ...
// FOR UPDATE on the scope row, which needs UPDATE on one column; the
// manifest names ingested_at only, so the role can never move
// active_generation_id. No write trigger needs a privilege; the live proof
// accounts for each one.
var reopenGrants = append([]Grant{
	{Kind: ObjectSchema, Schema: "public", Privilege: PrivilegeUsage},
	{
		Kind: ObjectTable, Schema: "public", Table: "ingestion_scopes", Privilege: PrivilegeSelect,
		Columns: []string{"active_generation_id", "scope_id", "source_key"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "ingestion_scopes", Privilege: PrivilegeUpdate,
		Columns: []string{"ingested_at"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "scope_generations", Privilege: PrivilegeSelect,
		Columns: []string{"generation_id", "ingested_at", "scope_id"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "fact_work_items", Privilege: PrivilegeSelect,
		Columns: []string{
			"container_image_identity_v2_required", "container_image_identity_v3_required", "domain",
			"generation_id", "scope_id", "stage", "status", "updated_at", "work_item_id",
		},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "fact_work_items", Privilege: PrivilegeUpdate,
		Columns: []string{
			"attempt_count", "claim_until", "container_image_identity_v2_authorized_status",
			"container_image_identity_v3_authorized_status", "failure_class", "failure_details", "failure_message",
			"last_requeue_reason", "lease_owner", "next_attempt_at", "reopened_at", "replay_attempt_baseline", "status", "updated_at", "visible_at",
		},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "shared_projection_intents", Privilege: PrivilegeSelect,
		Columns: []string{
			"acceptance_unit_id", "completed_at", "created_at", "intent_id", "projection_domain", "scope_id", "source_run_id",
		},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "shared_projection_intents", Privilege: PrivilegeUpdate,
		Columns: []string{"completed_at", "reopened_at"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "shared_projection_acceptance", Privilege: PrivilegeSelect,
		Columns: []string{"acceptance_unit_id", "scope_id", "source_run_id", "updated_at"},
	},
}, replayLedgerGrants...)
