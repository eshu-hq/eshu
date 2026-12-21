// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"errors"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query"
)

// Replay is the terminal fact work item replay (eshu-hq/eshu-api#331),
// POST /api/v0/admin/replay.
const Replay OperationID = "replay"

// MountReplay registers POST /api/v0/admin/replay on mux behind core's
// RequireSharedPrincipal guard, backed by the Postgres admin store core
// itself uses, over deps.DB. deps.Instruments reaches both the handler (the
// superseded-generation refusal counter) and the store (the reducer requeue
// counter), as in core. It adds no SQL, auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing. A nil deps.DB still mounts the
// route. Mounting twice on one mux, or on a mux that also carries core's
// full admin Mount, panics in http.ServeMux.
func MountReplay(mux *http.ServeMux, deps Deps) error {
	if mux == nil {
		return errors.New("mount replay: nil mux")
	}
	handler := &query.AdminHandler{
		Store:       query.NewPostgresAdminStore(deps.DB, deps.Instruments),
		Audit:       deps.Audit,
		Instruments: deps.Instruments,
	}
	handler.MountReplay(mux)
	return nil
}

// replayGrants is the role manifest for the replay: the explicit-id
// superseded and unsafe reads, the shared select-lock-update requeue with
// its RETURNING list, the superseded-generation fence on scope_generations,
// one fact_replay_events row per replayed item, and the shared ledger. The
// RETURNING list core shares with dead-letter names failure_message,
// failure_details and lease_owner, so the role reads them. No UPDATE
// trigger on fact_work_items needs a privilege; the live proof accounts for
// each one.
var replayGrants = append([]Grant{
	{Kind: ObjectSchema, Schema: "public", Privilege: PrivilegeUsage},
	{
		Kind: ObjectTable, Schema: "public", Table: "fact_work_items", Privilege: PrivilegeSelect,
		Columns: []string{
			"admission_wait_attempts", "attempt_count", "container_image_identity_v2_required",
			"container_image_identity_v3_required", "created_at", "domain", "failure_class", "failure_details",
			"failure_message", "generation_id", "last_requeue_reason", "lease_owner", "replay_attempt_baseline",
			"scope_id", "stage", "status", "updated_at", "visible_at", "work_item_id",
		},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "fact_work_items", Privilege: PrivilegeUpdate,
		Columns: []string{
			"admission_wait_attempts", "attempt_count", "claim_until", "container_image_identity_v2_authorized_status",
			"container_image_identity_v3_authorized_status", "cross_scope_replay_required", "failure_class", "failure_details", "failure_message",
			"last_requeue_reason", "lease_owner", "next_attempt_at", "reopened_at", "replay_attempt_baseline",
			"source_paced_waits", "status", "updated_at", "visible_at",
		},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "scope_generations", Privilege: PrivilegeSelect,
		Columns: []string{"generation_id", "status"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "fact_replay_events", Privilege: PrivilegeInsert,
		Columns: []string{
			"created_at", "failure_class", "generation_id", "operator_note", "prior_admission_wait_attempts",
			"replay_attempt_baseline", "replay_event_id", "scope_id", "work_item_id",
		},
	},
}, replayLedgerGrants...)
