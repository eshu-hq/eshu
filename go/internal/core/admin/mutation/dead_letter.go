// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"errors"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query"
)

// DeadLetter is the terminal fact work item dead-letter
// (eshu-hq/eshu-api#323), POST /api/v0/admin/dead-letter.
const DeadLetter OperationID = "dead_letter"

// MountDeadLetter registers POST /api/v0/admin/dead-letter on mux behind
// core's RequireSharedPrincipal guard, backed by the Postgres admin store
// core itself uses, over deps.DB. With the optional Idempotency-Key header
// the handler claims the key on the shared admin_replay_requests ledger
// before the update and finalizes it after. It adds no SQL, auth, or
// telemetry of its own.
//
// A nil mux is an error and registers nothing. A nil deps.DB still mounts the
// route, which then answers core's 503 "admin store not configured".
// Mounting twice on one mux, or on a mux that also carries core's full admin
// Mount, panics in http.ServeMux.
func MountDeadLetter(mux *http.ServeMux, deps Deps) error {
	if mux == nil {
		return errors.New("mount dead-letter: nil mux")
	}
	handler := &query.AdminHandler{
		Store:       query.NewPostgresAdminStore(deps.DB, deps.Instruments),
		Audit:       deps.Audit,
		Instruments: deps.Instruments,
	}
	handler.MountDeadLetter(mux)
	return nil
}

// deadLetterGrants is the role manifest for the dead-letter: core's shared
// select-lock-update over terminal work items with its RETURNING list, and
// the shared ledger rows a keyed request uses. The selection projects
// admission_wait_attempts and the RETURNING list names failure_message,
// failure_details and lease_owner, so the role reads them. The FOR NO KEY
// UPDATE row lock needs only the UPDATE row. No UPDATE trigger on
// fact_work_items needs a privilege; the live proof accounts for each one.
var deadLetterGrants = append([]Grant{
	{Kind: ObjectSchema, Schema: "public", Privilege: PrivilegeUsage},
	{
		Kind: ObjectTable, Schema: "public", Table: "fact_work_items", Privilege: PrivilegeSelect,
		Columns: []string{
			"admission_wait_attempts", "attempt_count", "container_image_identity_v2_required",
			"container_image_identity_v3_required", "created_at", "domain", "failure_class", "failure_details",
			"failure_message", "generation_id", "lease_owner", "replay_attempt_baseline", "scope_id", "stage",
			"status", "updated_at", "visible_at", "work_item_id",
		},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "fact_work_items", Privilege: PrivilegeUpdate,
		Columns: []string{
			"claim_until", "container_image_identity_v2_authorized_status", "container_image_identity_v3_authorized_status",
			"failure_class", "failure_details", "failure_message", "lease_owner", "status", "updated_at", "visible_at",
		},
	},
}, replayLedgerGrants...)
