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
	colBool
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
	case colBool:
		return ref + "::boolean"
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

// fenceWinsSQL renders the generation-aware fencing rule (see [Fence]) as a
// predicate that is true when the incoming fence (gen, tok, obs) outranks
// the stored fence (sGen, sTok, sObs). orEqual admits an equal fence, so an
// identical replay converges; without it the incoming fence must be strictly
// newer. Same generation: token, then observed_at. Different generation:
// observed_at, then token, then the bytewise greater generation_id, so of two
// generations with the same (observed_at, token) exactly one wins in either
// arrival order and the row never flaps; orEqual does not apply there,
// because two generations are never an equal fence. COLLATE "C" compares
// generation_id by bytes whatever the database locale, matching the Go
// string comparison in [Fence.After].
func fenceWinsSQL(sGen, sTok, sObs, gen, tok, obs string, orEqual bool) string {
	cmp := " > "
	if orEqual {
		cmp = " >= "
	}
	storedGen := "coalesce(" + sGen + ", '')"
	return "((" + storedGen + " = " + gen + "\n        AND (" + tok + " > " + sTok + " OR (" + tok + " = " + sTok + " AND " + obs + cmp + sObs + ")))" +
		"\n    OR (" + storedGen + " <> " + gen + "\n        AND (" + obs + " > " + sObs + " OR (" + obs + " = " + sObs +
		" AND (" + tok + " > " + sTok + " OR (" + tok + " = " + sTok + " AND " + gen + ` COLLATE "C" > ` + storedGen + ` COLLATE "C"))))))`
}

// upsertSQL renders the spec's single-statement batched upsert. The ON
// CONFLICT WHERE clause is the generation-aware fencing guard (#12769): a
// stored row is replaced only by a write whose fence outranks or equals it,
// so a stale lease or a late retry of an older generation never regresses
// newer state, a newer generation always replaces an older one whatever its
// lease token, and an identical replay converges.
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
		"\nWHERE " + fenceWinsSQL(s.table+".generation_id", s.table+".fencing_token", s.table+".observed_at",
		"EXCLUDED.generation_id", "EXCLUDED.fencing_token", "EXCLUDED.observed_at", true)
}

// deleteSQL renders the spec's tombstone delete. $1 is scope_id; the
// remaining key columns, then generation_id, fencing_token, and observed_at,
// arrive as parallel text[] parameters. A deletion removes a stored row only
// when the deletion's fence outranks or equals the row's under the
// generation-aware fencing rule, so a deletion never removes a newer
// recreation.
func (s tableSpec) deleteSQL() string {
	keys := s.keys[1:]
	names := append(append([]string{}, keys...), "generation_id", "fencing_token_raw", "observed_at_raw")
	params := make([]string, len(names))
	for i := range names {
		params[i] = fmt.Sprintf("$%d::text[]", i+2)
	}
	predicates := make([]string, 0, len(keys))
	for _, k := range keys {
		predicates = append(predicates, "t."+k+" = d."+k)
	}
	return "DELETE FROM " + s.table + " AS t\nUSING UNNEST(" + strings.Join(params, ", ") + ") AS d(" +
		strings.Join(names, ", ") + ")\nWHERE t.scope_id = $1\n  AND " + strings.Join(predicates, "\n  AND ") +
		"\n  AND " + fenceWinsSQL("t.generation_id", "t.fencing_token", "t.observed_at",
		"d.generation_id", "d.fencing_token_raw::bigint", "d.observed_at_raw::timestamptz", true)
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

// fenceCells renders a tombstone's or replaced document's fence as the
// generation_id, fencing_token, and observed_at text inputs deleteSQL and
// pruneSBOMDocumentsSQL bind. An empty fence generation is the write's own.
func fenceCells(f Fence, writeGenerationID string) []string {
	return []string{f.orGeneration(writeGenerationID).GenerationID, formatToken(f.Token), formatTime(f.ObservedAt)}
}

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
