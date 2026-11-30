// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
)

// grantUnit is one removable unit of a manifest: a column of a table row, or
// a whole schema or table-level DELETE row (column empty).
type grantUnit struct {
	row    int
	column string
}

func (u grantUnit) label(grants []mutation.Grant) string {
	g := grants[u.row]
	switch {
	case g.Kind == mutation.ObjectSchema:
		return fmt.Sprintf("%s schema %s", g.Privilege, g.Schema)
	case len(g.Columns) == 0:
		return fmt.Sprintf("%s %s.%s", g.Privilege, g.Schema, g.Table)
	}
	return fmt.Sprintf("%s %s.%s(%s)", g.Privilege, g.Schema, g.Table, u.column)
}

// columnUnits returns one unit per column of each table row, and one unit
// for each row that names no columns: a schema row or a table-level DELETE.
func columnUnits(grants []mutation.Grant) []grantUnit {
	var units []grantUnit
	for i, g := range grants {
		if len(g.Columns) == 0 {
			units = append(units, grantUnit{row: i})
			continue
		}
		for _, c := range g.Columns {
			units = append(units, grantUnit{row: i, column: c})
		}
	}
	return units
}

// withoutUnit returns a deep copy of grants minus one unit. A row left with
// no columns is dropped, never widened to a whole-table grant; a row that
// named no columns is the unit and is dropped whole.
func withoutUnit(grants []mutation.Grant, u grantUnit) []mutation.Grant {
	out := make([]mutation.Grant, 0, len(grants))
	for i, g := range grants {
		g.Columns = slices.Clone(g.Columns)
		if i == u.row {
			g.Columns = slices.DeleteFunc(g.Columns, func(c string) bool { return c == u.column })
			if len(g.Columns) == 0 {
				continue
			}
		}
		out = append(out, g)
	}
	return out
}

// findUnit locates the unit for one table column privilege, or, with column
// empty, a table-level DELETE row.
func findUnit(t *testing.T, grants []mutation.Grant, table string, privilege mutation.Privilege, column string) grantUnit {
	t.Helper()
	for i, g := range grants {
		if g.Table != table || g.Privilege != privilege {
			continue
		}
		if column == "" && len(g.Columns) == 0 || slices.Contains(g.Columns, column) {
			return grantUnit{row: i, column: column}
		}
	}
	t.Fatalf("manifest has no %s %s(%s)", privilege, table, column)
	return grantUnit{}
}
