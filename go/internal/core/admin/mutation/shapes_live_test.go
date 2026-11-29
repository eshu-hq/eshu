// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11666 disposable PostgreSQL regeneration of the schema probe's expected relation shapes: reads every manifest column type through the production catalog reader on a freshly bootstrapped schema and compares the rendered table byte for byte with the committed generated file; disposable bootstrapped database per test
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"bytes"
	"flag"
	"os"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
)

var updateShapes = flag.Bool("update-shapes", false, "rewrite "+shapesFile+" from a bootstrapped schema")

// TestRelationShapesRegenerateLive reads the type of every manifest column
// from a freshly bootstrapped schema through the probe's own catalog reader
// and compares the rendered shape file with the committed one. With
// -update-shapes it rewrites the file instead.
func TestRelationShapesRegenerateLive(t *testing.T) {
	db := openLiveDatabase(t)
	want := manifestColumns()

	relations := map[string][]string{}
	for _, c := range want {
		if !slices.Contains(relations[c.schema], c.relation) {
			relations[c.schema] = append(relations[c.schema], c.relation)
		}
	}
	types := map[shapeColumn]string{}
	for schema, rels := range relations {
		columns, err := mutation.ReadRelations(db.ctx, db.admin, schema, rels)
		if err != nil {
			t.Fatalf("read relations of %s: %v", schema, err)
		}
		for _, c := range columns {
			types[shapeColumn{c.Schema, c.Relation, c.Column}] = c.Type
		}
	}
	shapes := make([]mutation.ColumnShape, 0, len(want))
	for _, c := range want {
		typ, ok := types[c]
		if !ok {
			t.Fatalf("bootstrapped schema has no column %s.%s(%s) that a manifest names", c.schema, c.relation, c.column)
		}
		shapes = append(shapes, mutation.ColumnShape{Schema: c.schema, Relation: c.relation, Column: c.column, Type: typ})
	}
	rendered := renderShapes(t, shapes)

	if *updateShapes {
		if err := os.WriteFile(shapesFile, rendered, 0o644); err != nil { //nolint:gosec // generated source file, world-readable like every other
			t.Fatalf("write %s: %v", shapesFile, err)
		}
		t.Logf("wrote %s with %d shapes", shapesFile, len(shapes))
		return
	}
	committed, err := os.ReadFile(shapesFile)
	if err != nil {
		t.Fatalf("read %s: %v", shapesFile, err)
	}
	if !bytes.Equal(committed, rendered) {
		t.Fatalf("%s differs from the bootstrapped schema; regenerate with -update-shapes and review the diff:\n%s",
			shapesFile, rendered)
	}
}
