// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reachabilitystore

import (
	"strings"
	"testing"
)

func TestCodeReachabilitySchemaSQLHasVerdictTable(t *testing.T) {
	sqlStr := CodeReachabilitySchemaSQL()
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS code_root_verdicts",
		"PRIMARY KEY (scope_id, generation_id, repository_id, entity_id, root_kind)",
		"code_root_verdicts_repo_entity_verdict_idx",
		// #5376 P1 upgrade-backfill (Option C): the epoch column and its
		// idempotent ADD COLUMN IF NOT EXISTS.
		"ADD COLUMN IF NOT EXISTS verdict_schema_epoch INTEGER NOT NULL DEFAULT 0",
	} {
		if !strings.Contains(sqlStr, want) {
			t.Fatalf("CodeReachabilitySchemaSQL() missing %q:\n%s", want, sqlStr)
		}
	}
}

func TestCodeReachabilityRootsQueryLoadsClassContext(t *testing.T) {
	for _, want := range []string{
		"metadata->>'class_context' AS class_context",
		"metadata->'dead_code_root_kinds' AS root_kinds",
		// #5494: the route-liveness join needs the root's own simple name to
		// build the "ClassName.action" handler key.
		"entity_name",
	} {
		if !strings.Contains(listCodeReachabilityRootsSQL, want) {
			t.Fatalf("roots query missing %q:\n%s", want, listCodeReachabilityRootsSQL)
		}
	}
	for _, want := range []string{
		"entity_type = 'Class'",
		"language = 'ruby'",
		"metadata->>'qualified_name' AS qualified_name",
		"metadata->'qualified_bases' AS qualified_bases",
	} {
		if !strings.Contains(listCodeReachabilityRubyClassesSQL, want) {
			t.Fatalf("ruby classes query missing %q:\n%s", want, listCodeReachabilityRubyClassesSQL)
		}
	}
}

// TestCodeReachabilityRailsRouteFactsQueryReusesFrameworkRoutesIndex proves the
// #5494 route-fact loader's WHERE clause repeats the EXACT predicate of the
// committed fact_records_framework_routes_repo_path_idx partial index (see
// schema_fact_records.go) plus one residual "rails" narrowing filter, so the
// planner can use that index instead of a sequential scan of fact_records.
func TestCodeReachabilityRailsRouteFactsQueryReusesFrameworkRoutesIndex(t *testing.T) {
	for _, want := range []string{
		"fact_records AS file",
		"file.fact_kind = 'file'",
		"file.payload->>'repo_id' = $1",
		"file.payload->'parsed_file_data'->'framework_semantics' IS NOT NULL",
		"jsonb_array_length(",
		"framework_semantics'->'frameworks', '[]'::jsonb)",
		"framework_semantics'->'rails' IS NOT NULL",
		"route_entries",
		"has_unmodeled_routes",
	} {
		if !strings.Contains(listCodeReachabilityRailsRouteFactsSQL, want) {
			t.Fatalf("rails route facts query missing %q:\n%s", want, listCodeReachabilityRailsRouteFactsSQL)
		}
	}
}

func TestCodeReachabilityVerdictSchemaEpochBumpedForRouteLiveness(t *testing.T) {
	// #5494 changed verdict semantics (a new route-based downgrade path) on
	// top of #5500's epoch 2 (lexical-scope-aware candidate restriction), so
	// the epoch must be strictly greater than 2 to force a one-time
	// re-projection of every already-indexed repo under the #5494 logic too.
	if CodeReachabilityVerdictSchemaEpoch < 3 {
		t.Fatalf("CodeReachabilityVerdictSchemaEpoch = %d, want >= 3 (#5500 epoch 2 + #5494 route-liveness bump)", CodeReachabilityVerdictSchemaEpoch)
	}
}

func TestCodeReachabilityVerdictSchemaEpochBumpedForTruncationSemantics(t *testing.T) {
	// #7547 changed which snapshots the reducer stamps truncated (zero roots and
	// depth cutoffs with unseen targets). A watermark stamped at epoch 3 holds
	// the old truncated=false, so the epoch must be at least 4 to re-project
	// every already-indexed repo once and re-stamp it.
	if CodeReachabilityVerdictSchemaEpoch < 4 {
		t.Fatalf("CodeReachabilityVerdictSchemaEpoch = %d, want >= 4 (#7547 truncation-semantics bump)", CodeReachabilityVerdictSchemaEpoch)
	}
}

func TestCodeReachabilityPendingInputsWatchAllTraversedDomains(t *testing.T) {
	for _, want := range []string{
		"intent.projection_domain = 'code_calls'",
		"intent.projection_domain = 'inheritance_edges'",
		"code_reachability_repository_watermarks",
		"watermark.updated_at",
		"max(intent.completed_at) AS completed_at",
		// #5376 P1 upgrade-backfill: the epoch column + the predicate that
		// re-schedules a repo whose watermark predates the current verdict epoch.
		// #7547 joins the watermark once per run, so no aggregate is needed.
		"watermark.verdict_schema_epoch AS reach_verdict_epoch",
		"coalesce(reach_verdict_epoch, 0) < $2",
	} {
		if !strings.Contains(listPendingCodeReachabilityInputsSQL, want) {
			t.Fatalf("pending reachability query missing %q:\n%s", want, listPendingCodeReachabilityInputsSQL)
		}
	}
	// #7547 shape: ready runs are selected first via ReachabilityRunGateSQL
	// (admitting active full and delta runs), then one LATERAL max(completed_at)
	// per run (#12926: one per-domain arm each). The measured QA plan depends on
	// both, and on never grouping the per-intent join (the pre-#7547 112 MB
	// external sort). CompleteRunGateSQL stays unchanged (NOT generation.is_delta)
	// for eshu-api's single-generation legacy incoming drift contract.
	if !strings.HasPrefix(CompleteRunGateSQL, "NOT generation.is_delta\n      AND ") {
		t.Fatalf("CompleteRunGateSQL must preserve NOT generation.is_delta prefix:\n%s", CompleteRunGateSQL)
	}
	baseCompleteGate := strings.TrimPrefix(CompleteRunGateSQL, "NOT generation.is_delta\n      AND ")
	if !strings.HasPrefix(ReachabilityRunGateSQL, baseCompleteGate+"\n      AND ") {
		t.Fatalf("ReachabilityRunGateSQL must preserve the four CompleteRunGateSQL completeness predicates:\nCompleteRunGateSQL:\n%s\nReachabilityRunGateSQL:\n%s", CompleteRunGateSQL, ReachabilityRunGateSQL)
	}
	for _, want := range []string{
		"WITH ready AS MATERIALIZED (",
		"generation.is_delta",
		"ready.is_delta",
		"SELECT scope_id, repository_id, source_run_id, generation_id, completed_at, is_delta",
		"WHERE " + ReachabilityRunGateSQL,
		"CROSS JOIN LATERAL (",
		"ORDER BY completed_at ASC, repository_id ASC",
		"LIMIT $1",
	} {
		if !strings.Contains(listPendingCodeReachabilityInputsSQL, want) {
			t.Fatalf("pending reachability query missing %q:\n%s", want, listPendingCodeReachabilityInputsSQL)
		}
	}
	if strings.Contains(listPendingCodeReachabilityInputsSQL, "GROUP BY") {
		t.Fatalf("pending reachability query must not group the intent join (#7547):\n%s", listPendingCodeReachabilityInputsSQL)
	}
	// The watermark upsert must stamp the epoch column.
	for _, want := range []string{
		"verdict_schema_epoch",
		"verdict_schema_epoch = EXCLUDED.verdict_schema_epoch",
	} {
		if !strings.Contains(upsertCodeReachabilityRepositoryWatermarkSQL, want) {
			t.Fatalf("watermark upsert missing %q:\n%s", want, upsertCodeReachabilityRepositoryWatermarkSQL)
		}
	}
	if CodeReachabilityVerdictSchemaEpoch < 1 {
		t.Fatalf("CodeReachabilityVerdictSchemaEpoch = %d, want >= 1", CodeReachabilityVerdictSchemaEpoch)
	}
	if strings.Contains(upsertCodeReachabilityRepositoryWatermarkSQL, "GREATEST") {
		t.Fatalf("watermark upsert must record the committed snapshot timestamp, not hide stale rows:\n%s", upsertCodeReachabilityRepositoryWatermarkSQL)
	}
}

func TestReachabilityRunGateExcludesLegacyUnfencedNonIncrementalDeltas(t *testing.T) {
	for _, want := range []string{
		"generation.is_delta",
		"coalesce(generation.payload->>'delta_incremental', '') <> 'true'",
		"generation.delta_union_base_commit_sha",
		"generation.delta_baseline_commit_sha",
	} {
		if !strings.Contains(ReachabilityRunGateSQL, want) {
			t.Fatalf("ReachabilityRunGateSQL missing legacy unfenced delta exclusion %q:\n%s", want, ReachabilityRunGateSQL)
		}
	}
	if !strings.HasPrefix(CompleteRunGateSQL, "NOT generation.is_delta\n      AND ") {
		t.Fatalf("CompleteRunGateSQL must stay unchanged:\n%s", CompleteRunGateSQL)
	}
	for _, want := range []string{
		"WITH ready AS MATERIALIZED (",
		"CROSS JOIN LATERAL (",
		"AND (completed_at, repository_id) > ($3, $4)",
		"ORDER BY completed_at ASC, repository_id ASC",
		"LIMIT $1",
	} {
		if !strings.Contains(listPendingCodeReachabilityInputsAfterSQL, want) {
			t.Fatalf("continuation query missing %q:\n%s", want, listPendingCodeReachabilityInputsAfterSQL)
		}
	}
}
