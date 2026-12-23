// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"errors"
	"net/http"
	"slices"

	"github.com/eshu-hq/eshu/go/internal/query"
)

// RepositoryRetirements is the operator repository retirement purge
// (eshu-hq/eshu-api#333), POST /api/v0/admin/repository-retirements.
const RepositoryRetirements OperationID = "repository_retirements"

// MountRepositoryRetirements registers POST
// /api/v0/admin/repository-retirements on mux behind core's
// RequireSharedPrincipal guard, backed by the handler core itself builds
// (query.NewCoreAdminRetirementHandler) over deps.DB: the repository catalog
// matcher (query.NewContentReader), the tombstone mark, the phase-1 fence and
// the per-repository purge. deps.Audit receives the admin_retirement_action
// events and deps.Instruments the trigger outcome counter, as in core. It adds
// no SQL, auth, or telemetry of its own, and no fence or purge budget: core's
// defaults apply.
//
// The route runs several transactions: the mark commits each tombstone on its
// own, the fence commits in one transaction, and the purge commits one
// transaction per repository. A step that fails leaves the earlier steps
// durable, and a re-POST with the same idempotency_key resumes the open
// tombstone.
//
// A nil mux is an error and registers nothing. A nil deps.DB still mounts the
// route, which then answers core's 503 "repository retirement handler not
// configured" before it reads the body. Mounting twice on one mux, or on a mux
// that also carries core's full admin Mount, panics in http.ServeMux.
func MountRepositoryRetirements(mux *http.ServeMux, deps Deps) error {
	if mux == nil {
		return errors.New("mount repository retirements: nil mux")
	}
	if deps.DB == nil {
		// NewContentReader(nil) is a non-nil catalog that matches nothing,
		// which would defeat the handler's 503 check.
		(&query.AdminRetirementHandler{}).MountRetireRepository(mux)
		return nil
	}
	query.NewCoreAdminRetirementHandler(deps.DB, query.NewContentReader(deps.DB), deps.Audit, deps.Instruments).
		MountRetireRepository(mux)
	return nil
}

// repositoryRetirementsGrants is the role manifest for the whole retire
// route: the catalog match, the tombstone mark, the fence and the purge. The
// rows are grouped by table, because the manifest holds one row per object
// and privilege; repository-retirements.md maps each row to the statements
// and triggers that need it, and names the owner residuals.
var repositoryRetirementsGrants = slices.Concat(retirementTombstoneGrants, retirementScopeGrants,
	retirementFenceTriggerGrants, retirementPurgeGrants, retirementPurgeTriggerGrants)

// retirementTombstoneGrants cover the repository_retirements tombstone: the
// mark's upsert and its RETURNING list, the same-key failed reset and the
// fence's fenced_at/graph-capture stamp (#10822 S1: both statements run on
// every routed fence, the reset as a zero-row update on a non-failed row, so
// every granted column stays on the necessity proof's path), the purge's
// FOR UPDATE claim, and the completion update. No DELETE row: the role
// never erases a tombstone, and it cannot readmit one.
var retirementTombstoneGrants = []Grant{
	{Kind: ObjectSchema, Schema: "public", Privilege: PrivilegeUsage},
	{
		Kind: ObjectTable, Schema: "public", Table: "repository_retirements", Privilege: PrivilegeInsert,
		Columns: []string{
			"actor_class", "actor_id_hash", "generation_ids_hash", "idempotency_key_hash", "phase", "reason_code",
			"reason_hash", "repo_id", "requested_at", "retirement_id", "scope_id", "scope_id_hash", "state", "updated_at",
		},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "repository_retirements", Privilege: PrivilegeSelect,
		Columns: []string{
			"fenced_at", "graph_repo_root", "graph_scope_ids", "idempotency_key_hash", "phase", "readmitted_at",
			"repo_id", "retirement_id", "rows_deleted", "scope_id", "state",
		},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "repository_retirements", Privilege: PrivilegeUpdate,
		Columns: []string{
			"blocked_reason", "claim_until", "failure_class", "failure_details", "fenced_at", "graph_repo_root",
			"graph_scope_ids", "lease_owner", "next_attempt_at", "phase", "retired_at", "rows_deleted", "state",
			"updated_at",
		},
	},
}

// retirementScopeGrants cover the scope, generation and work tables: the
// catalog match (which reads the whole payload), the fence's scope resolve,
// prechecks, drain, FOR NO KEY UPDATE scope locks, ordered per-scope FOR NO KEY
// UPDATE row locks on non-terminal fact_work_items rows, the in-fence graph
// capture over the active generations' repository facts (#10822 S1),
// generation supersede,
// active-pointer null, projector and reducer marks (which fold the prior
// failure text) and assertion; and the purge's NOWAIT
// scope locks, terminal gate, generation list and scope delete. The row-lock
// fence uses the existing column SELECT and UPDATE privileges, so no
// table-level DELETE on fact_work_items is needed.
var retirementScopeGrants = []Grant{
	{
		Kind: ObjectTable, Schema: "public", Table: "ingestion_scopes", Privilege: PrivilegeSelect,
		Columns: []string{"active_generation_id", "observed_at", "partition_key", "payload", "scope_id", "scope_kind"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "ingestion_scopes", Privilege: PrivilegeUpdate,
		Columns: []string{"active_generation_id"},
	},
	{Kind: ObjectTable, Schema: "public", Table: "ingestion_scopes", Privilege: PrivilegeDelete},
	{
		Kind: ObjectTable, Schema: "public", Table: "scope_generations", Privilege: PrivilegeSelect,
		Columns: []string{"generation_id", "scope_id", "status"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "scope_generations", Privilege: PrivilegeUpdate,
		Columns: []string{"status", "superseded_at"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "fact_work_items", Privilege: PrivilegeSelect,
		Columns: []string{
			"claim_until", "failure_class", "failure_details", "failure_message", "generation_id", "scope_id", "stage",
			"status", "updated_at", "work_item_id",
		},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "fact_work_items", Privilege: PrivilegeUpdate,
		Columns: []string{"claim_until", "failure_class", "failure_details", "lease_owner", "status", "updated_at"},
	},
	{
		// The in-fence graph capture (#10822 S1) reads the active
		// generation's repository facts for the repo root; the purge's
		// derived-fact pre-count reads scope_id of the same row set.
		// Review trigger (#10822 S3): when the graph retraction phase lands,
		// re-scope fact_records(payload) behind a narrow repository-fact view
		// (or SECURITY DEFINER capture helper) over retiring scopes.
		Kind: ObjectTable, Schema: "public", Table: "fact_records", Privilege: PrivilegeSelect,
		Columns: []string{
			"fact_id", "fact_kind", "generation_id", "is_tombstone", "observed_at", "payload", "scope_id",
			"source_system",
		},
	},
}

// retirementFenceTriggerGrants cover the one SECURITY INVOKER trigger the
// fence fires: nulling ingestion_scopes.active_generation_id runs
// ingestion_scopes_container_image_identity_state_reset, which upserts the
// scope's container image identity state with a fresh activation epoch from
// nextval.
var retirementFenceTriggerGrants = []Grant{
	{
		Kind: ObjectTable, Schema: "public", Table: "container_image_identity_scope_state", Privilege: PrivilegeInsert,
		Columns: []string{"activation_epoch", "active_generation_id", "scope_id"}, Trigger: resetTrigger,
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "container_image_identity_scope_state", Privilege: PrivilegeSelect,
		Columns: []string{"activation_epoch", "active_generation_id", "scope_id"}, Trigger: resetTrigger,
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "container_image_identity_scope_state", Privilege: PrivilegeUpdate,
		Columns: []string{
			"activation_epoch", "active_generation_id", "active_set_id", "fencing_token", "published_claim_epoch",
			"source_fact_key", "updated_at",
		},
		Trigger: resetTrigger,
	},
	{
		Kind: ObjectSequence, Schema: "public", Table: "container_image_identity_activation_epoch_seq",
		Privilege: PrivilegeUsage, Trigger: resetTrigger,
	},
}

// resetTrigger is the ingestion_scopes trigger the fence's active-pointer
// null fires.
const resetTrigger = "ingestion_scopes_container_image_identity_state_reset"
