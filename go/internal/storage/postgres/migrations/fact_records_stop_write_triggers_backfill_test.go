// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Migration 523b (#12940) replaces the five fact_records row trigger
// functions that reject or dirty-mark a pure domain_family backfill UPDATE.
// These tests pin its contract from the migration text: function replacement
// plus 338's own search_path hardening sequence only (zero lock on
// fact_records), the shipped attributes and body of each function kept
// unchanged after one leading guard, and a guard that passes only a pure
// NULL -> non-NULL domain_family UPDATE that leaves every other column equal.

const stopWriteBackfillMigration = "523b_fact_records_stop_write_triggers_allow_domain_family_backfill.sql"

// stopWriteShippedFunction names the shipped migration that last defined a
// replaced function and the value its guard returns: NEW for the BEFORE
// stop-write functions (the row is written), NULL for the AFTER dirty marks
// (no mark is written).
type stopWriteShippedFunction struct {
	name, file, guardReturn string
}

// stopWriteShippedFunctions lists the replaced functions in 523b's order.
var stopWriteShippedFunctions = []stopWriteShippedFunction{
	{"reject_supply_chain_impact_finding_fact_record_write", "358_supply_chain_impact_finding_fact_write_stop.sql", "NEW"},
	{"reject_container_image_identity_fact_record_write", "092_container_image_identity_support_store.sql", "NEW"},
	{"guard_legacy_container_image_identity_row", "513_fact_records_container_image_identity_row_guard.sql", "NEW"},
	{"supply_chain_impact_finding_supports_mark_dirty", "338_supply_chain_impact_finding_supports.sql", "NULL"},
	{"package_manifest_consumption_keys_mark_dirty", "139_package_manifest_consumption_keys.sql", "NULL"},
}

var (
	stopWriteFunctionHead = regexp.MustCompile(`CREATE OR REPLACE FUNCTION (\w+)\(\)`)
	stopWriteDollarTag    = regexp.MustCompile(`\bAS (\$\w*\$)`)
	stopWriteGuardBlock   = regexp.MustCompile(`(?s)\n    IF TG_OP = 'UPDATE' THEN\n        IF (.*?)\n        THEN\n            RETURN (\w+);\n        END IF;\n    END IF;\n`)
	stopWriteShadowTable  = regexp.MustCompile(`(?s)CREATE TABLE IF NOT EXISTS fact_records_partition_shadow \((.*?)PRIMARY KEY`)
	stopWriteShadowCol    = regexp.MustCompile(`(?m)^\s+(\w+)\s+(?:TEXT|BIGINT|BOOLEAN|TIMESTAMPTZ|JSONB)\b`)
	stopWriteForbidden    = regexp.MustCompile(`(?i)\b(?:CREATE\s+(?:OR\s+REPLACE\s+)?TRIGGER|DROP\s+TRIGGER|DROP\s+FUNCTION|ALTER\s+TABLE|LOCK\s+TABLE|INSERT\s+INTO|DELETE\s+FROM|TRUNCATE|DO\s+\$)`)
	stopWriteUpdateStmt   = regexp.MustCompile(`(?i)\bUPDATE\s+\w+\s+(?:AS\s+\w+\s+)?SET\b`)
	stopWriteCompare      = regexp.MustCompile(`^NEW\.(\w+) IS NOT DISTINCT FROM OLD\.(\w+)$`)
)

// 338's search_path hardening sequence, bounded by its save and restore.
const (
	stopWriteHardeningStart = "SELECT set_config('eshu.prev_search_path', current_setting('search_path'), true);"
	stopWriteHardeningEnd   = "SELECT set_config('search_path', current_setting('eshu.prev_search_path'), true);"
)

func stopWriteDefinitionSQL(t *testing.T, file string) string {
	t.Helper()
	for _, def := range BootstrapDefinitions() {
		if path.Base(def.Path) == file {
			return def.SQL
		}
	}
	t.Fatalf("bootstrap definitions carry no %s", file)
	return ""
}

func stopWriteCode(sql string) string {
	var code []string
	for _, line := range strings.Split(sql, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "--") {
			code = append(code, line)
		}
	}
	return strings.Join(code, "\n")
}

func stopWriteNormalize(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// stopWriteFunction is one CREATE OR REPLACE FUNCTION name() statement:
// attrs joins the text before AS $tag$ and after the closing tag (139 puts
// LANGUAGE after the body), body is the dollar-quoted text, and start/end
// bound the whole statement including its semicolon.
type stopWriteFunction struct {
	name, attrs, body string
	start, end        int
}

// stopWriteFunctions returns every CREATE OR REPLACE FUNCTION name() in code,
// in order, for either the $$ or the $function$ quoting the migrations use.
func stopWriteFunctions(code string) []stopWriteFunction {
	var out []stopWriteFunction
	for offset := 0; ; {
		head := stopWriteFunctionHead.FindStringSubmatchIndex(code[offset:])
		if head == nil {
			return out
		}
		start := offset + head[0]
		afterName := offset + head[1]
		tag := stopWriteDollarTag.FindStringSubmatchIndex(code[afterName:])
		if tag == nil {
			return out
		}
		quote := code[afterName+tag[2] : afterName+tag[3]]
		bodyStart := afterName + tag[3]
		bodyLen := strings.Index(code[bodyStart:], quote)
		if bodyLen < 0 {
			return out
		}
		bodyEnd := bodyStart + bodyLen
		semi := strings.Index(code[bodyEnd+len(quote):], ";")
		if semi < 0 {
			return out
		}
		end := bodyEnd + len(quote) + semi + 1
		out = append(out, stopWriteFunction{
			name:  code[offset+head[2] : offset+head[3]],
			attrs: stopWriteNormalize(code[afterName:afterName+tag[0]] + " " + code[bodyEnd+len(quote):end-1]),
			body:  code[bodyStart:bodyEnd],
			start: start,
			end:   end,
		})
		offset = end
	}
}

// stopWriteSkeleton replaces each function statement in code with
// <FUNCTION name> and normalizes whitespace, leaving the top-level
// statements around them.
func stopWriteSkeleton(code string) string {
	var b strings.Builder
	last := 0
	for _, fn := range stopWriteFunctions(code) {
		b.WriteString(code[last:fn.start])
		b.WriteString(" <FUNCTION " + fn.name + "> ")
		last = fn.end
	}
	b.WriteString(code[last:])
	return stopWriteNormalize(b.String())
}

// stopWriteShadowColumns derives the fact_records column list from 517's
// shadow DDL (the exact 18 live columns), so a future column fails here
// until 523b's successor compares it.
func stopWriteShadowColumns(t *testing.T) []string {
	t.Helper()
	table := stopWriteShadowTable.FindStringSubmatch(stopWriteDefinitionSQL(t, "517_fact_records_partition_shadow.sql"))
	if table == nil {
		t.Fatal("517 carries no fact_records_partition_shadow column list")
	}
	var columns []string
	for _, m := range stopWriteShadowCol.FindAllStringSubmatch(table[1], -1) {
		columns = append(columns, m[1])
	}
	if len(columns) != 18 || !slices.Contains(columns, "domain_family") {
		t.Fatalf("517 shadow columns = %v, want the 18 live fact_records columns including domain_family", columns)
	}
	return columns
}

// stopWriteShipped is the shipped contract 523b is checked against.
type stopWriteShipped struct {
	functions map[string]stopWriteFunction
	skeleton  string
}

// stopWriteShippedContract reads each function's shipped definition and
// derives the only top-level statement sequence 523b may hold: the five
// functions in order, with 338's own hardening sequence (save, create,
// pin, revoke, restore) around 338's function, copied from 338's text.
func stopWriteShippedContract(t *testing.T) stopWriteShipped {
	t.Helper()
	shipped := stopWriteShipped{functions: map[string]stopWriteFunction{}}
	var parts []string
	for _, fn := range stopWriteShippedFunctions {
		code := stopWriteCode(stopWriteDefinitionSQL(t, fn.file))
		idx := slices.IndexFunc(stopWriteFunctions(code), func(f stopWriteFunction) bool { return f.name == fn.name })
		if idx < 0 {
			t.Fatalf("%s defines no %s()", fn.file, fn.name)
		}
		shipped.functions[fn.name] = stopWriteFunctions(code)[idx]
		if fn.name != "supply_chain_impact_finding_supports_mark_dirty" {
			parts = append(parts, "<FUNCTION "+fn.name+">")
			continue
		}
		start := strings.Index(code, stopWriteHardeningStart)
		end := strings.Index(code, stopWriteHardeningEnd)
		if start < 0 || end < start {
			t.Fatalf("%s carries no search_path save/restore around %s()", fn.file, fn.name)
		}
		parts = append(parts, stopWriteSkeleton(code[start:end+len(stopWriteHardeningEnd)]))
	}
	shipped.skeleton = stopWriteNormalize(strings.Join(parts, " "))
	return shipped
}

// stopWriteBackfillProblems returns every way migrationSQL departs from the
// 523b contract, or nil.
func stopWriteBackfillProblems(migrationSQL string, shipped stopWriteShipped, columns []string) []string {
	var problems []string
	code := stopWriteCode(migrationSQL)
	skeleton := stopWriteSkeleton(code)
	if m := stopWriteForbidden.FindString(skeleton); m != "" {
		problems = append(problems, "forbidden top-level statement "+strconv.Quote(m)+": 523b must only replace functions (zero lock on fact_records)")
	}
	if m := stopWriteUpdateStmt.FindString(skeleton); m != "" {
		problems = append(problems, "data write "+strconv.Quote(m)+": 523b must not read or write rows")
	}
	if skeleton != shipped.skeleton {
		problems = append(problems, "523b top-level statements = "+strconv.Quote(skeleton)+", want exactly "+strconv.Quote(shipped.skeleton))
	}
	replaced := map[string]stopWriteFunction{}
	for _, fn := range stopWriteFunctions(code) {
		replaced[fn.name] = fn
	}
	for _, fn := range stopWriteShippedFunctions {
		want := shipped.functions[fn.name]
		got, ok := replaced[fn.name]
		if !ok {
			problems = append(problems, "523b does not replace "+fn.name+"()")
			continue
		}
		if got.attrs != want.attrs {
			problems = append(problems, fn.name+"() attributes "+strconv.Quote(got.attrs)+" differ from the shipped "+strconv.Quote(want.attrs))
		}
		problems = append(problems, stopWriteGuardProblems(fn.name, fn.guardReturn, got.body, want.body, columns)...)
	}
	return problems
}

func stopWriteGuardProblems(name, guardReturn, body, shippedBody string, columns []string) []string {
	var problems []string
	loc := stopWriteGuardBlock.FindStringSubmatchIndex(body)
	if loc == nil {
		return append(problems, name+"() has no IF TG_OP = 'UPDATE' THEN IF ... THEN RETURN guard")
	}
	if !strings.HasSuffix(body[:loc[0]], "BEGIN") {
		problems = append(problems, name+"() guard is not the first statement after BEGIN (it must run before any lock, lookup, mark, or raise)")
	}
	if got := body[loc[4]:loc[5]]; got != guardReturn {
		problems = append(problems, name+"() guard returns "+got+", want "+guardReturn)
	}
	stripped := body[:loc[0]] + "\n" + body[loc[1]:]
	if stopWriteNormalize(stripped) != stopWriteNormalize(shippedBody) {
		problems = append(problems, name+"() body without the guard differs from the shipped body: the shipped raise, checks, and marks must stay unchanged")
	}
	conditions := strings.Split(body[loc[2]:loc[3]], "\n            AND ")
	if len(conditions) < 2 || conditions[0] != "OLD.domain_family IS NULL" || conditions[1] != "NEW.domain_family IS NOT NULL" {
		return append(problems, name+"() guard does not start with OLD.domain_family IS NULL AND NEW.domain_family IS NOT NULL")
	}
	var compared []string
	for _, condition := range conditions[2:] {
		m := stopWriteCompare.FindStringSubmatch(condition)
		if len(m) != 3 || m[1] != m[2] || m[1] == "domain_family" {
			problems = append(problems, name+"() guard has a condition other than NEW.c IS NOT DISTINCT FROM OLD.c: "+strconv.Quote(condition))
			continue
		}
		compared = append(compared, m[1])
	}
	want := slices.DeleteFunc(slices.Clone(columns), func(c string) bool { return c == "domain_family" })
	slices.Sort(want)
	slices.Sort(compared)
	if !slices.Equal(compared, want) {
		problems = append(problems, name+"() guard compares "+strings.Join(compared, ",")+", want every non-domain_family column "+strings.Join(want, ","))
	}
	return problems
}

// TestFactRecordsStopWriteTriggersBackfillMigrationShape is the GREEN half.
func TestFactRecordsStopWriteTriggersBackfillMigrationShape(t *testing.T) {
	t.Parallel()

	sql := stopWriteDefinitionSQL(t, stopWriteBackfillMigration)
	if problems := stopWriteBackfillProblems(sql, stopWriteShippedContract(t), stopWriteShadowColumns(t)); len(problems) != 0 {
		t.Fatalf("migration %s departs from the #12940 contract:\n- %s", stopWriteBackfillMigration, strings.Join(problems, "\n- "))
	}
	// The 358 raise keeps the pair the reducer classifier fires on.
	for _, want := range []string{
		"ERRCODE = '55000'",
		"CONSTRAINT = 'fact_records_reject_supply_chain_impact_finding'",
		"TABLE = 'fact_records'",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("migration %s lost %s", stopWriteBackfillMigration, want)
		}
	}
}

// TestFactRecordsStopWriteTriggersBackfillMigrationOrder pins 523b between
// 523 and the never-deferred 524 cutover, outside the deferred set, so a
// mid-backfill bootstrap applies it before 524 refuses.
func TestFactRecordsStopWriteTriggersBackfillMigrationOrder(t *testing.T) {
	t.Parallel()

	var names []string
	for _, def := range BootstrapDefinitions() {
		names = append(names, path.Base(def.Path))
	}
	at := slices.Index(names, stopWriteBackfillMigration)
	if at < 1 || at+1 >= len(names) {
		t.Fatalf("%s at index %d of %d bootstrap definitions, want between 523 and 524", stopWriteBackfillMigration, at, len(names))
	}
	if !strings.HasPrefix(names[at-1], "523_") || !strings.HasPrefix(names[at+1], "524_") {
		t.Fatalf("%s sorts between %s and %s, want 523_* then 524_*", stopWriteBackfillMigration, names[at-1], names[at+1])
	}
}

// stopWriteFunctionStart is the index of fn's CREATE statement in s.
func stopWriteFunctionStart(s, fn string) int {
	return strings.Index(s, "CREATE OR REPLACE FUNCTION "+fn+"()")
}

// stopWriteGuardSpan bounds the guard block of fn's body in s; ok is false
// when s holds no such function or guard.
func stopWriteGuardSpan(s, fn string) (start, end int, ok bool) {
	const guardStart = "    IF TG_OP = 'UPDATE' THEN\n"
	const guardEnd = "    END IF;\n    END IF;\n"
	from := stopWriteFunctionStart(s, fn)
	if from < 0 {
		return 0, 0, false
	}
	g := strings.Index(s[from:], guardStart)
	if g < 0 {
		return 0, 0, false
	}
	start = from + g
	e := strings.Index(s[start:], guardEnd)
	if e < 0 {
		return 0, 0, false
	}
	return start, start + e + len(guardEnd), true
}

// moveStopWriteGuardBefore moves fn's guard to just before the first anchor
// after the guard inside fn's body; s is returned unchanged when either is
// missing, which the plant loop reports as a vacuous plant.
func moveStopWriteGuardBefore(s, fn, anchor string) string {
	start, end, ok := stopWriteGuardSpan(s, fn)
	if !ok {
		return s
	}
	guard := s[start:end]
	rest := s[:start] + s[end:]
	at := strings.Index(rest[start:], anchor)
	if at < 0 {
		return s
	}
	at += start
	return rest[:at] + guard + rest[at:]
}

// TestFactRecordsStopWriteTriggersBackfillContractCatchesPlantedViolations is
// the RED half: each plant edits the shipped 523b text once and must be caught.
func TestFactRecordsStopWriteTriggersBackfillContractCatchesPlantedViolations(t *testing.T) {
	t.Parallel()

	shipped := stopWriteDefinitionSQL(t, stopWriteBackfillMigration)
	contract := stopWriteShippedContract(t)
	columns := stopWriteShadowColumns(t)
	const (
		supports = "supply_chain_impact_finding_supports_mark_dirty"
		manifest = "package_manifest_consumption_keys_mark_dirty"
		legacy   = "guard_legacy_container_image_identity_row"
	)
	pinSearchPath := "SELECT set_config('search_path', 'pg_catalog, ' || quote_ident(current_schema()) || ', pg_temp', true);\n"
	for name, plant := range map[string]func(string) string{
		"a column dropped from the comparison": func(s string) string {
			return strings.Replace(s, "\n            AND NEW.payload IS NOT DISTINCT FROM OLD.payload", "", 1)
		},
		"a column dropped from the 338 comparison": func(s string) string {
			at := max(stopWriteFunctionStart(s, supports), 0)
			return s[:at] + strings.Replace(s[at:], "\n            AND NEW.payload IS NOT DISTINCT FROM OLD.payload", "", 1)
		},
		"IS DISTINCT instead of IS NOT DISTINCT": func(s string) string {
			return strings.Replace(s, "NEW.fencing_token IS NOT DISTINCT FROM OLD.fencing_token", "NEW.fencing_token IS DISTINCT FROM OLD.fencing_token", 1)
		},
		"a column compared against another column": func(s string) string {
			return strings.Replace(s, "NEW.scope_id IS NOT DISTINCT FROM OLD.scope_id", "NEW.scope_id IS NOT DISTINCT FROM OLD.generation_id", 1)
		},
		"OR instead of AND": func(s string) string {
			return strings.Replace(s, "\n            AND NEW.fact_id IS NOT DISTINCT FROM OLD.fact_id", "\n            OR NEW.fact_id IS NOT DISTINCT FROM OLD.fact_id", 1)
		},
		"a setting bypass condition": func(s string) string {
			return strings.Replace(s, "\n            AND NEW.payload IS NOT DISTINCT FROM OLD.payload", "\n            AND NEW.payload IS NOT DISTINCT FROM OLD.payload\n            AND current_setting('eshu.bypass', true) = 'on'", 1)
		},
		"guard allows a row already backfilled": func(s string) string {
			return strings.Replace(s, "IF OLD.domain_family IS NULL\n", "IF OLD.domain_family IS NOT NULL\n", 1)
		},
		"guard without TG_OP": func(s string) string {
			return strings.Replace(s, "IF TG_OP = 'UPDATE' THEN", "IF TRUE THEN", 1)
		},
		"guard after the advisory lock": func(s string) string {
			return moveStopWriteGuardBefore(s, legacy, "    PERFORM pg_advisory_xact_lock(\n")
		},
		"139 guard after the sidecar check": func(s string) string {
			return moveStopWriteGuardBefore(s, manifest, "\n    IF TG_OP = 'UPDATE' THEN\n        INSERT")
		},
		"338 guard returns NEW": func(s string) string {
			start, end, ok := stopWriteGuardSpan(s, supports)
			if !ok {
				return s
			}
			return s[:start] + strings.Replace(s[start:end], "RETURN NULL;", "RETURN NEW;", 1) + s[end:]
		},
		"338 guard removed": func(s string) string {
			start, end, ok := stopWriteGuardSpan(s, supports)
			if !ok {
				return s
			}
			return s[:start] + s[end:]
		},
		"edited 092 raise message": func(s string) string {
			return strings.Replace(s, "writes are disabled for a digest_v3-capable scope", "writes are disabled", 1)
		},
		"358 raise without constraint name": func(s string) string {
			return strings.Replace(s, "        CONSTRAINT = 'fact_records_reject_supply_chain_impact_finding',\n", "", 1)
		},
		"513 isolation check removed": func(s string) string {
			return strings.Replace(s, "'read committed',\n        'read uncommitted'", "'read committed',\n        'read uncommitted',\n        'repeatable read'", 1)
		},
		"338 dirty mark changed": func(s string) string {
			return strings.Replace(s, "SET dirty_version = dirty.dirty_version + 1, marked_at = now();", "SET marked_at = now();", 1)
		},
		"139 sidecar check removed": func(s string) string {
			return strings.Replace(s, "    IF current_setting('eshu.package_manifest_consumption_keys_writer', true) = 'sidecar' THEN\n        RETURN NULL;\n    END IF;\n", "", 1)
		},
		"SECURITY DEFINER added to 358": func(s string) string {
			return strings.Replace(s, "LANGUAGE plpgsql\nAS $function$\nBEGIN", "LANGUAGE plpgsql\nSECURITY DEFINER\nAS $function$\nBEGIN", 1)
		},
		"SECURITY DEFINER added to 139": func(s string) string {
			at := max(stopWriteFunctionStart(s, manifest), 0)
			return s[:at] + strings.Replace(s[at:], "LANGUAGE plpgsql\nAS $function$", "LANGUAGE plpgsql\nSECURITY DEFINER\nAS $function$", 1)
		},
		"SECURITY DEFINER dropped from 338": func(s string) string {
			return strings.Replace(s, "LANGUAGE plpgsql\nSECURITY DEFINER\nAS $function$", "LANGUAGE plpgsql\nAS $function$", 1)
		},
		"338 search_path pin missing": func(s string) string {
			return strings.Replace(s, "ALTER FUNCTION "+supports+"() SET search_path FROM CURRENT;\n", "", 1)
		},
		"338 PUBLIC revoke missing": func(s string) string {
			return strings.Replace(s, "REVOKE ALL ON FUNCTION "+supports+"() FROM PUBLIC;\n", "", 1)
		},
		"338 search_path pinned before the CREATE": func(s string) string {
			at := stopWriteFunctionStart(s, supports)
			if at < 0 || !strings.Contains(s, pinSearchPath) {
				return s
			}
			s = strings.Replace(s, pinSearchPath, "", 1)
			at = stopWriteFunctionStart(s, supports)
			return s[:at] + pinSearchPath + s[at:]
		},
		"338 caller search_path not restored": func(s string) string {
			return strings.Replace(s, stopWriteHardeningEnd+"\n", "", 1)
		},
		"a CREATE TRIGGER added": func(s string) string {
			return s + "\nCREATE OR REPLACE TRIGGER t BEFORE UPDATE ON fact_records FOR EACH ROW EXECUTE FUNCTION reject_supply_chain_impact_finding_fact_record_write();\n"
		},
		"an ALTER TABLE added": func(s string) string {
			return s + "\nALTER TABLE fact_records ENABLE TRIGGER ALL;\n"
		},
		"a data write added": func(s string) string {
			return s + "\nUPDATE fact_records SET domain_family = fact_domain_family(fact_kind) WHERE domain_family IS NULL;\n"
		},
		"a dirty-table cleanup added": func(s string) string {
			return s + "\nDELETE FROM supply_chain_impact_finding_supports_dirty;\n"
		},
		"one function not replaced": func(s string) string {
			return strings.Replace(s, "CREATE OR REPLACE FUNCTION "+legacy+"()", "CREATE OR REPLACE FUNCTION "+legacy+"_v2()", 1)
		},
		"139 function not replaced": func(s string) string {
			return strings.Replace(s, "CREATE OR REPLACE FUNCTION "+manifest+"()", "CREATE OR REPLACE FUNCTION "+manifest+"_v2()", 1)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			planted := plant(shipped)
			if planted == shipped {
				t.Fatal("the plant did not change the migration text: the test would pass vacuously")
			}
			if problems := stopWriteBackfillProblems(planted, contract, columns); len(problems) == 0 {
				t.Fatalf("the contract check accepted a planted violation (%s)", name)
			}
		})
	}
}
