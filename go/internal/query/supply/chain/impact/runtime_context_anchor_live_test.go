// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12445 disposable PostgreSQL proof that the index-anchored runtime-context UNION (closure arm, ci seek arm, exception arm over fact_records_runtime_context_exception_idx) returns the exact row multiset of a closure-free full scan over a cross-product corpus of payload repository_id/repo_id/scope_id/related_scope_ids shapes and envelope forms, under every grant mode, and that EXPLAIN plans the two outside-closure arms on their partial indexes
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const (
	anchorCandidate    = "repository:r_12445_c1"
	anchorTabCandidate = "repository:r_12445_c2\t"
	anchorRawCandidate = "github.com/org/r12445raw"
	anchorOther        = "repository:r_12445_other"
	anchorNonRepoScope = "ci-provider:r12445"
)

// runtimeAnchorEnvelopes are the envelope scope forms the corpus spreads
// facts across: in-closure, git-wrapped, space-padded, tab-padded, raw,
// non-repository, and the blank git suffix.
var runtimeAnchorEnvelopes = []string{
	anchorCandidate,
	"git-repository-scope:" + anchorCandidate,
	"git-repository-scope: " + anchorCandidate + " ",
	" " + anchorCandidate,
	anchorTabCandidate,
	"git-repository-scope:" + anchorTabCandidate,
	anchorOther,
	anchorNonRepoScope,
	anchorRawCandidate,
	"git-repository-scope:",
}

// runtimeAnchorFieldVariants lists the JSON shapes each decoder field takes;
// nil means the key is absent.
var runtimeAnchorFieldVariants = map[string][]any{
	"repository_id": {
		nil, json.RawMessage("null"), 5,
		[]string{anchorCandidate},
		map[string]any{"a": 1},
		"", "   ", " " + anchorCandidate + " ", anchorCandidate, anchorTabCandidate, anchorOther, anchorRawCandidate,
	},
	"repo_id": {nil, anchorCandidate, " " + anchorCandidate, 7, "", anchorOther},
	"scope_id": {
		nil, anchorCandidate, " git-repository-scope:" + anchorCandidate + " ", anchorNonRepoScope,
		3, "", "git-repository-scope:  ", anchorTabCandidate,
	},
	"related_scope_ids": {
		nil,
		[]string{"x", " " + anchorCandidate},
		"git-repository-scope:" + anchorCandidate,
		[]string{"git-repository-scope:  "},
		9, json.RawMessage("null"),
		[]string{anchorTabCandidate},
	},
}

func runtimeAnchorPayloads() []map[string]any {
	keys := []string{"repository_id", "repo_id", "scope_id", "related_scope_ids"}
	build := func(pick map[string]int) map[string]any {
		payload := map[string]any{"outcome": "exact", "environment": "env-12445", "workload_id": "workload:12445"}
		for key, index := range pick {
			if value := runtimeAnchorFieldVariants[key][index]; value != nil {
				payload[key] = value
			}
		}
		return payload
	}
	var out []map[string]any
	out = append(out, build(nil))
	for _, key := range keys {
		for index := range runtimeAnchorFieldVariants[key] {
			out = append(out, build(map[string]int{key: index}))
		}
	}
	seed := 12445
	for i := 0; i < 60; i++ {
		pick := map[string]int{}
		for _, key := range keys {
			seed = (seed*1103515245 + 12345) & 0x7fffffff
			pick[key] = (seed >> 16) % len(runtimeAnchorFieldVariants[key])
		}
		out = append(out, build(pick))
	}
	return out
}

func seedRuntimeAnchorScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID, generationID string) {
	t.Helper()
	for _, stmt := range []string{
		`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
		   partition_key, observed_at, ingested_at, status, payload)
		 SELECT $1, 'synthetic', 'synthetic', $1, 'synthetic', $1, NOW(), NOW(), 'active', '{}'::jsonb
		 WHERE $2::text IS NOT NULL
		 ON CONFLICT (scope_id) DO NOTHING`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
		 VALUES ($2, $1, 'synthetic', NOW(), NOW(), 'active', NOW(), '{}'::jsonb)`,
		`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`,
	} {
		if _, err := db.ExecContext(ctx, stmt, scopeID, generationID); err != nil {
			t.Fatalf("seed scope %q: %v", scopeID, err)
		}
	}
}

func insertRuntimeAnchorFact(t *testing.T, ctx context.Context, db *sql.DB, factID, scopeID, generationID, kind string, tombstone bool, payload map[string]any) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal %s: %v", factID, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
	   source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
	 VALUES ($1, $2, $3, $4, $1, 'synthetic', $1, NOW(), NOW(), $5, $6::jsonb, fact_domain_family($4))`,
		factID, scopeID, generationID, kind, tombstone, string(raw)); err != nil {
		t.Fatalf("insert %s: %v", factID, err)
	}
}

// seedRuntimeAnchorCorpus writes every (kind, envelope, payload) combination
// into active generations, a tombstoned and a superseded-generation copy of a
// slice of them, and envelope-pinned filler rows across many repository
// scopes so the planner sees a corpus where the exception index is sparse.
func seedRuntimeAnchorCorpus(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	payloads := runtimeAnchorPayloads()
	for e, envelope := range runtimeAnchorEnvelopes {
		generation := fmt.Sprintf("gen:12445:%d", e)
		seedRuntimeAnchorScope(t, ctx, db, envelope, generation)
		stale := generation + ":stale"
		if _, err := db.ExecContext(ctx, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
		  VALUES ($1, $2, 'synthetic', NOW(), NOW(), 'superseded', '{}'::jsonb)`, stale, envelope); err != nil {
			t.Fatalf("seed stale generation: %v", err)
		}
		for k, kind := range RuntimeContextFactKinds {
			for p, payload := range payloads {
				id := fmt.Sprintf("fact:12445:%d:%d:%d", e, k, p)
				insertRuntimeAnchorFact(t, ctx, db, id, envelope, generation, kind, false, payload)
				if p%7 == 0 {
					insertRuntimeAnchorFact(t, ctx, db, id+":tomb", envelope, generation, kind, true, payload)
					insertRuntimeAnchorFact(t, ctx, db, id+":stale", envelope, stale, kind, false, payload)
				}
			}
		}
	}
	if _, err := db.ExecContext(ctx, `
WITH s AS (SELECT 'repository:r_12445_fill_' || i AS scope_id, 'gen:12445:fill:' || i AS generation_id FROM generate_series(1, 2000) AS i)
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload)
SELECT scope_id, 'synthetic', 'synthetic', scope_id, 'synthetic', scope_id, NOW(), NOW(), 'active', '{}'::jsonb FROM s;
WITH s AS (SELECT 'repository:r_12445_fill_' || i AS scope_id, 'gen:12445:fill:' || i AS generation_id FROM generate_series(1, 2000) AS i)
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
SELECT generation_id, scope_id, 'synthetic', NOW(), NOW(), 'active', NOW(), '{}'::jsonb FROM s;
UPDATE ingestion_scopes SET active_generation_id = 'gen:12445:fill:' || SUBSTRING(scope_id FROM 25)
WHERE scope_id LIKE 'repository:r\_12445\_fill\_%';
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'fact:12445:fill:' || i || ':' || k.kind,
       'repository:r_12445_fill_' || (i % 2000 + 1), 'gen:12445:fill:' || (i % 2000 + 1), k.kind,
       'fill:' || i || ':' || k.kind, 'synthetic', 'fill:' || i, NOW(), NOW(), FALSE,
       jsonb_build_object('repository_id', 'repository:r_12445_fill_' || (i % 2000 + 1),
                          'workload_id', 'workload:fill:' || i, 'outcome', 'exact', 'environment', 'prod'), fact_domain_family(k.kind)
FROM generate_series(1, 8000) AS i
CROSS JOIN (VALUES ('reducer_workload_identity'), ('reducer_platform_materialization')) AS k(kind);
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'fact:12445:fillci:' || i, 'repository:r_12445_fill_' || (i % 2000 + 1), 'gen:12445:fill:' || (i % 2000 + 1),
       'reducer_ci_cd_run_correlation', 'fillci:' || i, 'synthetic', 'fillci:' || i, NOW(), NOW(), FALSE,
       jsonb_build_object('repository_id', 'repository:r_12445_ci_' || i, 'outcome', 'exact', 'environment', 'prod'), fact_domain_family('reducer_ci_cd_run_correlation')
FROM generate_series(1, 3000) AS i;
ANALYZE fact_records; ANALYZE ingestion_scopes; ANALYZE scope_generations;`); err != nil {
		t.Fatalf("seed filler: %v", err)
	}
}

// runtimeAnchorReferenceQuery derives the closure-free full scan from the
// shipped closure arm: the same decoder, kind list, active-generation joins,
// grant and membership predicates with only the $4 closure prefilter
// removed. It is the row-set definition every arm split must equal.
func runtimeAnchorReferenceQuery(t *testing.T) string {
	t.Helper()
	closure := strings.SplitN(SelectRuntimeContextQuery, "\nUNION ALL\n", 2)[0]
	const prefilter = "\n  AND (scope.scope_id = ANY($4::text[]))"
	if strings.Count(closure, prefilter) != 1 {
		t.Fatalf("closure arm prefilter %q not found exactly once", prefilter)
	}
	return strings.Replace(closure, prefilter, "", 1)
}

func runtimeAnchorRows(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) []string {
	t.Helper()
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("runtime context query: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var kind, scopeID, payload, repositoryID string
		if err := rows.Scan(&kind, &scopeID, &payload, &repositoryID); err != nil {
			t.Fatalf("scan: %v", err)
		}
		out = append(out, strings.Join([]string{kind, scopeID, payload, repositoryID}, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	sort.Strings(out)
	return out
}

// TestSupplyChainImpactRuntimeContextAnchoredUnionParityLive proves the
// #12445 runtime-context arm split is exact: for every candidate and grant
// mode the production query returns the reference full-scan multiset (no
// lost rows, no duplicate across UNION ALL arms), and EXPLAIN anchors the two
// outside-closure arms on their partial indexes.
func TestSupplyChainImpactRuntimeContextAnchoredUnionParityLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #12445 runtime-context parity proof")
	}
	database := postgresproof.OpenIsolatedSchema(t, dsn, "impact_runtime_anchor", func(ctx context.Context, db *sql.DB) error {
		return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db})
	})
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	seedRuntimeAnchorCorpus(t, ctx, database)
	reference := runtimeAnchorReferenceQuery(t)

	cases := []struct {
		name                 string
		candidates           []string
		allowedRepos, scopes []string
	}{
		{"all candidates unscoped", []string{anchorCandidate, anchorTabCandidate, anchorRawCandidate, anchorOther}, nil, nil},
		{"single candidate", []string{anchorCandidate}, nil, nil},
		{"tab candidate only", []string{anchorTabCandidate}, nil, nil},
		{"padded candidate", []string{" " + anchorCandidate + " "}, nil, nil},
		{"repository grant", []string{anchorCandidate, anchorRawCandidate}, []string{anchorCandidate}, nil},
		{"scope grant outside closure", []string{anchorCandidate, anchorTabCandidate}, nil, []string{anchorNonRepoScope, anchorOther}},
		{"grant both", []string{anchorCandidate, anchorOther}, []string{anchorOther}, []string{anchorNonRepoScope}},
		{"fill candidates", []string{"repository:r_12445_fill_7", "repository:r_12445_ci_9", anchorCandidate}, nil, nil},
	}
	total := 0
	for _, tc := range cases {
		want := runtimeAnchorRows(t, ctx, database, reference,
			array.Of(tc.candidates), array.Of(tc.allowedRepos), array.Of(tc.scopes))
		got := runtimeAnchorRows(t, ctx, database, SelectRuntimeContextQuery,
			array.Of(tc.candidates), array.Of(tc.allowedRepos), array.Of(tc.scopes),
			array.Of(supplyChainRuntimeContextClosureScopes(tc.candidates)))
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("%s: production rows (%d) != reference rows (%d)\n got: %q\nwant: %q", tc.name, len(got), len(want), got, want)
		}
		total += len(want)
		t.Logf("%s: %d rows match the reference", tc.name, len(want))
	}
	if total == 0 {
		t.Fatal("corpus produced no matching rows; the parity proof is vacuous")
	}

	var exceptionRows, runtimeRows int
	if err := database.QueryRowContext(ctx, `SELECT
	    COUNT(*) FILTER (WHERE `+supplyChainRuntimeContextExceptionPredicate("")+`), COUNT(*)
	  FROM fact_records WHERE `+strings.ReplaceAll(supplyChainRuntimeContextKindList(), "fact.", "")+` AND is_tombstone = FALSE`,
	).Scan(&exceptionRows, &runtimeRows); err != nil {
		t.Fatalf("count exception rows: %v", err)
	}
	t.Logf("exception index rows = %d of %d live runtime-context rows", exceptionRows, runtimeRows)

	candidates := []string{anchorCandidate, "repository:r_12445_fill_7", "repository:r_12445_ci_9"}
	var refRaw []byte
	if err := database.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+reference,
		array.Of(candidates), array.Of([]string(nil)), array.Of([]string(nil))).Scan(&refRaw); err != nil {
		t.Fatalf("EXPLAIN reference runtime context: %v", err)
	}
	var raw []byte
	if err := database.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+SelectRuntimeContextQuery,
		array.Of(candidates), array.Of([]string(nil)), array.Of([]string(nil)),
		array.Of(supplyChainRuntimeContextClosureScopes(candidates))).Scan(&raw); err != nil {
		t.Fatalf("EXPLAIN runtime context: %v", err)
	}
	plan := string(raw)
	for _, index := range []string{supplyChainRuntimeContextExceptionIndexName, "fact_records_ci_cd_run_correlations_lookup_idx"} {
		if !strings.Contains(plan, `"Index Name": "`+index+`"`) {
			t.Errorf("runtime context plan does not use %s:\n%s", index, plan)
		}
	}
	refMS, refBuffers := decodeExplainPlanBuffers(t, refRaw)
	newMS, newBuffers := decodeExplainPlanBuffers(t, raw)
	assertNoExecutedFactRecordsSeqScan(t, "runtime context", raw)
	t.Logf("runtime context plan: reference execution_ms=%.3f buffers=%d; new execution_ms=%.3f buffers=%d",
		refMS, refBuffers, newMS, newBuffers)
	if newBuffers*2 >= refBuffers {
		t.Errorf("runtime context buffers = %d, want < half of reference buffers (%d)", newBuffers, refBuffers)
	}
}

type anchorExplainPlanNode struct {
	NodeType     string                  `json:"Node Type"`
	RelationName string                  `json:"Relation Name"`
	IndexName    string                  `json:"Index Name"`
	ActualLoops  int64                   `json:"Actual Loops"`
	SharedHit    int64                   `json:"Shared Hit Blocks"`
	SharedRead   int64                   `json:"Shared Read Blocks"`
	Plans        []anchorExplainPlanNode `json:"Plans"`
}

func decodeAnchorExplainPlanRoot(t *testing.T, raw []byte) (float64, anchorExplainPlanNode) {
	t.Helper()
	var decoded []struct {
		ExecutionTime float64               `json:"Execution Time"`
		Plan          anchorExplainPlanNode `json:"Plan"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil || len(decoded) != 1 {
		t.Fatalf("decode explain plan: %v", err)
	}
	return decoded[0].ExecutionTime, decoded[0].Plan
}

func decodeExplainPlanBuffers(t *testing.T, raw []byte) (float64, int64) {
	t.Helper()
	ms, root := decodeAnchorExplainPlanRoot(t, raw)
	return ms, root.SharedHit + root.SharedRead
}

func walkAnchorExplainPlan(node anchorExplainPlanNode, visit func(anchorExplainPlanNode)) {
	visit(node)
	for _, child := range node.Plans {
		walkAnchorExplainPlan(child, visit)
	}
}

func assertNoExecutedFactRecordsSeqScan(t *testing.T, label string, raw []byte) {
	t.Helper()
	_, root := decodeAnchorExplainPlanRoot(t, raw)
	walkAnchorExplainPlan(root, func(n anchorExplainPlanNode) {
		if n.ActualLoops > 0 && n.NodeType == "Seq Scan" && n.RelationName == "fact_records" {
			t.Errorf("%s executed Seq Scan on fact_records (loops=%d)", label, n.ActualLoops)
		}
	})
}
