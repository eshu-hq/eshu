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

// toRegclassMigrationCutoff is the first migration number where unqualified or
// hardcoded-public to_regclass('...') calls are banned with zero tolerance
// (#12922). Shipped migrations 001..524 are untouched.
const toRegclassMigrationCutoff = 525

const (
	// sqlStringAtom matches one single-quoted, escape-quoted (E'...'), or
	// dollar-quoted ($$...$$) SQL string literal.
	sqlStringAtom = `(?:(?:[eE])?'(?:[^'\\]|''|\\.)*'|\$\$(?:[^$]|\$[^$])*\$\$)`
	// sqlRegclassCast matches optional string type casts inside to_regclass(...).
	sqlRegclassCast = `(?:\s*::\s*(?:text|cstring|name|varchar(?:\s*\(\s*\d+\s*\))?|character\s+varying(?:\s*\(\s*\d+\s*\))?))?`
)

// toRegclassLiteralPattern matches to_regclass(...) (including pg_catalog.to_regclass
// and quoted "to_regclass") whose argument is one or more constant SQL string
// literals (plain '...', E'...', $$...$$, or pure literal || concatenations)
// with an optional string cast. Dynamic calls such as
// to_regclass(current_schema() || '.fact_records'),
// to_regclass(quote_ident(current_schema()) || '.fact_records'),
// to_regclass(format('%I.%I', current_schema(), 'fact_records')),
// to_regclass($1), or to_regclass(col_name) do not match.
var toRegclassLiteralPattern = regexp.MustCompile(
	`(?i)(?:\b|")to_regclass"?\s*\(\s*(` + sqlStringAtom + `(?:\s*\|\|\s*` + sqlStringAtom + `)*)` + sqlRegclassCast + `\s*\)`,
)

var sqlStringAtomPattern = regexp.MustCompile(sqlStringAtom)

// unquoteSQLConstantExpr folds a pure SQL string literal expression (such as
// 'fact_records', E'fact_records', $$fact_records$$, or 'pub' || 'lic.fact_records')
// into its logical string value.
func unquoteSQLConstantExpr(expr string) string {
	atoms := sqlStringAtomPattern.FindAllString(expr, -1)
	var buf strings.Builder
	for _, atom := range atoms {
		switch {
		case strings.HasPrefix(atom, "$$") && strings.HasSuffix(atom, "$$"):
			buf.WriteString(atom[2 : len(atom)-2])
		case len(atom) >= 3 && (atom[0] == 'E' || atom[0] == 'e') && atom[1] == '\'' && atom[len(atom)-1] == '\'':
			inner := atom[2 : len(atom)-1]
			for i := 0; i < len(inner); i++ {
				if inner[i] == '\\' && i+1 < len(inner) {
					buf.WriteByte(inner[i+1])
					i++
					continue
				}
				if inner[i] == '\'' && i+1 < len(inner) && inner[i+1] == '\'' {
					buf.WriteByte('\'')
					i++
					continue
				}
				buf.WriteByte(inner[i])
			}
		case len(atom) >= 2 && atom[0] == '\'' && atom[len(atom)-1] == '\'':
			buf.WriteString(strings.ReplaceAll(atom[1:len(atom)-1], "''", "'"))
		}
	}
	return buf.String()
}

// schemaToRegclassAllowlist pins legacy unqualified to_regclass('...') calls in
// schema/data-plane/postgres/ baseline files.
var schemaToRegclassAllowlist = map[string]int{
	"schema/data-plane/postgres/003b_eshu_search_index.sql": 2,
}

// goToRegclassAllowlist pins the exact existing unqualified or hardcoded-public
// to_regclass('...') call sites in production Go code at HEAD. Any growth, new
// file, or unrecorded decrease fails TestNoNewUnqualifiedToRegclass.
var goToRegclassAllowlist = map[string]int{
	"go/cmd/read-api-latency-gate/infra_readiness.go":                                   3,
	"go/internal/query/supply/chain/impact/readiness_scanner_authorization.go":          1,
	"go/internal/reducer/status/summary/runner.go":                                      1,
	"go/internal/storage/postgres/generation_retention_sql.go":                          3,
	"go/internal/storage/postgres/partitionbackfill/fact_records_partition_backfill.go": 1,
	"go/internal/storage/postgres/search/index/retention/reindex_sql.go":                3,
	"go/internal/storage/postgres/search/index/retention/sql.go":                        2,
	"go/internal/storage/postgres/status/summary/select.go":                             1,
	"go/internal/storage/postgres/supply_chain_impact_fact_write_stop_watch.go":         1,
	"go/internal/testutil/postgresproof/finding_write_stop.go":                          2,
}

// isForbiddenToRegclassArg reports whether a literal string argument passed to
// to_regclass('...') breaks search_path isolation in disposable schemas:
//   - bare relation names with no schema qualifier (for example 'fact_records'), OR
//   - hardcoded 'public.' / '"public".' schema qualifiers (which resolve public
//     instead of current_schema() inside isolated test schemas).
//
// Explicit non-public dedicated schema literals (for example
// 'eshu_security.role_policy_state') are permitted.
func isForbiddenToRegclassArg(arg string) (string, bool) {
	trimmed := strings.TrimSpace(arg)
	dot := strings.IndexByte(trimmed, '.')
	if dot < 0 {
		return "unqualified relation literal", true
	}
	schema := strings.TrimSpace(trimmed[:dot])
	schema = strings.Trim(schema, `"`)
	if strings.EqualFold(schema, "public") {
		return "hardcoded public schema literal (use current_schema())", true
	}
	return "", false
}

func unqualifiedToRegclassViolations(relPath string, baseLine int, sqlText string) []string {
	cleaned := stripSQLComments(sqlText)
	matches := toRegclassLiteralPattern.FindAllStringSubmatchIndex(cleaned, -1)
	var violations []string
	for _, loc := range matches {
		arg := unquoteSQLConstantExpr(cleaned[loc[2]:loc[3]])
		reason, forbidden := isForbiddenToRegclassArg(arg)
		if !forbidden {
			continue
		}
		line := baseLine + strings.Count(cleaned[:loc[0]], "\n")
		snippet := collapseWhitespace(cleaned[loc[0]:loc[1]], 120)
		violations = append(violations, fmt.Sprintf("%s:%d: %s: %s", relPath, line, reason, snippet))
	}
	return violations
}

func scanToRegclassMigrations(t *testing.T, repoRoot, migrationsDir string, cutoff int) (int, []string) {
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
		violations = append(violations, unqualifiedToRegclassViolations(filepath.ToSlash(rel), 1, string(raw))...)
	}
	return len(files), violations
}

func scanToRegclassInGoLiterals(literals []goStringLiteral) (map[string]int, []string) {
	counts := make(map[string]int)
	var sites []string
	for _, lit := range literals {
		found := unqualifiedToRegclassViolations(lit.file, lit.line, lit.value)
		if len(found) == 0 {
			continue
		}
		counts[lit.file] += len(found)
		sites = append(sites, found...)
	}
	return counts, sites
}

// TestNoNewUnqualifiedToRegclass enforces zero tolerance on migrations >= 525
// and exact-count burn-down per-file allowlists on schema/data-plane/postgres/
// and production Go code under go/ (#12922).
func TestNoNewUnqualifiedToRegclass(t *testing.T) {
	t.Parallel()
	repoRoot := repoRootFromTest(t)

	// 1. Migrations >= 525 (zero tolerance).
	migrationsDir := filepath.Join(repoRoot, "go", "internal", "storage", "postgres", "migrations")
	totalMigrations, migViolations := scanToRegclassMigrations(t, repoRoot, migrationsDir, toRegclassMigrationCutoff)
	if totalMigrations < minMigrationsSQLFiles {
		t.Fatalf("examined %d migration SQL files, want at least %d", totalMigrations, minMigrationsSQLFiles)
	}
	if len(migViolations) > 0 {
		t.Fatalf("forbidden to_regclass('...') calls in migrations >= %d (#12922):\n%s",
			toRegclassMigrationCutoff, strings.Join(migViolations, "\n"))
	}

	// 2. schema/data-plane/postgres/ baseline files (exact-count ratchet).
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
		if found := unqualifiedToRegclassViolations(relSlash, 1, string(raw)); len(found) > 0 {
			schemaCounts[relSlash] = len(found)
			schemaSites = append(schemaSites, found...)
		}
	}
	if ratchetViolations := evaluateAllowlistRatchet(schemaCounts, schemaToRegclassAllowlist); len(ratchetViolations) > 0 {
		t.Fatalf("schema/data-plane/postgres to_regclass ratchet failed (#12922):\n%s\n\nmatched sites:\n%s",
			strings.Join(ratchetViolations, "\n"), strings.Join(schemaSites, "\n"))
	}

	// 3. Production Go string literals under go/ (exact-count ratchet).
	literals := repoGoStringLiterals(t, repoRoot)
	if len(literals) < minGoStringLiterals {
		t.Fatalf("examined %d Go string literals, want at least %d", len(literals), minGoStringLiterals)
	}
	goCounts, goSites := scanToRegclassInGoLiterals(literals)
	t.Logf("to_regclass guardrail examined %d migrations, %d schema files, and %d Go string literals",
		totalMigrations, len(schemaFiles), len(literals))
	if ratchetViolations := evaluateAllowlistRatchet(goCounts, goToRegclassAllowlist); len(ratchetViolations) > 0 {
		t.Fatalf("production Go to_regclass ratchet failed (#12922):\n%s\n\nall matched sites:\n%s",
			strings.Join(ratchetViolations, "\n"), strings.Join(goSites, "\n"))
	}
}

// TestUnqualifiedToRegclassDetector proves RED-on-violation and GREEN-on-clean
// across bare names, hardcoded public. names, E'...' / $$...$$ / || literals,
// quoted function names, varchar(N)/name casts, current_schema() qualifications,
// format('%I.%I', ...), non-public dedicated schemas, and SQL comments.
func TestUnqualifiedToRegclassDetector(t *testing.T) {
	t.Parallel()
	badCases := []struct {
		name string
		sql  string
		want int
	}{
		{"bare_table", `SELECT to_regclass('fact_records') IS NOT NULL;`, 1},
		{"pg_catalog_bare", `SELECT pg_catalog.to_regclass('fact_records');`, 1},
		{"quoted_func_name", `SELECT "to_regclass"('fact_records');`, 1},
		{"multiline_and_cast", "SELECT TO_REGCLASS(\n  'fact_records'::text\n);", 1},
		{"varchar_length_cast", `SELECT to_regclass('fact_records'::varchar(64));`, 1},
		{"name_cast", `SELECT to_regclass('fact_records'::name);`, 1},
		{"escape_string_literal", `SELECT to_regclass(E'fact_records');`, 1},
		{"dollar_quoted_literal", `SELECT to_regclass($$fact_records$$);`, 1},
		{"concatenated_public_literals", `SELECT to_regclass('pub' || 'lic.fact_records');`, 1},
		{"hardcoded_public", `SELECT to_regclass('public.fact_records');`, 1},
		{"quoted_hardcoded_public", `SELECT to_regclass('"public"."fact_records"');`, 1},
		{"two_calls_in_one_query", `SELECT to_regclass('a') IS NOT NULL AND to_regclass('b') IS NOT NULL;`, 2},
	}
	for _, tc := range badCases {
		v := unqualifiedToRegclassViolations("525_test.sql", 1, tc.sql)
		if len(v) != tc.want {
			t.Errorf("bad case %s: got %d violations (%v), want %d", tc.name, len(v), v, tc.want)
		}
	}

	cleanCases := []struct {
		name string
		sql  string
	}{
		{"current_schema_concat", `SELECT to_regclass(current_schema() || '.fact_records');`},
		{"quote_ident_current_schema", `SELECT to_regclass(quote_ident(current_schema()) || '.fact_records');`},
		{"format_schema_and_table", `SELECT to_regclass(format('%I.%I', current_schema(), 'fact_records'));`},
		{"format_schema_prefix", `SELECT to_regclass(format('%I.fact_records', current_schema()));`},
		{"dedicated_non_public_schema", `SELECT to_regclass('eshu_security.role_policy_state') IS NOT NULL;`},
		{"bound_parameter", `SELECT to_regclass($1) IS NOT NULL;`},
		{"column_expression", `SELECT 1 FROM pg_trigger WHERE tgrelid = to_regclass(want.table_name);`},
		{"sql_comments", "-- to_regclass('fact_records')\n/* to_regclass('public.fact_records') */\nSELECT 1;"},
	}
	for _, tc := range cleanCases {
		if v := unqualifiedToRegclassViolations("525_clean.sql", 1, tc.sql); len(v) != 0 {
			t.Errorf("clean case %s: unexpected violations = %v", tc.name, v)
		}
	}
}

// TestUnqualifiedToRegclassMigrationCutoff proves shipped migrations < 525 are
// exempt while migrations >= 525 are enforced.
func TestUnqualifiedToRegclassMigrationCutoff(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	migDir := filepath.Join(root, "migrations")
	if err := os.MkdirAll(migDir, 0o755); err != nil {
		t.Fatalf("mkdir migrations: %v", err)
	}
	files := map[string]string{
		"524_legacy.sql": `SELECT to_regclass('fact_records');`,
		"525_bad.sql":    `SELECT to_regclass('fact_records');`,
		"525b_clean.sql": `SELECT to_regclass(format('%I.%I', current_schema(), 'fact_records'));`,
		"526_public.sql": `SELECT to_regclass('public.fact_records');`,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(migDir, name), []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	total, violations := scanToRegclassMigrations(t, root, migDir, toRegclassMigrationCutoff)
	if total != 4 {
		t.Fatalf("total files = %d, want 4", total)
	}
	if len(violations) != 2 {
		t.Fatalf("violations = %v, want 2 (525_bad.sql and 526_public.sql)", violations)
	}
	if !strings.HasPrefix(violations[0], "migrations/525_bad.sql:") || !strings.HasPrefix(violations[1], "migrations/526_public.sql:") {
		t.Fatalf("unexpected violation sites: %v", violations)
	}
}

// TestUnqualifiedToRegclassGoFolding proves const, immutable var, and local
// string folded Go literals carrying unqualified to_regclass('...') are caught
// while Go comments and _test.go files stay ignored.
func TestUnqualifiedToRegclassGoFolding(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	pkgDir := filepath.Join(root, "go", "internal", "sample")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatalf("mkdir sample: %v", err)
	}
	prodSrc := `package sample

// to_regclass('fact_records') in Go comment must not match.
const probePrefix = "SELECT to_regclass("
var varPrefix = "SELECT pg_catalog.to_regclass("

func query() string {
	return probePrefix + "'fact_records') IS NOT NULL"
}

func queryVar() string {
	return varPrefix + "'public.fact_records')"
}
`
	testSrc := `package sample

const ignoredInTests = "SELECT to_regclass('fact_records')"
`
	if err := os.WriteFile(filepath.Join(pkgDir, "sample.go"), []byte(prodSrc), 0o600); err != nil {
		t.Fatalf("write sample.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "sample_test.go"), []byte(testSrc), 0o600); err != nil {
		t.Fatalf("write sample_test.go: %v", err)
	}

	literals := collectGoStringLiterals(t, root, filepath.Join(root, "go"))
	counts, sites := scanToRegclassInGoLiterals(literals)
	wantFile := "go/internal/sample/sample.go"
	if len(counts) != 1 || counts[wantFile] != 2 {
		t.Fatalf("folded scan counts = %v (sites=%v), want map[%s:2]", counts, sites, wantFile)
	}
	if violations := evaluateAllowlistRatchet(counts, map[string]int{}); len(violations) != 1 {
		t.Fatalf("empty allowlist violations = %v, want 1", violations)
	}
}
