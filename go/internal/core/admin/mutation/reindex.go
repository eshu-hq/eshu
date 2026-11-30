// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query"
)

// Reindex is the fleet and repository reindex request
// (eshu-hq/eshu-api#329), POST /api/v0/admin/reindex.
const Reindex OperationID = "reindex"

// MountReindex registers POST /api/v0/admin/reindex on mux behind core's
// RequireSharedPrincipal guard, with the four ports core wires over its
// writer pool, all over deps.DB: the fleet reindexer
// (query.NewCoreAdminReindexer), the repository catalog matcher
// (query.NewContentReader), the per-repository reindexer
// (query.NewCoreAdminRepositoryReindexer) and the Postgres admin store,
// which holds the shared admin_replay_requests ledger a keyed request
// claims on. It adds no SQL, auth, or telemetry of its own, and does not
// mount the reindex progress read.
//
// A nil mux is an error and registers nothing. A nil deps.DB still mounts the
// route: a workspace request then answers core's 503 "reindex handler not
// configured" and a repository request "repository reindex handler not
// configured", after core validates the body. Mounting twice on one mux, or
// on a mux that also carries core's full admin Mount, panics in
// http.ServeMux.
func MountReindex(mux *http.ServeMux, deps Deps) error {
	if mux == nil {
		return errors.New("mount reindex: nil mux")
	}
	reindexer, err := query.NewCoreAdminReindexer(deps.DB)
	if err != nil {
		return fmt.Errorf("mount reindex: %w", err)
	}
	handler := &query.AdminHandler{
		Reindexer:           reindexer,
		RepositoryReindexer: query.NewCoreAdminRepositoryReindexer(deps.DB),
		Store:               query.NewPostgresAdminStore(deps.DB, deps.Instruments),
		Audit:               deps.Audit,
		Instruments:         deps.Instruments,
	}
	// NewContentReader(nil) is a non-nil reader that matches nothing; leave
	// the port a literal nil so a nil DB answers the configured 503.
	if deps.DB != nil {
		handler.Repositories = query.NewContentReader(deps.DB)
	}
	handler.MountReindex(mux)
	return nil
}

// reindexGrants is the role manifest for the reindex: the fleet watermark
// upsert on runtime_ingester_control, the repository catalog match on
// ingestion_scopes, the per-repository watermark upsert on
// repository_reindex_requests, and the shared ledger rows a keyed request
// uses. Each ON CONFLICT DO UPDATE reads the columns its SET and RETURNING
// name. The catalog match reads the whole payload of every repository
// scope: it is the one manifest row in the package that reads a payload
// column. None of the written tables has a write trigger.
var reindexGrants = append([]Grant{
	{Kind: ObjectSchema, Schema: "public", Privilege: PrivilegeUsage},
	{
		Kind: ObjectTable, Schema: "public", Table: "runtime_ingester_control", Privilege: PrivilegeInsert,
		Columns: []string{"ingester", "reindex_request_requested_at", "reindex_request_status", "updated_at"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "runtime_ingester_control", Privilege: PrivilegeSelect,
		Columns: []string{"ingester", "reindex_request_requested_at"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "runtime_ingester_control", Privilege: PrivilegeUpdate,
		Columns: []string{
			"reindex_request_claimed_at", "reindex_request_completed_at", "reindex_request_error",
			"reindex_request_requested_at", "reindex_request_status", "updated_at",
		},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "ingestion_scopes", Privilege: PrivilegeSelect,
		Columns: []string{"payload", "scope_id", "scope_kind"},
	},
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
}, replayLedgerGrants...)
