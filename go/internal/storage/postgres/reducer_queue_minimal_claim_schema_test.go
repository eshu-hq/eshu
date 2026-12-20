// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"regexp"
	"sort"
	"strings"
	"testing"
)

// reducerClaimCapabilityColumnsSchemaSQL keeps minimal Claim/ClaimBatch test
// schemas aligned with the post-base fact_work_items columns referenced by
// production SQL. These harnesses intentionally omit fact_records, so
// applying the complete container-image migrations would add unrelated schema
// dependencies.
//
// The tracked set is derived, not listed:
// TestReducerClaimCapabilityColumnsSchemaTracksClaimSQL extracts every
// fact_work_items column the production claim/ack constants reference and
// requires this statement to define each one the base fact_work_items
// migration does not. The reopened_at and last_requeue_reason columns below
// duplicate their companion migrations (reducer_work_item_reopened_at and
// fact_work_items_last_requeue_reason), which harnesses also apply; keeping
// them declared here lets the derived assertion read against this one
// statement instead of re-encoding each harness's composition.
const reducerClaimCapabilityColumnsSchemaSQL = `
ALTER TABLE fact_work_items
    ADD COLUMN IF NOT EXISTS
        container_image_identity_v2_required
        BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS
        container_image_identity_claim_epoch BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS
        container_image_identity_v2_authorized_status
        TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS
        container_image_identity_v3_required
        BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS
        container_image_identity_v3_authorized_status
        TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS
        provenance_edge_identity_upgrade_required
        BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS
        cross_scope_replay_required
        BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS
        reopened_at
        TIMESTAMPTZ NULL,
    ADD COLUMN IF NOT EXISTS
        last_requeue_reason
        TEXT NULL,
    ADD COLUMN IF NOT EXISTS
        replay_attempt_baseline
        BIGINT NOT NULL DEFAULT 0
`

func TestReducerClaimCapabilityColumnsSchemaTracksClaimSQL(t *testing.T) {
	t.Parallel()

	productionSQL := []string{
		claimReducerWorkBatchQuery,
		ackReducerWorkQuery,
		ackReducerWorkBatchQuery(),
	}
	referenced := reducerClaimSQLIdentifiers(productionSQL)
	universe, base := factWorkItemsMigrationColumnSets(t)
	defined := reducerClaimCapabilityDefinedColumns()

	expected := make(map[string]bool)
	for column := range referenced {
		if !universe[column] {
			continue
		}
		if base[column] {
			continue
		}
		expected[column] = true
	}
	if len(expected) == 0 {
		t.Fatal("derived no expected capability columns: the production-SQL or migration parse is broken")
	}
	// Anchor the two extraction paths the assertion depends on. The first is
	// a bare expression reference (ack reads cross_scope_replay_required
	// unqualified in its payload CASE, #11943); the second is a SET-assignment
	// target. If either anchor ever drops out of the derived set, the
	// extractor regressed — it does not mean the column left production SQL.
	for _, anchor := range []string{
		"cross_scope_replay_required",
		"container_image_identity_v2_required",
	} {
		if !expected[anchor] {
			t.Errorf("derived expected set lost anchor column %q: the production-SQL extractor regressed", anchor)
		}
	}
	for _, column := range sortedBoolKeys(expected) {
		if !defined[column] {
			t.Errorf("minimal Claim/ClaimBatch schema missing production column %q: add it to reducerClaimCapabilityColumnsSchemaSQL", column)
		}
	}
}

// reducerClaimSQLIdentifierRE matches one SQL identifier token. Placeholders
// ($1), numerals, and operators never match; string literals and comments are
// removed by stripReducerClaimSQLNoise before this runs.
var reducerClaimSQLIdentifierRE = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

// reducerClaimSQLIdentifiers returns the lowercased set of identifier tokens
// appearing as code (not comments, string literals, or quoted-literal
// content) across the given SQL statements.
//
// The set is a token superset, not a resolved column list: CTE aliases,
// other-table columns, and subquery output names that collide with a
// fact_work_items column name are included (bounded harm — the caller
// intersects with the migration-derived universe), and double-quoted
// identifiers are lowercased, so a quoted camelCase name conflates with
// its lowercase spelling.
func reducerClaimSQLIdentifiers(queries []string) map[string]bool {
	identifiers := make(map[string]bool)
	for _, query := range queries {
		for _, token := range reducerClaimSQLIdentifierRE.FindAllString(stripReducerClaimSQLNoise(query), -1) {
			identifiers[strings.ToLower(token)] = true
		}
	}
	return identifiers
}

// stripReducerClaimSQLNoise removes line comments, block comments, and
// single-quoted string literals (doubled-quote escapes) from SQL, and unwraps
// double-quoted identifiers to their content so a quoted column reference
// still scans as its column name. Each removed span is replaced with a
// single space so the tokens on either side cannot merge: ADD/**/COLUMN
// and ALTER/**/TABLE must still scan as separate keywords.
//
// Known limitations (accepted; see reducerClaimSQLIdentifiers): nested
// block comments terminate at the first */, and E'...' escapes and
// dollar-quoted ($$...) bodies are not unwrapped. The production
// claim/ack statements use none of these; one appearing there must extend
// this scanner.
func stripReducerClaimSQLNoise(sql string) string {
	var cleaned strings.Builder
	cleaned.Grow(len(sql))
	i := 0
	for i < len(sql) {
		switch {
		case strings.HasPrefix(sql[i:], "--"):
			end := strings.IndexByte(sql[i:], '\n')
			if end < 0 {
				i = len(sql)
			} else {
				i += end
			}
			cleaned.WriteByte(' ')
		case strings.HasPrefix(sql[i:], "/*"):
			end := strings.Index(sql[i+2:], "*/")
			if end < 0 {
				i = len(sql)
			} else {
				i += end + 4
			}
			cleaned.WriteByte(' ')
		case sql[i] == '\'':
			i++
			for i < len(sql) {
				if sql[i] == '\'' {
					if i+1 < len(sql) && sql[i+1] == '\'' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			cleaned.WriteByte(' ')
		case sql[i] == '"':
			i++
			for i < len(sql) {
				if sql[i] == '"' {
					if i+1 < len(sql) && sql[i+1] == '"' {
						cleaned.WriteByte('"')
						i += 2
						continue
					}
					i++
					break
				}
				cleaned.WriteByte(sql[i])
				i++
			}
		default:
			cleaned.WriteByte(sql[i])
			i++
		}
	}
	return cleaned.String()
}

// factWorkItemsAlterTableRE finds one ALTER TABLE fact_work_items
// statement head; the ADD COLUMN clause names are collected from the
// statement remainder that follows it. The ONLY marker is tolerated.
var factWorkItemsAlterTableRE = regexp.MustCompile(`(?i)ALTER\s+TABLE\s+(?:ONLY\s+)?(?:IF\s+EXISTS\s+)?(?:[A-Za-z_][A-Za-z0-9_]*\.)?fact_work_items\b`)

// factWorkItemsAddColumnRE matches one ADD COLUMN name, tolerating the
// IF NOT EXISTS guard, wrapping quotes, and newlines between keywords.
// The COLUMN keyword itself is optional (Postgres permits bare
// ADD <name>); match[1] reports whether COLUMN was present, so callers
// can reject a bare ADD CONSTRAINT / ADD PRIMARY KEY clause that would
// otherwise capture a keyword as a column name.
var factWorkItemsAddColumnRE = regexp.MustCompile(`(?i)ADD\s+(COLUMN\s+)?(?:IF\s+NOT\s+EXISTS\s+)?"?([A-Za-z_][A-Za-z0-9_]*)"?`)

// factWorkItemsAddedColumnNames returns the lowercased column names from
// the ADD clauses in fragment. A bare ADD (no COLUMN keyword) naming a
// constraint-leading keyword (CONSTRAINT, PRIMARY KEY, ...) contributes
// nothing.
func factWorkItemsAddedColumnNames(fragment string) []string {
	var names []string
	for _, match := range factWorkItemsAddColumnRE.FindAllStringSubmatch(fragment, -1) {
		name := strings.ToLower(match[2])
		if match[1] == "" && factWorkItemsNonColumnLeads[name] {
			continue
		}
		names = append(names, name)
	}
	return names
}

// factWorkItemsCreateTableRE finds the CREATE TABLE fact_work_items head;
// the column list that follows it is parsed with balanced parens.
var factWorkItemsCreateTableRE = regexp.MustCompile(`(?i)CREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?(?:[A-Za-z_][A-Za-z0-9_]*\.)?fact_work_items\s*\(`)

// factWorkItemsNonColumnLeads skips constraint lines while parsing a
// CREATE TABLE body: those start with a keyword rather than a column name.
var factWorkItemsNonColumnLeads = map[string]bool{
	"constraint": true, "primary": true, "foreign": true,
	"unique": true, "check": true, "like": true, "exclude": true,
}

// factWorkItemsMigrationColumnSets derives two column sets from the embedded
// migration payloads, which stay the single source of truth: universe holds
// every fact_work_items column defined anywhere (base CREATE TABLE plus
// every ALTER TABLE fact_work_items ADD COLUMN, including comma-separated
// multi-add and conditional DO-block forms), and base holds the same parse
// restricted to the base fact_work_items migration.
func factWorkItemsMigrationColumnSets(t *testing.T) (universe, base map[string]bool) {
	t.Helper()

	universe = make(map[string]bool)
	for _, def := range BootstrapDefinitions() {
		for column := range parseFactWorkItemsDefinedColumns(def.SQL) {
			universe[column] = true
		}
	}
	if len(universe) == 0 {
		t.Fatal("derived no fact_work_items columns from embedded migrations")
	}
	base = parseFactWorkItemsDefinedColumns(MigrationSQL("fact_work_items"))
	if len(base) == 0 {
		t.Fatal("derived no base fact_work_items columns from MigrationSQL(\"fact_work_items\")")
	}
	for column := range base {
		if !universe[column] {
			t.Fatalf("base column %q missing from the migration-derived universe", column)
		}
	}
	return universe, base
}

// parseFactWorkItemsDefinedColumns extracts the fact_work_items columns a
// migration payload defines, via its CREATE TABLE body and every ALTER
// TABLE fact_work_items ADD COLUMN clause. Literals and comments are
// stripped first so pg_attribute probes (attname = '...') and commentary
// cannot contribute names.
func parseFactWorkItemsDefinedColumns(payload string) map[string]bool {
	columns := make(map[string]bool)
	cleaned := stripReducerClaimSQLNoise(payload)
	for _, fragment := range strings.Split(cleaned, ";") {
		if !factWorkItemsAlterTableRE.MatchString(fragment) {
			continue
		}
		for _, column := range factWorkItemsAddedColumnNames(fragment) {
			columns[column] = true
		}
	}
	if loc := factWorkItemsCreateTableRE.FindStringIndex(cleaned); loc != nil {
		for column := range parseCreateTableBodyColumns(cleaned[loc[1]:]) {
			columns[column] = true
		}
	}
	return columns
}

// parseCreateTableBodyColumns parses the column list following an already
// matched CREATE TABLE head: top-level comma items contribute their leading
// identifier unless it opens a table constraint.
func parseCreateTableBodyColumns(body string) map[string]bool {
	columns := make(map[string]bool)
	depth := 0
	itemStart := 0
	flush := func(end int) {
		item := strings.TrimSpace(body[itemStart:end])
		if item == "" {
			return
		}
		lead := strings.ToLower(reducerClaimSQLIdentifierRE.FindString(item))
		if lead == "" || factWorkItemsNonColumnLeads[lead] {
			return
		}
		columns[lead] = true
	}
	for i := 0; i < len(body); i++ {
		switch body[i] {
		case '(':
			depth++
		case ')':
			if depth == 0 {
				flush(i)
				return columns
			}
			depth--
		case ',':
			if depth == 0 {
				flush(i)
				itemStart = i + 1
			}
		}
	}
	return columns
}

// reducerClaimCapabilityDefinedColumns returns the lowercased column names
// the minimal-schema statement defines, parsed from its own ADD COLUMN
// clauses rather than asserted against a second hand-maintained list.
// Comment and literal noise is stripped first so a commented-out clause
// does not count as defined.
func reducerClaimCapabilityDefinedColumns() map[string]bool {
	defined := make(map[string]bool)
	for _, column := range factWorkItemsAddedColumnNames(stripReducerClaimSQLNoise(reducerClaimCapabilityColumnsSchemaSQL)) {
		defined[column] = true
	}
	return defined
}

func sortedBoolKeys(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
