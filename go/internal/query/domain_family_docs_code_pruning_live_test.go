// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12920 Wave 45B disposable PostgreSQL 18 proof that semantic-evidence (per-kind code and documentation), documentation source-only, and repository workload-name readers prune the LIST-partitioned fact_records to their exact domain_family leaves under custom and generic plans with bidirectional EXCEPT ALL parity
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts/semantic"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

var docsCodePruningPredicateRE = regexp.MustCompile(`\s+AND (?:[a-z_]+)\.domain_family = '[a-z_]+'`)

func stripDocsCodePruning(query string) string {
	return docsCodePruningPredicateRE.ReplaceAllString(query, "")
}

func exceptAllCount(t *testing.T, ctx context.Context, db *sql.DB, left, right string, args []any) int64 {
	t.Helper()
	wrap := func(q string) string {
		return "SELECT row_to_json(t)::text AS r FROM (" + strings.TrimSuffix(strings.TrimSpace(q), ";") + ") AS t"
	}
	var count int64
	sqlText := "SELECT count(*) FROM ((" + wrap(left) + ") EXCEPT ALL (" + wrap(right) + ")) AS s"
	if err := db.QueryRowContext(ctx, sqlText, args...).Scan(&count); err != nil {
		t.Fatalf("except-all parity query: %v", err)
	}
	return count
}

// TestPartitionPruningDocsCodeLive is the Wave 45B (#12920) live proof on
// the shared 8,000-row partitioned corpus (1,000 padded rows per leaf from
// seedPruningCorpus plus target rows): semantic evidence prunes 8 -> 1 per
// kind (code_hint to code, documentation_observation to documentation),
// the source-only count prunes 8 -> 1 (documentation), and the repository
// workload-name join prunes to its exact two leaves (code +
// reducer_derived). AFTER must read strictly fewer shared-hit blocks than
// BEFORE under both plan-cache modes, with bidirectional EXCEPT ALL = 0.
func TestPartitionPruningDocsCodeLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the Wave 45B partition pruning live proof")
	}
	db := postgresproof.OpenIsolatedSchema(t, dsn, "docs_code_pruning_proof", setupPruningPartitionedSchema)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	seedPruningCorpus(t, ctx, db)

	extra := []struct{ id, kind, family, payload string }{
		{"w45-hint", semantic.SemanticCodeHintFactKind, "code", `{"hint_text":"wave45"}`},
		{"w45-obs", semantic.SemanticDocumentationObservationFactKind, "documentation", `{"observation_text":"wave45"}`},
		{"w45-src", "documentation_source", "documentation", `{"source_id":"src:1"}`},
		{"w45-repo", "repository", "code", `{"name":"payments-api"}`},
		{"w45-wid", "reducer_workload_identity", "reducer_derived", `{"entity_keys":["workload:payments"]}`},
	}
	for _, r := range extra {
		if _, err := db.ExecContext(ctx, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, is_tombstone, payload) VALUES ($1, 'scope:1', 'gen:1', $2, $3, FALSE, $4::jsonb)`, r.id, r.kind, r.family, r.payload); err != nil {
			t.Fatalf("seed target fact %s: %v", r.id, err)
		}
	}
	if _, err := db.ExecContext(ctx, `ANALYZE fact_records`); err != nil {
		t.Fatalf("analyze fact_records: %v", err)
	}

	hintSQL, hintArgs := buildSemanticEvidenceSQL(semanticEvidenceFilter{
		FactKind: semantic.SemanticCodeHintFactKind, Limit: 10,
	})
	obsSQL, obsArgs := buildSemanticEvidenceSQL(semanticEvidenceFilter{
		FactKind: semantic.SemanticDocumentationObservationFactKind, Limit: 10,
	})
	sourceOnlySQL, sourceOnlyArgs := buildDocumentationSourceOnlySQL(documentationFindingFilter{ScopeID: "scope:1"})

	type liveCase struct {
		pruningCase
		wantLeaves []string
	}
	cases := []liveCase{
		{
			pruningCase: pruningCase{
				name:         "semantic_code_hint",
				query:        hintSQL,
				args:         hintArgs,
				prepareTypes: "integer, integer",
				executeArgs:  "11, 0",
			},
			wantLeaves: []string{"fact_records_code"},
		},
		{
			pruningCase: pruningCase{
				name:         "semantic_documentation_observation",
				query:        obsSQL,
				args:         obsArgs,
				prepareTypes: "integer, integer",
				executeArgs:  "11, 0",
			},
			wantLeaves: []string{"fact_records_documentation"},
		},
		{
			pruningCase: pruningCase{
				name:         "documentation_source_only",
				query:        sourceOnlySQL,
				args:         sourceOnlyArgs,
				prepareTypes: "text",
				executeArgs:  "'scope:1'",
			},
			wantLeaves: []string{"fact_records_documentation"},
		},
		{
			pruningCase: pruningCase{
				name:         "repository_workload_names",
				query:        repositoryWorkloadNamesSQL,
				args:         []any{"scope:1"},
				prepareTypes: "text",
				executeArgs:  "'scope:1'",
			},
			wantLeaves: []string{"fact_records_code", "fact_records_reducer_derived"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			beforeQuery := stripDocsCodePruning(tc.query)
			if beforeQuery == tc.query {
				t.Fatalf("%s: shipped query carries no strippable domain_family predicate", tc.name)
			}
			afterRows := queryRowJSONTexts(t, ctx, db, tc.query, tc.args)
			if len(afterRows) == 0 {
				t.Fatalf("%s: AFTER returned no rows; positive parity case is vacuous", tc.name)
			}
			if got := exceptAllCount(t, ctx, db, beforeQuery, tc.query, tc.args); got != 0 {
				t.Fatalf("%s: BEFORE EXCEPT ALL AFTER = %d, want 0", tc.name, got)
			}
			if got := exceptAllCount(t, ctx, db, tc.query, beforeQuery, tc.args); got != 0 {
				t.Fatalf("%s: AFTER EXCEPT ALL BEFORE = %d, want 0", tc.name, got)
			}
			for _, generic := range []bool{false, true} {
				mode := "force_custom_plan"
				if generic {
					mode = "force_generic_plan"
				}
				before := explainJSONPlan(t, ctx, db, tc.prepareTypes, tc.executeArgs, beforeQuery, tc.args, generic)
				after := explainJSONPlan(t, ctx, db, tc.prepareTypes, tc.executeArgs, tc.query, tc.args, generic)
				t.Logf("%s %s BEFORE leaves=%d %v root_shared_hit=%d planning_ms=%.3f execution_ms=%.3f AFTER leaves=%d %v root_shared_hit=%d planning_ms=%.3f execution_ms=%.3f rows=%d",
					tc.name, mode, len(before.Leaves), before.Leaves, before.RootSharedHit, before.PlanningMS, before.ExecutionMS,
					len(after.Leaves), after.Leaves, after.RootSharedHit, after.PlanningMS, after.ExecutionMS, len(afterRows))
				if !slices.Equal(after.Leaves, tc.wantLeaves) {
					t.Errorf("%s %s AFTER executed leaves = %v, want %v", tc.name, mode, after.Leaves, tc.wantLeaves)
				}
				if len(before.Leaves) <= len(after.Leaves) {
					t.Errorf("%s %s BEFORE executed leaves = %v, want strictly more than AFTER %v", tc.name, mode, before.Leaves, after.Leaves)
				}
				if after.RootSharedHit >= before.RootSharedHit {
					t.Errorf("%s %s AFTER root_shared_hit = %d, want strictly less than BEFORE %d", tc.name, mode, after.RootSharedHit, before.RootSharedHit)
				}
			}
		})
	}
}
