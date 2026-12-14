// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fenced

import (
	"fmt"
	"strings"
)

// ColumnType names how one text-encoded UNNEST input converts to its column.
type ColumnType int

// Column conversions. Every input travels as text so one batched statement
// binds one text[] per column.
const (
	// Text stores the input as is.
	Text ColumnType = iota
	// Bigint casts the input to bigint.
	Bigint
	// Integer casts the input to integer.
	Integer
	// NullBool stores '' as NULL, otherwise casts to boolean.
	NullBool
	// Timestamp casts the input to timestamptz.
	Timestamp
	// NullTimestamp stores '' as NULL, otherwise casts to timestamptz.
	NullTimestamp
	// TextArray decodes a JSON string array into text[].
	TextArray
	// JSONB casts a JSON document to jsonb.
	JSONB
)

// Column is one table column fed from one UNNEST text[] parameter.
type Column struct {
	Name string
	Type ColumnType
}

func (c Column) selectExpr() string {
	ref := "i." + c.Name
	switch c.Type {
	case Bigint:
		return ref + "::bigint"
	case Integer:
		return ref + "::integer"
	case NullBool:
		return "NULLIF(" + ref + ", '')::boolean"
	case Timestamp:
		return ref + "::timestamptz"
	case NullTimestamp:
		return "NULLIF(" + ref + ", '')::timestamptz"
	case TextArray:
		return "COALESCE(ARRAY(SELECT jsonb_array_elements_text(" + ref + "::jsonb)), '{}'::text[])"
	case JSONB:
		return ref + "::jsonb"
	default:
		return ref
	}
}

// Table describes one fenced read-model table. Keys are its primary-key
// columns and scope_id is always the first. Columns list every written
// column in row order, keys first, and must include generation_id,
// fencing_token, and observed_at. RowUpdatedColumn is the column the upsert
// stamps with NOW() on every accepted write.
type Table struct {
	Name             string
	Keys             []string
	Columns          []Column
	RowUpdatedColumn string
}

// UpsertSQL renders the table's single-statement batched upsert. The ON
// CONFLICT WHERE clause is the generation-aware fencing guard: a stored row
// is replaced only by a write whose fence outranks or equals it, so a stale
// lease or a late retry of an older generation never regresses newer state,
// a newer generation always replaces an older one whatever its lease token,
// and an identical replay converges.
func (t Table) UpsertSQL() string {
	params := make([]string, len(t.Columns))
	names := make([]string, len(t.Columns))
	selects := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		params[i] = fmt.Sprintf("$%d::text[]", i+1)
		names[i] = c.Name
		selects[i] = c.selectExpr()
	}
	keySet := make(map[string]bool, len(t.Keys))
	for _, k := range t.Keys {
		keySet[k] = true
	}
	updates := make([]string, 0, len(t.Columns))
	for _, c := range t.Columns {
		if !keySet[c.Name] {
			updates = append(updates, c.Name+" = EXCLUDED."+c.Name)
		}
	}
	updates = append(updates, t.RowUpdatedColumn+" = EXCLUDED."+t.RowUpdatedColumn)
	return "WITH input AS (\n    SELECT *\n    FROM UNNEST(" + strings.Join(params, ", ") + ")\n    AS i(" +
		strings.Join(names, ", ") + ")\n)\nINSERT INTO " + t.Name + " (" + strings.Join(names, ", ") + ", " +
		t.RowUpdatedColumn + ")\nSELECT " + strings.Join(selects, ", ") + ", NOW()\nFROM input AS i\nON CONFLICT (" +
		strings.Join(t.Keys, ", ") + ") DO UPDATE SET\n    " + strings.Join(updates, ",\n    ") +
		"\nWHERE " + WinsSQL(t.Name+".generation_id", t.Name+".fencing_token", t.Name+".observed_at",
		"EXCLUDED.generation_id", "EXCLUDED.fencing_token", "EXCLUDED.observed_at", true)
}

// DeleteSQL renders the table's fenced tombstone delete. $1 is scope_id; the
// remaining key columns, then generation_id, fencing_token, and observed_at,
// arrive as parallel text[] parameters. A deletion removes a stored row only
// when its fence outranks or equals the row's, so a deletion never removes a
// newer recreation.
func (t Table) DeleteSQL() string {
	keys := t.Keys[1:]
	names := append(append([]string{}, keys...), "generation_id", "fencing_token_raw", "observed_at_raw")
	params := make([]string, len(names))
	for i := range names {
		params[i] = fmt.Sprintf("$%d::text[]", i+2)
	}
	predicates := make([]string, 0, len(keys))
	for _, k := range keys {
		predicates = append(predicates, "t."+k+" = d."+k)
	}
	return "DELETE FROM " + t.Name + " AS t\nUSING UNNEST(" + strings.Join(params, ", ") + ") AS d(" +
		strings.Join(names, ", ") + ")\nWHERE t.scope_id = $1\n  AND " + strings.Join(predicates, "\n  AND ") +
		"\n  AND " + WinsSQL("t.generation_id", "t.fencing_token", "t.observed_at",
		"d.generation_id", "d.fencing_token_raw::bigint", "d.observed_at_raw::timestamptz", true)
}

// KeyWidth is the number of non-scope key columns a deletion row carries
// before its three fence cells.
func (t Table) KeyWidth() int { return len(t.Keys) - 1 }
