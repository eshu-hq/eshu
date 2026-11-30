// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"errors"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query"
)

// Skip is the repository work item skip (eshu-hq/eshu-api#334),
// POST /api/v0/admin/skip.
const Skip OperationID = "skip"

// MountSkip registers POST /api/v0/admin/skip on mux behind core's
// RequireSharedPrincipal guard, backed by the Postgres admin store core
// itself uses, over deps.DB. With the optional Idempotency-Key header the
// handler first resolves the selector and its active generation, so an
// ambiguous selector leaves the key unconsumed, then claims the key on the
// shared admin_replay_requests ledger and finalizes it after the update. It
// adds no SQL, auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing. A nil deps.DB still mounts the
// route, which then answers core's 503 "admin store not configured".
// Mounting twice on one mux, or on a mux that also carries core's full admin
// Mount, panics in http.ServeMux.
func MountSkip(mux *http.ServeMux, deps Deps) error {
	if mux == nil {
		return errors.New("mount skip: nil mux")
	}
	handler := &query.AdminHandler{
		Store:       query.NewPostgresAdminStore(deps.DB, deps.Instruments),
		Audit:       deps.Audit,
		Instruments: deps.Instruments,
	}
	handler.MountSkip(mux)
	return nil
}

// skipGrants is the role manifest for the skip: the scope selector read,
// the active-generation read only a keyed request runs, core's
// select-lock-update over unleased pending, retrying and failed rows with
// its RETURNING list, and the shared ledger rows. Its fact_work_items rows
// are dead-letter's without admission_wait_attempts; they are separate
// literals because core's two statements can drift apart. No UPDATE trigger
// on fact_work_items needs a privilege; the live proof accounts for each
// one.
var skipGrants = append([]Grant{
	{Kind: ObjectSchema, Schema: "public", Privilege: PrivilegeUsage},
	{
		Kind: ObjectTable, Schema: "public", Table: "ingestion_scopes", Privilege: PrivilegeSelect,
		Columns: []string{"active_generation_id", "scope_id", "source_key"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "scope_generations", Privilege: PrivilegeSelect,
		Columns: []string{"generation_id", "ingested_at", "scope_id"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "fact_work_items", Privilege: PrivilegeSelect,
		Columns: []string{
			"attempt_count", "container_image_identity_v2_required", "container_image_identity_v3_required",
			"created_at", "domain", "failure_class", "failure_details", "failure_message", "generation_id",
			"lease_owner", "replay_attempt_baseline", "scope_id", "stage", "status", "updated_at", "visible_at",
			"work_item_id",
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
