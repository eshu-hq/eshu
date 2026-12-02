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

// contentProbeShapeGrants names exactly the content-table columns the
// code investigation, hardcoded-secret, and substring-index readiness
// reader manifests grant SELECT on (the union of the three; those manifests
// are defined by the host library over this package's Grant type). They are not a role this
// package renders: they exist so relationShapes carries an expected type
// for every column ProbeSchema may be asked to check for those readers.
// Without them the probe refuses those manifests as invalid input before
// any SQL, because probeInput requires a shape for every table column a
// caller names. Keep the column lists equal to the reader manifests; the
// shapes tests hold the generated table to exactly this union.
var contentProbeShapeGrants = []Grant{
	{
		Kind: ObjectTable, Schema: "public", Table: "content_entities", Privilege: PrivilegeSelect,
		Columns: []string{
			"end_line", "entity_id", "entity_name", "entity_type", "language",
			"metadata", "relative_path", "repo_id", "source_cache", "start_line",
		},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "content_files", Privilege: PrivilegeSelect,
		Columns: []string{"content", "language", "line_count", "relative_path", "repo_id"},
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
		Kind: ObjectTable, Schema: "public", Table: "content_substring_index_state", Privilege: PrivilegeSelect,
		Columns: []string{"singleton", "state"},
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
