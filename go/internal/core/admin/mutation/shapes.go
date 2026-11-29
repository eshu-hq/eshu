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
// CollectorFailureReadGrants; the live regeneration test writes it from a
// bootstrapped schema.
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

// canonicalType renders a column type as "namespace.typname", with
// "/typmod=N" appended only when the type modifier is set (a varchar
// length, a numeric precision). qualified is already "namespace.typname".
func canonicalType(qualified string, typmod int) string {
	if typmod == -1 {
		return qualified
	}
	return qualified + "/typmod=" + strconv.Itoa(typmod)
}
