// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"database/sql"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/codequery"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// NewCodeContentReader returns the content store the v0.8.0 code mounts
// read through: core's Postgres content store over a guarded read-only
// query port with the host's instruments applied, exactly as core's
// BuildCoreRouter wires it (NewContentReaderWithReadStore over
// pgstatus.NewSQLReadStore, then WithInstruments).
//
// A nil db returns a literal nil interface, so the mounted handlers answer
// their staying fail-closed 503s. A nil instruments keeps the staying
// span-attributes-only behavior. The host owns any standby check: a hot
// standby may not yet show a fact a writer just committed.
func NewCodeContentReader(db *sql.DB, instruments *telemetry.Instruments) codequery.ContentStore {
	if db == nil {
		return nil
	}
	return query.NewContentReaderWithReadStore(pgstatus.NewSQLReadStore(db)).WithInstruments(instruments)
}

// CodeContentReadGrants returns the manifest of the content-reader role:
// schema USAGE, column SELECT over the fifteen tables the v0.8.0 code
// reads name, and EXECUTE on eshu_require_content_substring_indexes_ready
// and the eshu_content_substring_indexes_valid helper it calls, exactly
// the tables, columns, and functions the content-reader census unions.
// The state table and helper rows belong to the granted readiness
// function, not to a reader family: migration 057 runs that function
// with the caller's privileges (LANGUAGE plpgsql, no SECURITY DEFINER),
// so a satellite role needs SELECT on content_substring_index_state and
// EXECUTE on the helper for the readiness call to run. The lower-trgm
// readiness function stays out: only the unscoped file walk calls it,
// and no mounted code route reaches that walk (see the census test).
//
// The census is a single union, not one manifest per family: seven of the
// eight content families project the same wide content_entities shape, and
// the narrow legs (dead-code candidates, language metadata, cross-repo
// root paths) are strict subsets of it, so per-family manifests would
// duplicate ~90% of the column lists for one shared reader pool. The two
// sensitive columns stay pinned on purpose: content_file_secret_lines
// line_text is read only by the secrets leg, and content_entities
// source_cache is projected by every other family.
//
// The manifest literal lives here, in the mount's package, rather than in
// codequery: the admin mutation package sits under the query root that
// codequery would import, so a grant-typed manifest there would
// import-cycle (see code.go). The result is a fresh slice per call.
func CodeContentReadGrants() []AdminMutationGrant {
	return []AdminMutationGrant{
		{Kind: AdminMutationObjectSchema, Schema: "public", Privilege: AdminMutationPrivilegeUsage},
		{
			Kind: AdminMutationObjectTable, Schema: "public", Table: "content_entities", Privilege: AdminMutationPrivilegeSelect,
			Columns: []string{
				"end_line", "entity_id", "entity_name", "entity_type", "indexed_at",
				"language", "metadata", "relative_path", "repo_id", "source_cache", "start_line",
			},
		},
		{
			Kind: AdminMutationObjectTable, Schema: "public", Table: "content_files", Privilege: AdminMutationPrivilegeSelect,
			Columns: []string{
				"artifact_type", "commit_sha", "content", "content_hash", "content_lower",
				"indexed_at", "language", "line_count", "relative_path", "repo_id",
			},
		},
		{
			Kind: AdminMutationObjectTable, Schema: "public", Table: "content_file_secret_lines", Privilege: AdminMutationPrivilegeSelect,
			Columns: []string{
				"finding_kind", "language", "line_number", "line_text",
				"relative_path", "repo_id", "suppressed",
			},
		},
		{
			Kind: AdminMutationObjectTable, Schema: "public", Table: "content_file_secret_lines_state", Privilege: AdminMutationPrivilegeSelect,
			Columns: []string{"singleton", "state"},
		},
		{
			Kind: AdminMutationObjectTable, Schema: "public", Table: "code_function_fingerprint", Privilege: AdminMutationPrivilegeSelect,
			Columns: []string{"entity_id", "fp_exact", "fp_renamed", "repo_id", "token_count"},
		},
		{
			Kind: AdminMutationObjectTable, Schema: "public", Table: "fact_records", Privilege: AdminMutationPrivilegeSelect,
			Columns: []string{
				"domain_family", "fact_kind", "generation_id", "is_tombstone", "payload", "schema_version", "scope_id",
			},
		},
		{
			Kind: AdminMutationObjectTable, Schema: "public", Table: "ingestion_scopes", Privilege: AdminMutationPrivilegeSelect,
			Columns: []string{"active_generation_id", "payload", "scope_id", "scope_kind", "source_key"},
		},
		{
			Kind: AdminMutationObjectTable, Schema: "public", Table: "scope_generations", Privilege: AdminMutationPrivilegeSelect,
			Columns: []string{"generation_id", "is_delta", "status"},
		},
		{
			Kind: AdminMutationObjectTable, Schema: "public", Table: "code_reachability_rows", Privilege: AdminMutationPrivilegeSelect,
			Columns: []string{
				"confidence", "depth", "entity_id", "evidence", "generation_id",
				"min_resolution_method", "observed_at", "repository_id", "root_entity_id",
				"root_kinds", "scope_id", "state", "updated_at",
			},
		},
		{
			Kind: AdminMutationObjectTable, Schema: "public", Table: "code_root_verdicts", Privilege: AdminMutationPrivilegeSelect,
			Columns: []string{"entity_id", "generation_id", "repository_id", "root_kind", "scope_id", "verdict"},
		},
		{
			Kind: AdminMutationObjectTable, Schema: "public", Table: "code_reachability_repository_watermarks", Privilege: AdminMutationPrivilegeSelect,
			Columns: []string{"generation_id", "repository_id", "scope_id", "truncated", "verdict_schema_epoch"},
		},
		{
			Kind: AdminMutationObjectTable, Schema: "public", Table: "shared_projection_intents", Privilege: AdminMutationPrivilegeSelect,
			Columns: []string{
				"acceptance_unit_id", "completed_at", "generation_id", "is_refresh_intent", "payload",
				"projection_domain", "repository_id", "scope_id", "source_run_id",
			},
		},
		{
			Kind: AdminMutationObjectTable, Schema: "public", Table: "shared_projection_acceptance", Privilege: AdminMutationPrivilegeSelect,
			Columns: []string{"acceptance_unit_id", "generation_id", "scope_id", "source_run_id"},
		},
		{
			Kind: AdminMutationObjectTable, Schema: "public", Table: "fact_work_items", Privilege: AdminMutationPrivilegeSelect,
			Columns: []string{"domain", "generation_id", "scope_id", "stage", "status"},
		},
		{
			Kind: AdminMutationObjectTable, Schema: "public", Table: "content_substring_index_state", Privilege: AdminMutationPrivilegeSelect,
			Columns: []string{"singleton", "state"},
		},
		{
			Kind: AdminMutationObjectFunction, Schema: "public", Table: "eshu_require_content_substring_indexes_ready", Privilege: AdminMutationPrivilegeExecute,
		},
		{
			Kind: AdminMutationObjectFunction, Schema: "public", Table: "eshu_content_substring_indexes_valid", Privilege: AdminMutationPrivilegeExecute,
		},
	}
}
