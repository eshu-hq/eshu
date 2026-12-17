// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sqlguard

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// factRecordsIndexMigrationCutoff is the first migration number where new
// fact_records payload JSONB expression or gin_trgm_ops indexes are banned
// with zero tolerance (#12922). Shipped migrations 001..524 are untouched.
const factRecordsIndexMigrationCutoff = 525

// factRecordsCreateIndexHeaderPattern matches a CREATE [UNIQUE] INDEX
// statement targeting fact_records or any fact_records_<suffix> partition leaf
// (capturing the target table name so known non-leaf metadata tables can be
// exempted without failing open on future domain-family or default leaves).
var factRecordsCreateIndexHeaderPattern = regexp.MustCompile(
	`(?i)\bCREATE\s+(?:UNIQUE\s+)?INDEX\b[\s\S]*?\bON\s+(?:ONLY\s+)?(?:(?:"?[a-z_][a-z0-9_]*"?|%[0-9$]*I)\s*\.\s*)?"?(fact_records(?:_[a-z0-9_]+)?)"?\b`,
)

// factRecordsNonLeafTables are auxiliary metadata/staging tables whose names
// share the fact_records_ prefix but are not fact_records partitions.
var factRecordsNonLeafTables = map[string]struct{}{
	"fact_records_partition_backfill_markers":  {},
	"fact_records_partition_backfill_progress": {},
	"fact_records_partition_delta":             {},
}

var (
	ginTrgmOpsPattern     = regexp.MustCompile(`(?i)\bgin_trgm_ops\b`)
	payloadColumnPattern  = regexp.MustCompile(`(?i)\bpayload\b`)
	executeKeywordPattern = regexp.MustCompile(`(?i)\bEXECUTE\b`)
)

// schemaFactRecordsIndexAllowlist pins the exact baseline counts of legacy
// fact_records payload / gin_trgm_ops indexes in schema/data-plane/postgres/
// so existing baseline files remain untouched while no new offending index can
// be added there.
var schemaFactRecordsIndexAllowlist = map[string]int{
	"schema/data-plane/postgres/003_fact_records.sql":                          53,
	"schema/data-plane/postgres/003_service_catalog_fact_record_indexes.sql":   6,
	"schema/data-plane/postgres/003a_fact_record_sbom_attestation_indexes.sql": 11,
}

func checkFactRecordsIndexStatement(relPath string, startLine int, stmtText string) []string {
	var violations []string
	noStrings := stripSQLSingleQuotedBodies(stmtText)
	if m := factRecordsCreateIndexHeaderPattern.FindStringSubmatchIndex(noStrings); m != nil {
		targetTable := strings.ToLower(noStrings[m[2]:m[3]])
		if _, exempt := factRecordsNonLeafTables[targetTable]; !exempt {
			tail := noStrings[m[1]:]
			hasTrgm := ginTrgmOpsPattern.MatchString(tail)
			hasPayload := payloadColumnPattern.MatchString(tail)
			if hasTrgm || hasPayload {
				var reasons []string
				if hasPayload {
					reasons = append(reasons, "payload JSONB expression")
				}
				if hasTrgm {
					reasons = append(reasons, "gin_trgm_ops")
				}
				violations = append(violations, fmt.Sprintf(
					"%s:%d: forbidden %s index (%s): %s",
					relPath, startLine, targetTable, strings.Join(reasons, " + "), collapseWhitespace(stmtText, 140),
				))
			}
		}
	}

	// Inspect dynamic DDL inside PL/pgSQL EXECUTE '...' and EXECUTE format('...', ...)
	// so DO $$ BEGIN EXECUTE format('CREATE INDEX ...'); END $$ cannot bypass the gate.
	if executeKeywordPattern.MatchString(noStrings) {
		for _, embedded := range extractSQLSingleQuotedStrings(stmtText) {
			embeddedLine := startLine + embedded.startLine - 1
			for _, innerStmt := range splitSQLStatements(stripSQLComments(embedded.text)) {
				violations = append(violations, checkFactRecordsIndexStatement(relPath, embeddedLine+innerStmt.startLine-1, innerStmt.text)...)
			}
		}
	}
	return violations
}

func factRecordsIndexViolations(relPath, sqlText string) []string {
	stripped := stripSQLComments(sqlText)
	stmts := splitSQLStatements(stripped)
	var violations []string
	for _, stmt := range stmts {
		violations = append(violations, checkFactRecordsIndexStatement(relPath, stmt.startLine, stmt.text)...)
	}
	return violations
}

func scanFactRecordsIndexMigrations(t *testing.T, repoRoot, migrationsDir string, cutoff int) (int, []string) {
	t.Helper()
	files := collectSQLFiles(t, migrationsDir)
	var violations []string
	for _, path := range files {
		num, ok := parseMigrationNumber(path)
		if !ok || num < cutoff {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read migration %s: %v", path, err)
		}
		rel, err := filepath.Rel(repoRoot, path)
		if err != nil {
			t.Fatalf("relativize %s: %v", path, err)
		}
		violations = append(violations, factRecordsIndexViolations(filepath.ToSlash(rel), string(raw))...)
	}
	return len(files), violations
}

// TestNoNewFactRecordsPayloadOrTrgmIndexes enforces zero tolerance on
// migrations >= 525 and an exact-count burn-down ratchet on
// schema/data-plane/postgres/ against fact_records payload JSONB expression
// and gin_trgm_ops indexes (#12922).
func TestNoNewFactRecordsPayloadOrTrgmIndexes(t *testing.T) {
	t.Parallel()
	repoRoot := repoRootFromTest(t)

	migrationsDir := filepath.Join(repoRoot, "go", "internal", "storage", "postgres", "migrations")
	totalMigrations, migViolations := scanFactRecordsIndexMigrations(t, repoRoot, migrationsDir, factRecordsIndexMigrationCutoff)
	if totalMigrations < minMigrationsSQLFiles {
		t.Fatalf("examined %d migration SQL files, want at least %d", totalMigrations, minMigrationsSQLFiles)
	}
	if len(migViolations) > 0 {
		t.Fatalf("forbidden fact_records indexes in migrations >= %d (#12922):\n%s",
			factRecordsIndexMigrationCutoff, strings.Join(migViolations, "\n"))
	}

	schemaDir := filepath.Join(repoRoot, "schema", "data-plane", "postgres")
	schemaFiles := collectSQLFiles(t, schemaDir)
	if len(schemaFiles) < minSchemaSQLFiles {
		t.Fatalf("examined %d schema SQL files, want at least %d", len(schemaFiles), minSchemaSQLFiles)
	}
	schemaCounts := make(map[string]int)
	var schemaSites []string
	for _, path := range schemaFiles {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read schema SQL %s: %v", path, err)
		}
		rel, err := filepath.Rel(repoRoot, path)
		if err != nil {
			t.Fatalf("relativize %s: %v", path, err)
		}
		relSlash := filepath.ToSlash(rel)
		found := factRecordsIndexViolations(relSlash, string(raw))
		if len(found) > 0 {
			schemaCounts[relSlash] = len(found)
			schemaSites = append(schemaSites, found...)
		}
	}
	t.Logf("fact_records index guardrail examined %d migration files and %d schema files (baseline counts=%v)",
		totalMigrations, len(schemaFiles), schemaCounts)
	if ratchetViolations := evaluateAllowlistRatchet(schemaCounts, schemaFactRecordsIndexAllowlist); len(ratchetViolations) > 0 {
		t.Fatalf("schema/data-plane/postgres fact_records index ratchet failed (#12922):\n%s\n\nmatched sites (%d):\n%s",
			strings.Join(ratchetViolations, "\n"), len(schemaSites), strings.Join(schemaSites, "\n"))
	}
}

// TestFactRecordsIndexDetector proves RED-on-violation and GREEN-on-clean
// across expression indexes, gin_trgm_ops, multi-line CONCURRENTLY statements,
// dynamic EXECUTE/EXECUTE format DDL, future/default partition leaves, E'...'
// escape strings, comments, DROP INDEX, other tables, and clean btree indexes.
func TestFactRecordsIndexDetector(t *testing.T) {
	t.Parallel()
	badCases := []struct {
		name string
		sql  string
	}{
		{
			name: "payload_arrow_text",
			sql:  `CREATE INDEX idx_bad_1 ON fact_records ((payload->>'foo'));`,
		},
		{
			name: "payload_arrow_jsonb_multiline_concurrently",
			sql: "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_bad_2\n" +
				"    ON ONLY public.fact_records USING GIN (\n" +
				"        (payload->'candidate_ids')\n" +
				"    );",
		},
		{
			name: "payload_hash_arrow_text",
			sql:  `CREATE UNIQUE INDEX idx_bad_3 ON fact_records ((payload #>> '{a,b}'), domain_family);`,
		},
		{
			name: "payload_hash_arrow_jsonb",
			sql:  `CREATE INDEX idx_bad_4 ON fact_records USING GIN ((payload #> '{a,b}'));`,
		},
		{
			name: "payload_gin_path_ops",
			sql:  `CREATE INDEX idx_bad_5 ON fact_records USING GIN (payload jsonb_path_ops);`,
		},
		{
			name: "gin_trgm_ops_on_non_payload_column",
			sql:  `CREATE INDEX idx_bad_6 ON fact_records USING gin (source_uri gin_trgm_ops);`,
		},
		{
			name: "gin_trgm_ops_and_payload",
			sql:  `CREATE INDEX idx_bad_7 ON fact_records USING gin (lower((payload::text)) gin_trgm_ops);`,
		},
		{
			name: "partition_leaf_payload",
			sql:  `CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_bad_8 ON fact_records_code ((payload->>'repo_id'));`,
		},
		{
			name: "partition_default_and_future_leaf",
			sql:  `CREATE INDEX idx_bad_default ON fact_records_default ((payload->>'repo_id'));`,
		},
		{
			name: "future_family_leaf",
			sql:  `CREATE INDEX idx_bad_future ON fact_records_telemetry ((payload->>'k'));`,
		},
		{
			name: "where_predicate_uses_payload",
			sql:  `CREATE INDEX idx_bad_9 ON fact_records (domain_family, scope_id) WHERE payload->>'active' = 'true';`,
		},
		{
			name: "do_block_execute_format",
			sql:  "DO $$ BEGIN EXECUTE format('CREATE INDEX idx_dyn ON %I.fact_records ((payload->>''x''))', current_schema()); END $$;",
		},
		{
			name: "do_block_execute_literal_trgm",
			sql:  "DO $$ BEGIN EXECUTE 'CREATE INDEX idx_dyn_trgm ON fact_records USING gin (source_uri gin_trgm_ops)'; END $$;",
		},
		{
			name: "after_escape_string_with_backslash_quote",
			sql:  `SELECT E'it\'s; trick'; CREATE INDEX idx_after_escape ON fact_records ((payload->>'x'));`,
		},
	}
	for _, tc := range badCases {
		v := factRecordsIndexViolations("525_test.sql", tc.sql)
		if len(v) != 1 {
			t.Errorf("bad case %s: violations = %v, want exactly 1", tc.name, v)
		}
	}

	cleanCases := []struct {
		name string
		sql  string
	}{
		{
			name: "line_and_block_comments_mentioning_payload_and_trgm",
			sql: "-- Dropping legacy ON fact_records ((payload->>'foo')) gin_trgm_ops\n" +
				"/* CREATE INDEX idx ON fact_records USING gin (lower((payload::text)) gin_trgm_ops); */\n" +
				"SELECT 1;\n",
		},
		{
			name: "drop_index",
			sql:  `DROP INDEX CONCURRENTLY IF EXISTS fact_records_anchor_payload_trgm_idx;`,
		},
		{
			name: "other_table_payload_and_trgm",
			sql: "CREATE INDEX idx_other_1 ON other_table ((payload->>'foo'));\n" +
				"CREATE INDEX idx_other_2 ON content_files USING gin (content gin_trgm_ops);\n",
		},
		{
			name: "clean_btree_on_fact_records",
			sql: "CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_clean_idx\n" +
				"    ON fact_records (domain_family, scope_id, generation_id)\n" +
				"    WHERE is_tombstone = FALSE;\n",
		},
		{
			name: "string_literal_named_payload",
			sql: "CREATE INDEX idx_kind ON fact_records (domain_family, fact_kind)\n" +
				"    WHERE fact_kind = 'payload_event';\n",
		},
		{
			name: "execute_format_clean_btree",
			sql:  "DO $$ BEGIN EXECUTE format('CREATE INDEX idx_ok ON %I.fact_records (domain_family, scope_id)', current_schema()); END $$;",
		},
	}
	for _, tc := range cleanCases {
		if v := factRecordsIndexViolations("525_clean.sql", tc.sql); len(v) != 0 {
			t.Errorf("clean case %s: unexpected violations = %v", tc.name, v)
		}
	}
}

// TestFactRecordsIndexMigrationCutoff proves shipped migrations < 525 are
// exempt while migrations >= 525 (including letter-suffixed ones like 525b)
// are enforced.
func TestFactRecordsIndexMigrationCutoff(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	migDir := filepath.Join(root, "migrations")
	if err := os.MkdirAll(migDir, 0o755); err != nil {
		t.Fatalf("mkdir migrations: %v", err)
	}
	files := map[string]string{
		"524_legacy.sql":   `CREATE INDEX idx_524 ON fact_records ((payload->>'legacy'));`,
		"525_bad.sql":      `CREATE INDEX idx_525 ON fact_records ((payload->>'new_bad'));`,
		"525b_clean.sql":   `CREATE INDEX idx_525b ON fact_records (domain_family, scope_id);`,
		"526_bad_trgm.sql": `CREATE INDEX idx_526 ON fact_records USING gin (source_uri gin_trgm_ops);`,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(migDir, name), []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	total, violations := scanFactRecordsIndexMigrations(t, root, migDir, factRecordsIndexMigrationCutoff)
	if total != 4 {
		t.Fatalf("total files = %d, want 4", total)
	}
	if len(violations) != 2 {
		t.Fatalf("violations = %v, want 2 (525_bad.sql and 526_bad_trgm.sql)", violations)
	}
	if !strings.HasPrefix(violations[0], "migrations/525_bad.sql:") || !strings.HasPrefix(violations[1], "migrations/526_bad_trgm.sql:") {
		t.Fatalf("unexpected violation sites: %v", violations)
	}
}
