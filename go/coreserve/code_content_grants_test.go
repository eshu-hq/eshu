// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/coreserve"
)

// wantCodeContentColumns is the exact least-privilege column set per table:
// the §1 union of the content-reader census (7 of 8 families share the
// wide content_entities shape), sorted per the Grant contract, plus the
// EXECUTE rows on eshu_require_content_substring_indexes_ready and the
// eshu_content_substring_indexes_valid helper it calls, which take no
// argument types. The state table row belongs to the granted readiness
// function, not to a reader family: migration 057 runs the function with
// the caller's privileges (LANGUAGE plpgsql, no SECURITY DEFINER), so the
// caller's SELECT on content_substring_index_state and EXECUTE on the
// helper are load-bearing for every readiness-gated read.
var wantCodeContentColumns = map[string][]string{
	"content_entities":                        {"end_line", "entity_id", "entity_name", "entity_type", "indexed_at", "language", "metadata", "relative_path", "repo_id", "source_cache", "start_line"},
	"content_files":                           {"artifact_type", "commit_sha", "content", "content_hash", "content_lower", "indexed_at", "language", "line_count", "relative_path", "repo_id"},
	"content_file_secret_lines":               {"finding_kind", "language", "line_number", "line_text", "relative_path", "repo_id", "suppressed"},
	"content_file_secret_lines_state":         {"singleton", "state"},
	"code_function_fingerprint":               {"entity_id", "fp_exact", "fp_renamed", "repo_id", "token_count"},
	"fact_records":                            {"domain_family", "fact_kind", "generation_id", "is_tombstone", "payload", "schema_version", "scope_id"},
	"ingestion_scopes":                        {"active_generation_id", "payload", "scope_id", "scope_kind", "source_key"},
	"scope_generations":                       {"generation_id", "is_delta", "status"},
	"code_reachability_rows":                  {"confidence", "depth", "entity_id", "evidence", "generation_id", "min_resolution_method", "observed_at", "repository_id", "root_entity_id", "root_kinds", "scope_id", "state", "updated_at"},
	"code_root_verdicts":                      {"entity_id", "generation_id", "repository_id", "root_kind", "scope_id", "verdict"},
	"code_reachability_repository_watermarks": {"generation_id", "repository_id", "scope_id", "truncated", "verdict_schema_epoch"},
	"shared_projection_intents":               {"acceptance_unit_id", "completed_at", "generation_id", "is_refresh_intent", "payload", "projection_domain", "repository_id", "scope_id", "source_run_id"},
	"shared_projection_acceptance":            {"acceptance_unit_id", "generation_id", "scope_id", "source_run_id"},
	"fact_work_items":                         {"domain", "generation_id", "scope_id", "stage", "status"},
	"content_substring_index_state":           {"singleton", "state"},
}

// TestCodeContentReadGrantsShape pins the content-reader role's manifest:
// one schema USAGE row, one SELECT row per census table with exactly the
// columns the read SQL names, and one EXECUTE row per readiness-chain
// function. The exact content match (not only the row count) keeps a
// widened manifest from slipping past a count-only check. The sensitive
// columns stay pinned on purpose: line_text (read only by the secrets
// leg) and source_cache (projected by every other family).
func TestCodeContentReadGrantsShape(t *testing.T) {
	t.Parallel()
	grants := coreserve.CodeContentReadGrants()
	if len(grants) != 18 {
		t.Fatalf("reader rows = %d; want 18 (1 schema + 15 tables + 2 functions)", len(grants))
	}
	tables := map[string][]string{}
	sawFunction := map[string]bool{}
	for _, g := range grants {
		switch g.Privilege {
		case coreserve.AdminMutationPrivilegeUsage:
			if g.Kind != coreserve.AdminMutationObjectSchema || g.Schema != "public" {
				t.Errorf("USAGE row = %+v; want schema public", g)
			}
			if len(g.Columns) != 0 || g.Table != "" {
				t.Errorf("USAGE row = %+v; want no table and no columns", g)
			}
		case coreserve.AdminMutationPrivilegeSelect:
			if g.Kind != coreserve.AdminMutationObjectTable || g.Schema != "public" {
				t.Errorf("SELECT row = %+v; want a public table row", g)
			}
			if !slices.IsSorted(g.Columns) {
				t.Errorf("reader columns on %s are not sorted: %v", g.Table, g.Columns)
			}
			for i, col := range g.Columns {
				if slices.Contains(g.Columns[:i], col) {
					t.Errorf("reader columns on %s duplicate %s", g.Table, col)
				}
			}
			tables[g.Table] = g.Columns
		case coreserve.AdminMutationPrivilegeExecute:
			if g.Kind != coreserve.AdminMutationObjectFunction || g.Schema != "public" {
				t.Errorf("EXECUTE row = %+v; want a public function row", g)
			}
			switch g.Table {
			case "eshu_require_content_substring_indexes_ready", "eshu_content_substring_indexes_valid":
				sawFunction[g.Table] = true
			default:
				t.Errorf("EXECUTE row = %+v; want a readiness-chain function", g)
			}
			if len(g.Columns) != 0 {
				t.Errorf("EXECUTE row = %+v; the function takes no arguments", g)
			}
		default:
			t.Errorf("reader row %+v holds %s; want SELECT, USAGE, or EXECUTE only", g, g.Privilege)
		}
		if _, err := g.Statement("eshu_fixture_role"); err != nil {
			t.Errorf("Statement(%+v) = %v; want a GRANT", g, err)
		}
	}
	for _, fn := range []string{"eshu_require_content_substring_indexes_ready", "eshu_content_substring_indexes_valid"} {
		if !sawFunction[fn] {
			t.Errorf("manifest names no EXECUTE row for %s; want the readiness-chain grant", fn)
		}
	}
	if len(tables) != len(wantCodeContentColumns) {
		t.Fatalf("reader SELECT tables = %v; want %v", tables, wantCodeContentColumns)
	}
	for table, want := range wantCodeContentColumns {
		if got := tables[table]; !slices.Equal(got, want) {
			t.Errorf("reader columns on %s = %v; want %v", table, got, want)
		}
	}
	for _, table := range []string{"content_file_references", "repository_refs"} {
		if _, ok := tables[table]; ok {
			t.Errorf("manifest grants %s; the census excludes it from v0.8.0", table)
		}
	}
	// The lower-trgm readiness function stays out of the manifest on
	// purpose: only the unscoped file walk executes it
	// (search/unscoped files.go readinessExtra, run by searcher.go for
	// shapes that set it), and no mounted code route reaches that walk.
	// The walk's only non-test entries are the contentread HTTP file
	// route and ContentReader.SearchFiles' own empty-repo fallthrough;
	// the mounted search routes read entities only. If a mount ever
	// routes to the file walk, this pin must gain the EXECUTE row.
	if sawFunction["eshu_require_content_lower_trgm_index_ready"] {
		t.Error("manifest grants eshu_require_content_lower_trgm_index_ready; the census excludes the unscoped file walk from v0.8.0")
	}
}

// TestCodeContentReadGrantsReturnsCopies proves the manifest getter hands
// out a fresh copy: mutating one result must not move the next, so a host
// that derives a narrower role cannot corrupt the shared manifest.
func TestCodeContentReadGrantsReturnsCopies(t *testing.T) {
	t.Parallel()
	first := coreserve.CodeContentReadGrants()
	first[1].Columns[0] = "mutated"
	again := coreserve.CodeContentReadGrants()
	for _, g := range again {
		if slices.Contains(g.Columns, "mutated") {
			t.Fatal("CodeContentReadGrants() shares backing arrays with the manifest")
		}
	}
}

// TestCodeContentReadGrantsMatchesFactRecordsSQL statically links the
// fact_records column set in CodeContentReadGrants directly to the
// production SQL literals in content_reader_framework_routes.go and
// content_reader_repository_catalog.go (including their domain_family
// partition-pruning predicates), so a SQL change that references a new
// fact_records column fails here instead of at runtime with SQLSTATE 42501.
func TestCodeContentReadGrantsMatchesFactRecordsSQL(t *testing.T) {
	t.Parallel()
	granted := map[string]bool{}
	for _, g := range coreserve.CodeContentReadGrants() {
		if g.Table == "fact_records" && g.Privilege == coreserve.AdminMutationPrivilegeSelect {
			for _, col := range g.Columns {
				granted[col] = true
			}
		}
	}
	if len(granted) == 0 {
		t.Fatal("CodeContentReadGrants() has no fact_records SELECT row")
	}

	knownFactRecordCols := []string{
		"collector_kind", "domain_family", "fact_id", "fact_kind",
		"fencing_token", "generation_id", "ingested_at", "is_tombstone",
		"observed_at", "payload", "schema_version", "scope_id",
		"source_confidence", "source_fact_key", "source_record_id",
		"source_system", "source_uri", "stable_fact_key",
	}

	sources := []struct {
		path      string
		aliasRe   *regexp.Regexp
		unaliased bool
	}{
		{
			path:      "../internal/query/content_reader_framework_routes.go",
			unaliased: true,
		},
		{
			path:    "../internal/query/content_reader_repository_catalog.go",
			aliasRe: regexp.MustCompile(`\bfacts\.([a-z_][a-z0-9_]*)`),
		},
	}

	sawDomainFamily := 0
	fset := token.NewFileSet()
	for _, src := range sources {
		file, err := parser.ParseFile(fset, src.path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", src.path, err)
		}
		var sqlBlocks []string
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			val, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}
			if strings.Contains(val, "FROM fact_records") {
				sqlBlocks = append(sqlBlocks, val)
			}
			return true
		})
		if len(sqlBlocks) == 0 {
			t.Fatalf("%s: expected at least one SQL literal querying FROM fact_records", src.path)
		}
		joined := strings.Join(sqlBlocks, "\n")
		referenced := map[string]bool{}
		if src.aliasRe != nil {
			for _, m := range src.aliasRe.FindAllStringSubmatch(joined, -1) {
				referenced[m[1]] = true
			}
		}
		if src.unaliased {
			for _, col := range knownFactRecordCols {
				if regexp.MustCompile(`\b` + col + `\b`).MatchString(joined) {
					referenced[col] = true
				}
			}
		}
		if len(referenced) == 0 {
			t.Fatalf("%s: parsed zero fact_records columns from SQL", src.path)
		}
		if referenced["domain_family"] {
			sawDomainFamily++
		}
		for col := range referenced {
			if !granted[col] {
				t.Errorf("%s SQL reads fact_records.%s but CodeContentReadGrants() does not grant it", src.path, col)
			}
		}
	}
	if sawDomainFamily != len(sources) {
		t.Fatalf("expected domain_family in all %d content_reader fact_records sources, saw %d", len(sources), sawDomainFamily)
	}
}
