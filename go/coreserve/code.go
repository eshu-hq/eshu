// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"database/sql"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/codequery"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// Code-flow read surface (v0.6.0, trio mounts pending the next minor
// tag): the cfg-summary mount seam, the pdg-summary / reaching-def /
// taint-path mount seams (eshu-hq/eshu-api#384, #385, #386), and their
// shared read-only admission over internal/query/codequery, plus the
// least-privilege manifest of the reader role.
//
// The manifest literal lives here, in the mount's package, rather than in
// codequery or codemodel: both already sit under the query root the admin
// mutation package imports, so a manifest typed as a mutation grant there
// would import-cycle, and this module compiles only against its pinned
// parent, so a new parent-side symbol would stay unreferenceable until a
// later re-pin. The literal below returns a fresh slice per call, so hosts
// share no backing array, exactly like the parent manifest getters.
type (
	// CodeFlowCfgSummaryDeps carries the narrow dependency surface the POST
	// /api/v0/code/flow/cfg-summary route needs: the bounded code-flow
	// read port plus the graph, content, and profile context the shared
	// handler threads through it. A nil CodeFlow keeps the staying
	// fail-closed 503.
	CodeFlowCfgSummaryDeps = codequery.CodeFlowCfgSummaryDeps

	// CodeFlowDeps carries the single family dependency surface for the
	// three remaining code-flow route mounts (pdg-summary,
	// reaching-def, taint-path). It aliases the pilot
	// CodeFlowCfgSummaryDeps shape through codequery's own family
	// alias: the bounded code-flow read port plus the graph, content,
	// and profile context the shared handler threads through it. A nil
	// CodeFlow keeps the staying fail-closed 503.
	CodeFlowDeps = codequery.CodeFlowDeps
)

// MountCodeFlowCfgSummary registers ONLY the POST
// /api/v0/code/flow/cfg-summary route on mux through core's existing handler
// built from deps. It adds no SQL, auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing. The guard answers as for the
// admin mounts. A nil deps.CodeFlow still mounts the route, and a request
// then gets the staying 503 "code-flow store is unavailable". Mounting twice
// on one mux panics in http.ServeMux.
func MountCodeFlowCfgSummary(mux *http.ServeMux, deps CodeFlowCfgSummaryDeps) error {
	return codequery.MountCodeFlowCfgSummary(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountCodeFlowPdgSummary registers ONLY the POST
// /api/v0/code/flow/pdg-summary route on mux through core's existing
// handler built from deps. It adds no SQL, auth, or telemetry of its
// own. The route reads through the same admission as cfg-summary
// (NewCodeFlowReader, CodeFlowReadGrants), so one reader pool serves
// the whole code-flow family.
//
// A nil mux is an error and registers nothing. A nil deps.CodeFlow
// still mounts the route, and a request then gets the staying 503
// "code-flow store is unavailable". Mounting twice on one mux panics
// in http.ServeMux.
func MountCodeFlowPdgSummary(mux *http.ServeMux, deps CodeFlowDeps) error {
	return codequery.MountCodeFlowPdgSummary(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountCodeFlowReachingDef registers ONLY the POST
// /api/v0/code/flow/reaching-def route on mux through core's existing
// handler built from deps. It adds no SQL, auth, or telemetry of its
// own. The route reads through the same admission as cfg-summary
// (NewCodeFlowReader, CodeFlowReadGrants), so one reader pool serves
// the whole code-flow family.
//
// A nil mux is an error and registers nothing. A nil deps.CodeFlow
// still mounts the route, and a request then gets the staying 503
// "code-flow store is unavailable". Mounting twice on one mux panics
// in http.ServeMux.
func MountCodeFlowReachingDef(mux *http.ServeMux, deps CodeFlowDeps) error {
	return codequery.MountCodeFlowReachingDef(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountCodeFlowTaintPath registers ONLY the POST
// /api/v0/code/flow/taint-path route on mux through core's existing
// handler built from deps. It adds no SQL, auth, or telemetry of its
// own. The route reads through the same admission as cfg-summary
// (NewCodeFlowReader, CodeFlowReadGrants), so one reader pool serves
// the whole code-flow family.
//
// A nil mux is an error and registers nothing. A nil deps.CodeFlow
// still mounts the route, and a request then gets the staying 503
// "code-flow store is unavailable". Mounting twice on one mux panics
// in http.ServeMux.
func MountCodeFlowTaintPath(mux *http.ServeMux, deps CodeFlowDeps) error {
	return codequery.MountCodeFlowTaintPath(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// NewCodeFlowReader returns the code-flow admission the cfg-summary route
// reads through: core's Postgres code-flow store over a guarded read-only
// query port. Its role holds CodeFlowReadGrants.
//
// A nil db returns a literal nil interface, so the mounted handler answers
// 503. The host owns any standby check: a hot standby may not yet show a
// fact a writer just committed.
func NewCodeFlowReader(db *sql.DB) codequery.CodeFlowReadAdmission {
	if db == nil {
		return nil
	}
	return codequery.NewCodeFlowReadAdmissionWithReadStore(pgstatus.NewSQLReadStore(db))
}

// CodeFlowReadGrants returns the manifest of the code-flow reader role:
// schema USAGE plus column SELECT on ingestion_scopes, scope_generations,
// and fact_records, exactly the tables and columns the cumulative active
// code-flow read names. It is a standalone manifest like
// CollectorFailureReadGrants, not an operation; add
// AdminMutationSchemaProbeGrants to probe that role. The result is a fresh
// slice per call.
func CodeFlowReadGrants() []AdminMutationGrant {
	return []AdminMutationGrant{
		{Kind: AdminMutationObjectSchema, Schema: "public", Privilege: AdminMutationPrivilegeUsage},
		{
			Kind: AdminMutationObjectTable, Schema: "public", Table: "ingestion_scopes", Privilege: AdminMutationPrivilegeSelect,
			Columns: []string{"active_generation_id", "scope_id"},
		},
		{
			Kind: AdminMutationObjectTable, Schema: "public", Table: "scope_generations", Privilege: AdminMutationPrivilegeSelect,
			Columns: []string{"generation_id", "ingested_at", "scope_id", "status"},
		},
		{
			Kind: AdminMutationObjectTable, Schema: "public", Table: "fact_records", Privilege: AdminMutationPrivilegeSelect,
			Columns: []string{
				"fact_id", "fact_kind", "generation_id", "is_tombstone",
				"observed_at", "payload", "scope_id", "stable_fact_key",
			},
		},
	}
}
