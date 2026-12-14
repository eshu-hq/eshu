// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fenced

import (
	"strings"
	"testing"
)

func testTable() Table {
	return Table{
		Name: "demo_current",
		Keys: []string{"scope_id", "kind", "key"},
		Columns: []Column{
			{Name: "scope_id"},
			{Name: "kind"},
			{Name: "key"},
			{Name: "count", Type: Integer},
			{Name: "flag", Type: NullBool},
			{Name: "seen_at", Type: NullTimestamp},
			{Name: "labels", Type: TextArray},
			{Name: "meta", Type: JSONB},
			{Name: "generation_id"},
			{Name: "fencing_token", Type: Bigint},
			{Name: "observed_at", Type: Timestamp},
		},
		RowUpdatedColumn: "row_updated_at",
	}
}

func TestTableUpsertSQL(t *testing.T) {
	t.Parallel()
	sql := testTable().UpsertSQL()
	for _, want := range []string{
		"FROM UNNEST($1::text[], $2::text[], $3::text[], $4::text[], $5::text[], $6::text[], $7::text[], $8::text[], $9::text[], $10::text[], $11::text[])",
		"INSERT INTO demo_current (scope_id, kind, key, count, flag, seen_at, labels, meta, generation_id, fencing_token, observed_at, row_updated_at)",
		"i.count::integer",
		"NULLIF(i.flag, '')::boolean",
		"NULLIF(i.seen_at, '')::timestamptz",
		"COALESCE(ARRAY(SELECT jsonb_array_elements_text(i.labels::jsonb)), '{}'::text[])",
		"i.meta::jsonb",
		"ON CONFLICT (scope_id, kind, key) DO UPDATE SET",
		"row_updated_at = EXCLUDED.row_updated_at",
		"coalesce(demo_current.generation_id, '') = EXCLUDED.generation_id",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("UpsertSQL missing %q:\n%s", want, sql)
		}
	}
	if strings.Contains(sql, "scope_id = EXCLUDED.scope_id") || strings.Contains(sql, "key = EXCLUDED.key,") {
		t.Fatalf("UpsertSQL updates a key column:\n%s", sql)
	}
}

func TestTableDeleteSQL(t *testing.T) {
	t.Parallel()
	tbl := testTable()
	sql := tbl.DeleteSQL()
	for _, want := range []string{
		"DELETE FROM demo_current AS t",
		"USING UNNEST($2::text[], $3::text[], $4::text[], $5::text[], $6::text[]) AS d(kind, key, generation_id, fencing_token_raw, observed_at_raw)",
		"WHERE t.scope_id = $1",
		"t.kind = d.kind",
		"t.key = d.key",
		"d.fencing_token_raw::bigint",
		"d.observed_at_raw::timestamptz >= t.observed_at",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("DeleteSQL missing %q:\n%s", want, sql)
		}
	}
	if tbl.KeyWidth() != 2 {
		t.Fatalf("KeyWidth() = %d, want 2", tbl.KeyWidth())
	}
}

func TestTextColumnsTransposes(t *testing.T) {
	t.Parallel()
	args := TextColumns(2, [][]string{{"a", "b"}, {"c", "d"}})
	if len(args) != 2 {
		t.Fatalf("len = %d", len(args))
	}
}

func TestFormatters(t *testing.T) {
	t.Parallel()
	yes := true
	if FormatOptionalBool(nil) != "" || FormatOptionalBool(&yes) != "true" {
		t.Fatal("FormatOptionalBool")
	}
	if FormatOptionalTime(nil) != "" {
		t.Fatal("FormatOptionalTime nil")
	}
	if JSONStrings(nil) != "[]" || JSONStrings([]string{"a"}) != `["a"]` {
		t.Fatal("JSONStrings")
	}
	if v, err := JSONValue(nil, "{}"); err != nil || v != "{}" {
		t.Fatalf("JSONValue nil = %q %v", v, err)
	}
	if v, err := JSONValue(map[string]int{"a": 1}, "{}"); err != nil || v != `{"a":1}` {
		t.Fatalf("JSONValue = %q %v", v, err)
	}
}
