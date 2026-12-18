// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"strconv"
	"sync"
)

// columnShape is the expected canonical type of one column a manifest
// names. relationShapes in shapes_generated.go lists one per column of
// Operations, AuditAppendGrants, SchemaProbeGrants and
// CollectorFailureReadGrants, plus the contentProbeShapeGrants columns
// below; the live regeneration test writes it from a bootstrapped schema.
type columnShape struct {
	Schema   string
	Relation string
	Column   string
	Type     string
}

// shapeKey identifies one column.
type shapeKey struct {
	schema, relation, column string
}

// shapeIndex maps each generated column to its expected type.
var shapeIndex = sync.OnceValue(func() map[shapeKey]string {
	index := make(map[shapeKey]string, len(relationShapes))
	for _, s := range relationShapes {
		index[shapeKey{s.Schema, s.Relation, s.Column}] = s.Type
	}
	return index
})

// shapeType returns the expected canonical type of a column and whether the
// package has a shape for it.
func shapeType(schema, relation, column string) (string, bool) {
	t, ok := shapeIndex()[shapeKey{schema, relation, column}]
	return t, ok
}

// contentProbeShapeGrants names the exact union of table columns granted by
// the host library's code reader manifests (go/coreserve.CodeFlowReadGrants,
// go/coreserve.CodeContentReadGrants, and
// go/coreserve.SecurityFindingsCoverageReadGrants, defined over this
// package's Grant type). They are not a role this package renders: they exist
// so relationShapes carries an expected type for every column ProbeSchema
// may be asked to check for those readers. Without them the probe refuses
// those manifests as invalid input before any SQL, because probeInput
// requires a shape for every table column a caller names. Keep the column
// lists equal to the union of the code reader manifests; the shapes tests
// hold the generated table to that union and cross-check go/coreserve.
var contentProbeShapeGrants = []Grant{
	{
		Kind: ObjectTable, Schema: "public", Table: "code_function_fingerprint", Privilege: PrivilegeSelect,
		Columns: []string{"entity_id", "fp_exact", "fp_renamed", "repo_id", "token_count"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "code_reachability_repository_watermarks", Privilege: PrivilegeSelect,
		Columns: []string{"generation_id", "repository_id", "scope_id", "truncated", "verdict_schema_epoch"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "code_reachability_rows", Privilege: PrivilegeSelect,
		Columns: []string{
			"confidence", "depth", "entity_id", "evidence", "generation_id",
			"min_resolution_method", "observed_at", "repository_id", "root_entity_id",
			"root_kinds", "scope_id", "state", "updated_at",
		},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "code_root_verdicts", Privilege: PrivilegeSelect,
		Columns: []string{"entity_id", "generation_id", "repository_id", "root_kind", "scope_id", "verdict"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "content_entities", Privilege: PrivilegeSelect,
		Columns: []string{
			"end_line", "entity_id", "entity_name", "entity_type", "indexed_at",
			"language", "metadata", "relative_path", "repo_id", "source_cache", "start_line",
		},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "content_file_secret_lines", Privilege: PrivilegeSelect,
		Columns: []string{
			"finding_kind", "language", "line_number", "line_text",
			"relative_path", "repo_id", "suppressed",
		},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "content_file_secret_lines_state", Privilege: PrivilegeSelect,
		Columns: []string{"singleton", "state"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "content_files", Privilege: PrivilegeSelect,
		Columns: []string{
			"artifact_type", "commit_sha", "content", "content_hash", "content_lower",
			"indexed_at", "language", "line_count", "relative_path", "repo_id",
		},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "content_substring_index_state", Privilege: PrivilegeSelect,
		Columns: []string{"singleton", "state"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "fact_records", Privilege: PrivilegeSelect,
		Columns: []string{
			"domain_family", "fact_id", "fact_kind", "generation_id", "is_tombstone",
			"observed_at", "payload", "schema_version", "scope_id", "stable_fact_key",
		},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "fact_work_items", Privilege: PrivilegeSelect,
		Columns: []string{"domain", "generation_id", "scope_id", "stage", "status"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "ingestion_scopes", Privilege: PrivilegeSelect,
		Columns: []string{"active_generation_id", "payload", "scope_id", "scope_kind", "source_key", "source_system", "status"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "scope_generations", Privilege: PrivilegeSelect,
		Columns: []string{"generation_id", "ingested_at", "is_delta", "scope_id", "status"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "shared_projection_acceptance", Privilege: PrivilegeSelect,
		Columns: []string{"acceptance_unit_id", "generation_id", "scope_id", "source_run_id"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "shared_projection_intents", Privilege: PrivilegeSelect,
		Columns: []string{
			"acceptance_unit_id", "completed_at", "generation_id", "is_refresh_intent", "payload",
			"projection_domain", "repository_id", "scope_id", "source_run_id",
		},
	},
}

// canonicalType renders a column type as "namespace.typname", with
// "/typmod=N" appended only when the type modifier is set (a varchar
// length, a numeric precision). qualified is already "namespace.typname".
func canonicalType(qualified string, typmod int) string {
	if typmod == -1 {
		return qualified
	}
	return qualified + "/typmod=" + strconv.Itoa(typmod)
}
