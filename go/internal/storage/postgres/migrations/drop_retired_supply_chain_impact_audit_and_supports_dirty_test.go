// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"path"
	"regexp"
	"strings"
	"testing"
)

// TestMigration545DropRetiredAuditAndSupportsDirtyShape pins migration 545
// (#12921 Wave 4): schema-qualified catalog-guarded pure DDL dropping, in
// order, the two 338 dirty triggers (parent plus partitions), the trigger
// function, the dirty table, and the audit sweep table, with no bulk DML.
func TestMigration545DropRetiredAuditAndSupportsDirtyShape(t *testing.T) {
	var sql string
	for _, def := range BootstrapDefinitions() {
		if path.Base(def.Path) == "545_drop_retired_supply_chain_impact_audit_and_supports_dirty.sql" {
			sql = def.SQL
		}
	}
	if sql == "" {
		t.Fatal("bootstrap definitions carry no 545 migration")
	}
	for _, headerWant := range []string{
		"919f2a7a38",
		"supply_chain_impact_finding_supports_backfill",
	} {
		if !strings.Contains(sql, headerWant) {
			t.Fatalf("migration 545 header missing %q", headerWant)
		}
	}
	code := migration545Code(sql)
	for _, want := range []string{
		"current_schema()",
		"to_regclass(format('%I.fact_records', v_schema))",
		"pg_trigger",
		"pg_inherits",
		"to_regprocedure(format('%I.%I()', v_schema, v_fn))",
		"supply_chain_impact_finding_supports_mark_dirty",
		"supply_chain_impact_finding_supports_dirty",
		"supply_chain_impact_winners_audit_sweep",
		"t.tgparentid = 0",
		"ORDER BY (t.tgrelid = v_parent) DESC, c.relname, t.tgname",
	} {
		if !strings.Contains(code, want) {
			t.Fatalf("migration 545 executable SQL missing %q", want)
		}
	}
	inList := regexp.MustCompile(`(?s)t\.tgname\s+IN\s*\(([^)]*)\)`).FindStringSubmatch(code)
	if len(inList) != 2 {
		t.Fatalf("migration 545 missing t.tgname IN (...) clause in executable SQL")
	}
	gotTriggers := regexp.MustCompile(`'([^']+)'`).FindAllStringSubmatch(inList[1], -1)
	wantTriggers := []string{
		"supply_chain_impact_finding_supports_dirty_insert",
		"supply_chain_impact_finding_supports_dirty_update",
	}
	if len(gotTriggers) != len(wantTriggers) {
		t.Fatalf("migration 545 t.tgname IN count = %d (%v), want %d (%v)", len(gotTriggers), gotTriggers, len(wantTriggers), wantTriggers)
	}
	for i, want := range wantTriggers {
		if gotTriggers[i][1] != want {
			t.Fatalf("migration 545 t.tgname IN[%d] = %q, want %q", i, gotTriggers[i][1], want)
		}
		if c := strings.Count(code, want); c != 1 {
			t.Fatalf("migration 545 executable SQL mentions %q %d times, want 1", want, c)
		}
	}
	idxTrigger := strings.Index(code, "DROP TRIGGER IF EXISTS")
	idxFunc := strings.Index(code, "DROP FUNCTION IF EXISTS")
	idxDirty := strings.Index(code, "DROP TABLE IF EXISTS %I.supply_chain_impact_finding_supports_dirty")
	idxAudit := strings.Index(code, "DROP TABLE IF EXISTS %I.supply_chain_impact_winners_audit_sweep")
	if idxTrigger < 0 || idxTrigger >= idxFunc || idxFunc >= idxDirty || idxDirty >= idxAudit {
		t.Fatalf("drop order wrong: trigger=%d func=%d dirty=%d audit=%d", idxTrigger, idxFunc, idxDirty, idxAudit)
	}
	if re := regexp.MustCompile(`(?i)\b(DELETE\s+FROM|UPDATE\s+\w+\s+SET|INSERT\s+INTO|TRUNCATE)\b`); re.MatchString(code) {
		t.Fatalf("migration 545 must be pure DDL, found bulk DML in:\n%s", code)
	}
	if strings.Count(code, "DROP TRIGGER IF EXISTS") != 1 || strings.Count(code, "DROP FUNCTION IF EXISTS") != 1 || strings.Count(code, "DROP TABLE IF EXISTS") != 2 {
		t.Fatalf("migration 545 drop counts wrong:\n%s", code)
	}
}

func migration545Code(sql string) string {
	var lines []string
	for _, line := range strings.Split(sql, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "--") {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}
