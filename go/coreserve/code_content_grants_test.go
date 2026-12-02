// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/coreserve"
)

// wantCodeContentColumns is the exact least-privilege column set per table:
// the §1 union of the content-reader census (7 of 8 families share the
// wide content_entities shape), sorted per the Grant contract, plus the
// EXECUTE row on eshu_require_content_substring_indexes_ready, which takes
// no argument types.
var wantCodeContentColumns = map[string][]string{
	"content_entities":                        {"end_line", "entity_id", "entity_name", "entity_type", "indexed_at", "language", "metadata", "relative_path", "repo_id", "source_cache", "start_line"},
	"content_files":                           {"artifact_type", "commit_sha", "content", "content_hash", "content_lower", "indexed_at", "language", "line_count", "relative_path", "repo_id"},
	"content_file_secret_lines":               {"finding_kind", "language", "line_number", "line_text", "relative_path", "repo_id", "suppressed"},
	"content_file_secret_lines_state":         {"singleton", "state"},
	"code_function_fingerprint":               {"entity_id", "fp_exact", "fp_renamed", "repo_id", "token_count"},
	"fact_records":                            {"fact_kind", "generation_id", "is_tombstone", "payload", "schema_version", "scope_id"},
	"ingestion_scopes":                        {"active_generation_id", "payload", "scope_id", "scope_kind", "source_key"},
	"scope_generations":                       {"generation_id", "is_delta", "status"},
	"code_reachability_rows":                  {"confidence", "depth", "entity_id", "evidence", "generation_id", "min_resolution_method", "observed_at", "repository_id", "root_entity_id", "root_kinds", "scope_id", "state", "updated_at"},
	"code_root_verdicts":                      {"entity_id", "generation_id", "repository_id", "root_kind", "scope_id", "verdict"},
	"code_reachability_repository_watermarks": {"generation_id", "repository_id", "scope_id", "truncated", "verdict_schema_epoch"},
	"shared_projection_intents":               {"acceptance_unit_id", "generation_id", "is_refresh_intent", "payload", "projection_domain", "scope_id", "source_run_id"},
	"shared_projection_acceptance":            {"acceptance_unit_id", "generation_id", "scope_id", "source_run_id"},
	"fact_work_items":                         {"domain", "generation_id", "scope_id", "stage", "status"},
}

// TestCodeContentReadGrantsShape pins the content-reader role's manifest:
// one schema USAGE row, one SELECT row per census table with exactly the
// columns the read SQL names, and one EXECUTE row on the substring-index
// readiness function. The exact content match (not only the row count)
// keeps a widened manifest from slipping past a count-only check. The
// sensitive columns stay pinned on purpose: line_text (read only by the
// secrets leg) and source_cache (projected by every other family).
func TestCodeContentReadGrantsShape(t *testing.T) {
	t.Parallel()
	grants := coreserve.CodeContentReadGrants()
	if len(grants) != 16 {
		t.Fatalf("reader rows = %d; want 16 (1 schema + 14 tables + 1 function)", len(grants))
	}
	tables := map[string][]string{}
	var sawFunction bool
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
			if g.Kind != coreserve.AdminMutationObjectFunction || g.Schema != "public" ||
				g.Table != "eshu_require_content_substring_indexes_ready" {
				t.Errorf("EXECUTE row = %+v; want the substring-index readiness function", g)
			}
			if len(g.Columns) != 0 {
				t.Errorf("EXECUTE row = %+v; the function takes no arguments", g)
			}
			sawFunction = true
		default:
			t.Errorf("reader row %+v holds %s; want SELECT, USAGE, or EXECUTE only", g, g.Privilege)
		}
		if _, err := g.Statement("eshu_fixture_role"); err != nil {
			t.Errorf("Statement(%+v) = %v; want a GRANT", g, err)
		}
	}
	if !sawFunction {
		t.Error("manifest names no EXECUTE row; want the readiness-function grant")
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
