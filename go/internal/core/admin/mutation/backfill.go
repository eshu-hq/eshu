// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"errors"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query"
)

// Backfill is the operator backfill request (eshu-hq/eshu-api#318),
// POST /api/v0/admin/backfill.
const Backfill OperationID = "backfill"

// MountBackfill registers POST /api/v0/admin/backfill on mux behind core's
// RequireSharedPrincipal guard, backed by the Postgres admin store core
// itself uses, over deps.DB. The handler records one fact_backfill_requests
// row per request; with the optional Idempotency-Key header it claims the
// key on the shared admin_replay_requests ledger first and records one row
// per key. It adds no SQL, auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing. A nil deps.DB still mounts the
// route, which then answers core's 503 "admin store not configured".
// Mounting twice on one mux, or on a mux that also carries core's full admin
// Mount, panics in http.ServeMux.
func MountBackfill(mux *http.ServeMux, deps Deps) error {
	if mux == nil {
		return errors.New("mount backfill: nil mux")
	}
	handler := &query.AdminHandler{
		Store:       query.NewPostgresAdminStore(deps.DB, deps.Instruments),
		Audit:       deps.Audit,
		Instruments: deps.Instruments,
	}
	handler.MountBackfill(mux)
	return nil
}

// backfillGrants is the role manifest for the backfill: the one INSERT into
// fact_backfill_requests, and the no-reclaim ledger rows a keyed request uses
// (RequestBackfillKeyed never reclaims stale in_progress rows, so UPDATE omits
// created_at and reason_code). The insert's foreign keys to ingestion_scopes
// and scope_generations need no grant, and the table has no write trigger.
var backfillGrants = append([]Grant{
	{Kind: ObjectSchema, Schema: "public", Privilege: PrivilegeUsage},
	{
		Kind: ObjectTable, Schema: "public", Table: "fact_backfill_requests", Privilege: PrivilegeInsert,
		Columns: []string{"backfill_request_id", "created_at", "generation_id", "operator_note", "scope_id"},
	},
}, replayLedgerNoReclaimGrants...)
