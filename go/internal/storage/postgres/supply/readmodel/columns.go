// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// columnType names how one text-encoded UNNEST input converts to its column.
type columnType int

const (
	colText columnType = iota
	colBigint
	colNullBigint
	colNullBool
	colTimestamp
	colNullTimestamp
	colTextArray
)

// column is one table column fed from one UNNEST text[] parameter.
type column struct {
	name string
	typ  columnType
}

// tableSpec describes one read-model table's batched upsert. The first
// columns of every spec are its key columns; scope_id is always the first
// key column.
type tableSpec struct {
	table   string
	keys    []string
	columns []column
}

// selectExpr converts the text input column to the target column type.
func (c column) selectExpr() string {
	ref := "i." + c.name
	switch c.typ {
	case colBigint:
		return ref + "::bigint"
	case colNullBigint:
		return "NULLIF(" + ref + ", '')::bigint"
	case colNullBool:
		return "NULLIF(" + ref + ", '')::boolean"
	case colTimestamp:
		return ref + "::timestamptz"
	case colNullTimestamp:
		return "NULLIF(" + ref + ", '')::timestamptz"
	case colTextArray:
		return "COALESCE(ARRAY(SELECT jsonb_array_elements_text(" + ref + "::jsonb)), '{}'::text[])"
	default:
		return ref
	}
}

// upsertSQL renders the spec's single-statement batched upsert. The ON
// CONFLICT WHERE clause is the monotonic fencing guard: a stored row is
// replaced only by a strictly higher fencing_token, or the same token and an
// observed_at no older than the stored one, so a stale retry never regresses
// newer state and an identical replay converges.
func (s tableSpec) upsertSQL() string {
	params := make([]string, len(s.columns))
	names := make([]string, len(s.columns))
	selects := make([]string, len(s.columns))
	for i, c := range s.columns {
		params[i] = fmt.Sprintf("$%d::text[]", i+1)
		names[i] = c.name
		selects[i] = c.selectExpr()
	}
	keySet := make(map[string]bool, len(s.keys))
	for _, k := range s.keys {
		keySet[k] = true
	}
	updates := make([]string, 0, len(s.columns))
	for _, c := range s.columns {
		if keySet[c.name] {
			continue
		}
		updates = append(updates, c.name+" = EXCLUDED."+c.name)
	}
	updates = append(updates, "updated_at = EXCLUDED.updated_at")
	return "WITH input AS (\n    SELECT *\n    FROM UNNEST(" + strings.Join(params, ", ") + ")\n    AS i(" +
		strings.Join(names, ", ") + ")\n)\nINSERT INTO " + s.table + " (" + strings.Join(names, ", ") +
		", updated_at)\nSELECT " + strings.Join(selects, ", ") + ", NOW()\nFROM input AS i\nON CONFLICT (" +
		strings.Join(s.keys, ", ") + ") DO UPDATE SET\n    " + strings.Join(updates, ",\n    ") +
		"\nWHERE EXCLUDED.fencing_token > " + s.table + ".fencing_token\n   OR (EXCLUDED.fencing_token = " +
		s.table + ".fencing_token\n       AND EXCLUDED.observed_at >= " + s.table + ".observed_at)"
}

// deleteSQL renders the spec's tombstone delete. $1 is scope_id; the
// remaining key columns, then fencing_token and observed_at, arrive as
// parallel text[] parameters. A deletion removes a stored row only when the
// row is not newer than the deletion under the fencing rule, so a deletion
// never removes a newer recreation.
func (s tableSpec) deleteSQL() string {
	keys := s.keys[1:]
	params := make([]string, 0, len(keys)+2)
	for i := range keys {
		params = append(params, fmt.Sprintf("$%d::text[]", i+2))
	}
	params = append(params, fmt.Sprintf("$%d::text[]", len(keys)+2), fmt.Sprintf("$%d::text[]", len(keys)+3))
	names := append(append([]string{}, keys...), "fencing_token_raw", "observed_at_raw")
	predicates := make([]string, 0, len(keys))
	for _, k := range keys {
		predicates = append(predicates, "t."+k+" = d."+k)
	}
	return "DELETE FROM " + s.table + " AS t\nUSING UNNEST(" + strings.Join(params, ", ") + ") AS d(" +
		strings.Join(names, ", ") + ")\nWHERE t.scope_id = $1\n  AND " + strings.Join(predicates, "\n  AND ") +
		"\n  AND (t.fencing_token < d.fencing_token_raw::bigint\n       OR (t.fencing_token = d.fencing_token_raw::bigint\n           AND t.observed_at <= d.observed_at_raw::timestamptz))"
}

// textColumns turns rows of per-column string values into the parallel
// text[] arguments upsertSQL expects.
func textColumns(width int, rows [][]string) []any {
	cols := make([][]string, width)
	for c := range cols {
		cols[c] = make([]string, len(rows))
	}
	for r, row := range rows {
		for c, v := range row {
			cols[c][r] = v
		}
	}
	args := make([]any, width)
	for c := range cols {
		args[c] = stringArray(cols[c])
	}
	return args
}

func formatToken(token int64) string { return strconv.FormatInt(token, 10) }

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func formatOptionalTime(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return formatTime(*t)
}

func formatOptionalInt(v *int64) string {
	if v == nil {
		return ""
	}
	return strconv.FormatInt(*v, 10)
}

func formatOptionalBool(v *bool) string {
	if v == nil {
		return ""
	}
	return strconv.FormatBool(*v)
}

// jsonStrings encodes values as a JSON array for a colTextArray input.
// json.Marshal cannot fail for a []string.
func jsonStrings(values []string) string {
	if len(values) == 0 {
		return "[]"
	}
	encoded, _ := json.Marshal(values)
	return string(encoded)
}
