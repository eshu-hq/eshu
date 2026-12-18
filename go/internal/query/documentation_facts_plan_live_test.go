// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const (
	docFactsPlanScope          = "scope:docfacts-plan"
	docFactsPlanKeysetIndex    = "fact_records_scope_generation_keyset_idx"
	docFactsPlanGenerations    = 8
	docFactsPlanRowsPerGen     = 7000
	docFactsPlanMaxBuffers     = 200
	docFactsPlanActiveGenIndex = docFactsPlanGenerations
)

// TestDocumentationFactsActiveScopeReadUsesKeysetIndexLive binds the production
// buildDocumentationFactsSQL statement for a scope_id read (#7128) to a
// representative PostgreSQL plan: eight retained generations of ~7,000 facts
// each, the shape measured on QA. The active-generation bind must let the
// planner walk fact_records_scope_generation_keyset_idx backward in ORDER BY
// order and stop after LIMIT rows, with no Sort node, under both a literal plan
// and a generic plan. The generic plan is the one database/sql clients get, and
// bare EXPLAIN never shows it (#6154 hid a 580 ms generic plan behind a 4.7 ms
// literal EXPLAIN). It is opt-in because it creates a disposable database.
func TestDocumentationFactsActiveScopeReadUsesKeysetIndexLive(t *testing.T) {
	ctx, db := postgresproof.OpenDisposableDatabase(
		t,
		os.Getenv("ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DSN"),
		os.Getenv("ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DISPOSABLE"),
		6*time.Minute,
	)
	if err := storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("apply bootstrap: %v", err)
	}
	seedDocumentationFactsPlanProof(t, ctx, db)

	for _, tc := range []struct {
		name string
		// keyset is true when the read must walk the keyset index backward in
		// ORDER BY order. A fact_kind equality lets the planner pick the
		// (scope, generation, fact_kind, observed_at) index and finish the
		// order with an Incremental Sort, which is also bounded by LIMIT; only
		// a full Sort node (a sort of the whole generation) is a regression.
		keyset bool
		filter documentationFactFilter
	}{
		{"default limit 6", true, documentationFactFilter{ScopeID: docFactsPlanScope, Limit: 6}},
		{"default limit 30", true, documentationFactFilter{ScopeID: docFactsPlanScope, Limit: 30}},
		{"default deep offset", true, documentationFactFilter{ScopeID: docFactsPlanScope, Limit: 15, Offset: 500}},
		{"section filter", false, documentationFactFilter{ScopeID: docFactsPlanScope, FactKind: "documentation_section", Limit: 15}},
		{"scoped token", true, documentationFactFilter{ScopeID: docFactsPlanScope, Limit: 15, AllowedScopeIDs: []string{docFactsPlanScope}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query, args := buildDocumentationFactsSQL(tc.filter)
			literal := explainDocumentationFactsLiteral(t, ctx, db, query, args)
			assertDocumentationFactsBoundedPlan(t, tc.name+" literal", literal, tc.keyset)
			generic := explainDocumentationFactsGeneric(t, ctx, db, query, args)
			assertDocumentationFactsBoundedPlan(t, tc.name+" generic", generic, tc.keyset)
			// The generic plan must carry the generation bind in an index
			// condition, not as a post-scan filter.
			if !strings.Contains(strings.Join(generic.indexConds(), " "), "generation_id") {
				t.Fatalf("%s generic plan lacks a generation_id index condition: %v", tc.name, generic.indexConds())
			}
		})
	}
}

type docFactsPlanNode struct {
	NodeType      string             `json:"Node Type"`
	RelationName  string             `json:"Relation Name"`
	IndexName     string             `json:"Index Name"`
	ScanDirection string             `json:"Scan Direction"`
	IndexCond     string             `json:"Index Cond"`
	ActualLoops   int64              `json:"Actual Loops"`
	ActualRows    float64            `json:"Actual Rows"`
	SharedHit     int64              `json:"Shared Hit Blocks"`
	SharedRead    int64              `json:"Shared Read Blocks"`
	Plans         []docFactsPlanNode `json:"Plans"`
}

type docFactsPlan struct {
	Plan          docFactsPlanNode `json:"Plan"`
	ExecutionTime float64          `json:"Execution Time"`
	raw           string
}

func (p docFactsPlan) walk(visit func(docFactsPlanNode)) {
	var rec func(docFactsPlanNode)
	rec = func(n docFactsPlanNode) {
		visit(n)
		for _, c := range n.Plans {
			rec(c)
		}
	}
	rec(p.Plan)
}

func (p docFactsPlan) indexConds() []string {
	var conds []string
	p.walk(func(n docFactsPlanNode) {
		if n.IndexName != "" {
			conds = append(conds, n.IndexCond)
		}
	})
	return conds
}

func assertDocumentationFactsBoundedPlan(t *testing.T, label string, plan docFactsPlan, keyset bool) {
	t.Helper()
	var backward, sorted bool
	plan.walk(func(n docFactsPlanNode) {
		if n.IndexName == docFactsPlanKeysetIndex && n.ScanDirection == "Backward" {
			backward = true
		}
		if n.NodeType == "Sort" {
			sorted = true
		}
	})
	buffers := plan.Plan.SharedHit + plan.Plan.SharedRead
	t.Logf("DOCFACTS_PLAN case=%q backward_keyset=%v sort=%v exec_ms=%.3f buffers=%d", label, backward, sorted, plan.ExecutionTime, buffers)
	if keyset && !backward {
		t.Fatalf("%s: plan did not walk %s backward", label, docFactsPlanKeysetIndex)
	}
	if sorted {
		t.Fatalf("%s: plan sorts the whole generation; ORDER BY must be satisfied by index order", label)
	}
	if buffers > docFactsPlanMaxBuffers {
		t.Fatalf("%s: plan touched %d buffers, want at most %d (early stop after LIMIT)", label, buffers, docFactsPlanMaxBuffers)
	}
}

func explainDocumentationFactsLiteral(t *testing.T, ctx context.Context, db *sql.DB, query string, args []any) docFactsPlan {
	t.Helper()
	literal, err := renderDocumentationProofArgsForTest(query, args)
	if err != nil {
		t.Fatalf("render literal statement: %v", err)
	}
	var raw []byte
	if err := db.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+literal).Scan(&raw); err != nil {
		t.Fatalf("explain literal statement: %v", err)
	}
	return decodeDocumentationFactsPlan(t, raw)
}

// explainDocumentationFactsGeneric plans the production statement as a
// prepared statement forced onto its generic plan.
func explainDocumentationFactsGeneric(t *testing.T, ctx context.Context, db *sql.DB, query string, args []any) docFactsPlan {
	t.Helper()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire connection: %v", err)
	}
	defer func() {
		// The connection returns to the pool: drop this test's session state so
		// the next case starts clean.
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = conn.ExecContext(cleanup, "DEALLOCATE docfacts_generic")
		_, _ = conn.ExecContext(cleanup, "RESET plan_cache_mode")
		_ = conn.Close()
	}()
	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = force_generic_plan"); err != nil {
		t.Fatalf("force generic plan: %v", err)
	}
	if _, err := conn.ExecContext(ctx, "PREPARE docfacts_generic AS "+query); err != nil {
		t.Fatalf("prepare production statement: %v", err)
	}
	literals := make([]string, 0, len(args))
	for _, arg := range args {
		switch v := arg.(type) {
		case string:
			literals = append(literals, "'"+strings.ReplaceAll(v, "'", "''")+"'")
		case int:
			literals = append(literals, strconv.Itoa(v))
		default:
			t.Fatalf("unsupported argument type %T", arg)
		}
	}
	var raw []byte
	err = conn.QueryRowContext(ctx,
		"EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE docfacts_generic("+strings.Join(literals, ", ")+")").Scan(&raw)
	if err != nil {
		t.Fatalf("explain generic execution: %v", err)
	}
	return decodeDocumentationFactsPlan(t, raw)
}

func decodeDocumentationFactsPlan(t *testing.T, raw []byte) docFactsPlan {
	t.Helper()
	var plans []docFactsPlan
	if err := json.Unmarshal(raw, &plans); err != nil || len(plans) != 1 {
		t.Fatalf("decode plan: err=%v raw=%s", err, raw)
	}
	plans[0].raw = string(raw)
	return plans[0]
}

// seedDocumentationFactsPlanProof seeds one scope with eight retained
// generations (seven superseded, one active), each holding ~7,000 documentation
// facts whose observed_at collides in groups, then ANALYZEs.
func seedDocumentationFactsPlanProof(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status
) VALUES ($1, 'documentation_source', 'proof', 'proof', 'proof', 'proof',
  clock_timestamp(), clock_timestamp(), 'active')`, docFactsPlanScope); err != nil {
		t.Fatalf("seed scope: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at
)
SELECT 'generation:docfacts-plan-' || g, $1, 'proof',
  TIMESTAMPTZ '2026-09-01 00:00:00+00' + (g * interval '1 day'),
  TIMESTAMPTZ '2026-09-01 00:00:00+00' + (g * interval '1 day'),
  CASE WHEN g = $2 THEN 'active' ELSE 'superseded' END,
  TIMESTAMPTZ '2026-09-01 00:00:00+00' + (g * interval '1 day')
FROM generate_series(1, $2) AS g`, docFactsPlanScope, docFactsPlanGenerations); err != nil {
		t.Fatalf("seed generations: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`,
		fmt.Sprintf("generation:docfacts-plan-%d", docFactsPlanActiveGenIndex), docFactsPlanScope); err != nil {
		t.Fatalf("activate generation: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  collector_kind, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
)
SELECT
  'fact:docfacts-plan:' || g || ':' || lpad(n::text, 6, '0'),
  $1, 'generation:docfacts-plan-' || g,
  CASE n % 4 WHEN 0 THEN 'documentation_section' WHEN 1 THEN 'documentation_document'
             WHEN 2 THEN 'documentation_link' ELSE 'documentation_entity_mention' END,
  'stable:' || g || ':' || n,
  'proof', 'proof', 'key:' || g || ':' || n,
  TIMESTAMPTZ '2026-09-01 00:00:00+00' + (g * interval '1 day') + ((n / 7) * interval '1 second'),
  clock_timestamp(),
  jsonb_build_object('document_id', 'doc:' || (n % 500)), fact_domain_family(CASE n % 4 WHEN 0 THEN 'documentation_section' WHEN 1 THEN 'documentation_document'
             WHEN 2 THEN 'documentation_link' ELSE 'documentation_entity_mention' END)
FROM generate_series(1, $2) AS g
CROSS JOIN generate_series(1, $3) AS n`,
		docFactsPlanScope, docFactsPlanGenerations, docFactsPlanRowsPerGen); err != nil {
		t.Fatalf("seed facts: %v", err)
	}
	if _, err := db.ExecContext(ctx, "ANALYZE fact_records; ANALYZE ingestion_scopes; ANALYZE scope_generations"); err != nil {
		t.Fatalf("analyze: %v", err)
	}
}

// TestDocumentationFactsAnchorOnlyReadsBindActiveGenerationLive proves the two
// anchor-only binding forms (#7128) plan as intended at the QA source
// scale: 1,500 scopes of eight generations each, one documentation_source fact
// per generation (12,000 rows, one row in eight active).
//
//   - active_probe (fact_kind=source alone) keeps the ordered scan of the
//     documentation_source partial index with no Sort, and probes
//     ingestion_scopes by primary key per row;
//   - active_join (a selective anchor, and any scoped token) binds through one
//     INNER JOIN on ingestion_scopes.active_generation_id.
//
// Both are checked under a literal plan and under force_generic_plan.
func TestDocumentationFactsAnchorOnlyReadsBindActiveGenerationLive(t *testing.T) {
	ctx, db := postgresproof.OpenDisposableDatabase(
		t,
		os.Getenv("ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DSN"),
		os.Getenv("ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DISPOSABLE"),
		6*time.Minute,
	)
	if err := storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("apply bootstrap: %v", err)
	}
	seedDocumentationFactsSourceScale(t, ctx, db)

	t.Run("probe form keeps the ordered partial-index scan", func(t *testing.T) {
		filter := documentationFactFilter{FactKind: "documentation_source", Limit: 10}
		if got := documentationFactBindingForm(filter); got != documentationFactBindingActiveProbe {
			t.Fatalf("binding form = %q, want active_probe", got)
		}
		query, args := buildDocumentationFactsSQL(filter)
		for label, plan := range map[string]docFactsPlan{
			"literal": explainDocumentationFactsLiteral(t, ctx, db, query, args),
			"generic": explainDocumentationFactsGeneric(t, ctx, db, query, args),
		} {
			var sourcesIdx, sorted, scopePK bool
			plan.walk(func(n docFactsPlanNode) {
				if n.IndexName == "fact_records_documentation_sources_observed_idx" {
					sourcesIdx = true
				}
				if n.NodeType == "Sort" {
					sorted = true
				}
				if n.RelationName == "ingestion_scopes" && strings.Contains(n.NodeType, "Index") {
					scopePK = true
				}
			})
			buffers := plan.Plan.SharedHit + plan.Plan.SharedRead
			t.Logf("DOCFACTS_PLAN form=active_probe mode=%s sources_idx=%v scope_pk_probe=%v sort=%v exec_ms=%.3f buffers=%d",
				label, sourcesIdx, scopePK, sorted, plan.ExecutionTime, buffers)
			if !sourcesIdx || sorted || !scopePK {
				t.Fatalf("%s plan lost the ordered early stop: sources_idx=%v sort=%v scope_pk_probe=%v\n%s",
					label, sourcesIdx, sorted, scopePK, plan.raw)
			}
			if buffers > 600 {
				t.Fatalf("%s plan touched %d buffers, want at most 600", label, buffers)
			}
		}
	})

	for _, tc := range []struct {
		name   string
		filter documentationFactFilter
	}{
		{"selective anchor", documentationFactFilter{FactKind: "documentation_source", SourceID: "doc-source:scale:0042", Limit: 10}},
		{"scoped token", documentationFactFilter{FactKind: "documentation_source", Limit: 10, AllowedScopeIDs: []string{"scope:docfacts-scale-0042"}}},
	} {
		t.Run("join form "+tc.name, func(t *testing.T) {
			if got := documentationFactBindingForm(tc.filter); got != documentationFactBindingActiveJoin {
				t.Fatalf("binding form = %q, want active_join", got)
			}
			query, args := buildDocumentationFactsSQL(tc.filter)
			for label, plan := range map[string]docFactsPlan{
				"literal": explainDocumentationFactsLiteral(t, ctx, db, query, args),
				"generic": explainDocumentationFactsGeneric(t, ctx, db, query, args),
			} {
				var joined bool
				plan.walk(func(n docFactsPlanNode) {
					if n.RelationName == "ingestion_scopes" {
						joined = true
					}
				})
				t.Logf("DOCFACTS_PLAN form=active_join case=%q mode=%s ingestion_scopes=%v exec_ms=%.3f buffers=%d",
					tc.name, label, joined, plan.ExecutionTime, plan.Plan.SharedHit+plan.Plan.SharedRead)
				if !joined || !strings.Contains(plan.raw, "active_generation_id") {
					t.Fatalf("%s plan does not bind through ingestion_scopes.active_generation_id:\n%s", label, plan.raw)
				}
			}
			// The join returns exactly the active generation's row.
			got := documentationFactPayloadIDs(t, ctx, db, query, args...)
			if len(got) != 1 || !strings.HasSuffix(got[0], ":8") {
				t.Fatalf("join-form rows = %v, want the single active-generation fact", got)
			}
		})
	}
}

// seedDocumentationFactsSourceScale seeds 1,500 scopes x eight generations with
// one documentation_source fact per generation; generation 8 is active.
func seedDocumentationFactsSourceScale(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload
)
SELECT 'scope:docfacts-scale-' || lpad(s::text, 4, '0'), 'documentation_source', 'proof', 'proof', 'proof', 'proof',
  clock_timestamp(), clock_timestamp(), 'active',
  jsonb_build_object('repo', 'scope:docfacts-scale-' || lpad(s::text, 4, '0'))
FROM generate_series(1, 1500) AS s;
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at
)
SELECT 'generation:docfacts-scale-' || lpad(s::text, 4, '0') || ':' || g,
  'scope:docfacts-scale-' || lpad(s::text, 4, '0'), 'proof',
  clock_timestamp(), clock_timestamp(), CASE WHEN g = 8 THEN 'active' ELSE 'superseded' END, clock_timestamp()
FROM generate_series(1, 1500) AS s CROSS JOIN generate_series(1, 8) AS g;
UPDATE ingestion_scopes SET active_generation_id =
  'generation:docfacts-scale-' || substr(scope_id, length('scope:docfacts-scale-') + 1) || ':8'
WHERE scope_id LIKE 'scope:docfacts-scale-%';
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  collector_kind, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
)
SELECT 'fact:docfacts-scale-' || lpad(s::text, 4, '0') || ':' || g,
  'scope:docfacts-scale-' || lpad(s::text, 4, '0'),
  'generation:docfacts-scale-' || lpad(s::text, 4, '0') || ':' || g,
  'documentation_source', 'stable:' || s || ':' || g, 'proof', 'proof', 'key:' || s || ':' || g,
  TIMESTAMPTZ '2026-09-01 00:00:00+00' + (g * interval '1 day') + (s * interval '1 second'),
  clock_timestamp(),
  jsonb_build_object('source_id', 'doc-source:scale:' || lpad(s::text, 4, '0')), fact_domain_family('documentation_source')
FROM generate_series(1, 1500) AS s CROSS JOIN generate_series(1, 8) AS g;
ANALYZE fact_records; ANALYZE ingestion_scopes; ANALYZE scope_generations;
`); err != nil {
		t.Fatalf("seed source scale: %v", err)
	}
}

const (
	docFactsCollectedIndexName        = "fact_records_documentation_collected_target_refs_idx"
	docFactsCollectedMentionIndexName = "fact_records_documentation_target_refs_idx"
	docFactsCollectedScopes           = 800
	docFactsCollectedGens             = 2
	docFactsCollectedPerGen           = 25
	docFactsCollectedTarget           = "repository:docfacts-target"
	docFactsCollectedNameForm         = "docfacts-target-name"
	docFactsCollectedScope            = "scope:docfacts-collected-0001"
	docFactsCollectedHits             = 40
	docFactsCollectedMentions         = 6
	// docFactsCollectedBodyRepeat sets the number of distinct hashed blocks in
	// every fact body. The blocks must be high-entropy (not a repeated
	// string, which TOAST compresses away): real documentation bodies are
	// kilobytes of incompressible text, and only then does the planner price
	// the heap scan honestly against the GIN for a selective anchor.
	docFactsCollectedBodyRepeat = 100
)

// TestDocumentationFactsCollectedRefsIndexLive proves the #7098 slice-B theory
// on a fixture-scale corpus (800 scopes of two generations, mirroring the QA
// fan-out width, with TOAST-width collected document/section/link facts and
// one scope holding 40 document and 6 mention facts that reference the probe
// repository):
//
//   - the production single-kind document read anchored on the probe
//     repository uses fact_records_documentation_collected_target_refs_idx in
//     its literal and generic plans (the literal kind from
//     TestBuildDocumentationFactsSQLBindsCollectedKindsLiterally is what lets
//     the generic plan prove the partial index predicate);
//   - dropping that index restores the pre-change shape (no collected GIN,
//     far more buffers); re-creating it from the shipped migration text
//     brings the index back;
//   - the single-kind mention read uses the pre-existing mention/claim GIN in
//     both plan modes;
//   - the name-form repository resolves to its scope end to end: the store
//     read returns the probe scope's active-generation rows, while the raw
//     name-form SQL matches zero rows.
//
// It is opt-in because it creates a disposable database and executes the real
// bootstrap DDL.
func TestDocumentationFactsCollectedRefsIndexLive(t *testing.T) {
	ctx, db := postgresproof.OpenDisposableDatabase(
		t,
		os.Getenv("ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DSN"),
		os.Getenv("ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DISPOSABLE"),
		15*time.Minute,
	)
	if err := storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("apply bootstrap: %v", err)
	}
	seedDocumentationFactsCollectedScale(t, ctx, db)

	t.Run("document branch uses collected index", func(t *testing.T) {
		filter := documentationFactFilter{FactKind: "documentation_document", Repository: docFactsCollectedTarget, Limit: 10}
		query, args := buildDocumentationFactsSQL(filter)
		after := explainDocumentationFactsLiteral(t, ctx, db, query, args)
		if !planUsesIndex(after, docFactsCollectedIndexName) {
			t.Fatalf("production read did not use %s: %s", docFactsCollectedIndexName, after.raw)
		}
		afterGeneric := explainDocumentationFactsGeneric(t, ctx, db, query, args)
		if !planUsesIndex(afterGeneric, docFactsCollectedIndexName) {
			t.Fatalf("production read generic plan did not use %s: %s", docFactsCollectedIndexName, afterGeneric.raw)
		}
		t.Logf("DOCFACTS_COLLECTED_PLAN with_buffers=%d with_generic_buffers=%d with_ms=%.3f with_generic_ms=%.3f",
			after.Plan.SharedHit+after.Plan.SharedRead,
			afterGeneric.Plan.SharedHit+afterGeneric.Plan.SharedRead,
			after.ExecutionTime, afterGeneric.ExecutionTime)

		execProofStatements(t, ctx, db, []proofStatement{
			{"DROP INDEX IF EXISTS " + docFactsCollectedIndexName, nil},
			{"ANALYZE fact_records", nil},
		})
		before := explainDocumentationFactsLiteral(t, ctx, db, query, args)
		if planUsesIndex(before, docFactsCollectedIndexName) {
			t.Fatalf("pre-change plan unexpectedly uses %s after DROP INDEX", docFactsCollectedIndexName)
		}
		t.Logf("DOCFACTS_COLLECTED_PLAN before_buffers=%d before_ms=%.3f",
			before.Plan.SharedHit+before.Plan.SharedRead, before.ExecutionTime)
		if before.Plan.SharedHit+before.Plan.SharedRead <= after.Plan.SharedHit+after.Plan.SharedRead {
			t.Fatalf("pre-change plan touched %d buffers, want more than the indexed %d (fan-out not demonstrated)",
				before.Plan.SharedHit+before.Plan.SharedRead, after.Plan.SharedHit+after.Plan.SharedRead)
		}
		execProofStatements(t, ctx, db, []proofStatement{
			{migrationSQLByName(t, docFactsCollectedIndexName), nil},
			{"ANALYZE fact_records", nil},
		})
		restored := explainDocumentationFactsLiteral(t, ctx, db, query, args)
		if !planUsesIndex(restored, docFactsCollectedIndexName) {
			t.Fatalf("read did not pick %s back up from the shipped migration text", docFactsCollectedIndexName)
		}
	})

	t.Run("mention branch uses mention index", func(t *testing.T) {
		query, args := buildDocumentationFactsSQL(documentationFactFilter{
			FactKind: "documentation_entity_mention", Repository: docFactsCollectedTarget, Limit: 10,
		})
		literal := explainDocumentationFactsLiteral(t, ctx, db, query, args)
		if !planUsesIndex(literal, docFactsCollectedMentionIndexName) {
			t.Fatalf("mention read did not use %s: %s", docFactsCollectedMentionIndexName, literal.raw)
		}
		generic := explainDocumentationFactsGeneric(t, ctx, db, query, args)
		if !planUsesIndex(generic, docFactsCollectedMentionIndexName) {
			t.Fatalf("mention read generic plan did not use %s: %s", docFactsCollectedMentionIndexName, generic.raw)
		}
	})

	t.Run("name form resolves end to end", func(t *testing.T) {
		unresolved := documentationFactFilter{
			FactKind: "documentation_document", Repository: docFactsCollectedNameForm, Limit: 10,
		}
		unresolvedSQL, unresolvedArgs := buildDocumentationFactsSQL(unresolved)
		if got := queryTargetFactPayloads(t, ctx, db, unresolvedSQL, unresolvedArgs); len(got) != 0 {
			t.Fatalf("raw name-form read returned %d rows, want 0 (the unresolved 0-row path)", len(got))
		}
		reader := NewContentReader(db)
		model, err := reader.DocumentationFacts(ctx, unresolved)
		if err != nil {
			t.Fatalf("name-form documentation facts read: %v", err)
		}
		if len(model.Facts) != 10 {
			t.Fatalf("name-form read returned %d facts, want 10 (limit hit on the probe scope's active generation)", len(model.Facts))
		}
		for _, fact := range model.Facts {
			if fact["scope_id"] != docFactsCollectedScope {
				t.Fatalf("name-form read leaked scope %v, want only %s", fact["scope_id"], docFactsCollectedScope)
			}
		}
	})
}

// seedDocumentationFactsCollectedScale builds the slice-B proof corpus: 800
// repository scopes of two generations (only the second active, mirroring the
// QA fan-out width), each holding 25 collected document/section/link facts
// with TOAST-width bodies whose linked_entities reference one of 2,000 decoy
// repositories, plus 40 document and 6 mention facts in the first scope's
// active generation referencing the probe repository. The first scope carries
// the probe's name-form source_key and canonical repo payload the resolver
// reads.
func seedDocumentationFactsCollectedScale(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	// One statement per exec: the pgx driver refuses multiple commands in a
	// prepared (parameterized) statement.
	execProofStatements(t, ctx, db, []proofStatement{{`
INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload
)
SELECT 'scope:docfacts-collected-' || lpad(s::text, 4, '0'), 'repository', 'proof',
  CASE WHEN s = 1 THEN '` + docFactsCollectedNameForm + `' ELSE 'proof:' || s END,
  'proof', 'proof', clock_timestamp(), clock_timestamp(), 'active',
  jsonb_build_object('repo', CASE WHEN s = 1 THEN '` + docFactsCollectedTarget + `' ELSE 'repository:decoy-' || (s % 2000) END)
FROM generate_series(1, $1::int) AS s`, []any{docFactsCollectedScopes}}, {`
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at
)
SELECT 'generation:docfacts-collected-' || lpad(s::text, 4, '0') || ':' || g,
  'scope:docfacts-collected-' || lpad(s::text, 4, '0'), 'proof',
  clock_timestamp(), clock_timestamp(), CASE WHEN g = $2::int THEN 'active' ELSE 'superseded' END, clock_timestamp()
FROM generate_series(1, $1::int) AS s CROSS JOIN generate_series(1, $2::int) AS g`, []any{docFactsCollectedScopes, docFactsCollectedGens}}, {`
UPDATE ingestion_scopes SET active_generation_id =
  'generation:docfacts-collected-' || substr(scope_id, length('scope:docfacts-collected-') + 1) || ':' || $1::text
WHERE scope_id LIKE 'scope:docfacts-collected-%'`, []any{strconv.Itoa(docFactsCollectedGens)}}, {`
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  collector_kind, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
)
SELECT 'fact:docfacts-collected:' || s || ':' || g || ':' || n,
  'scope:docfacts-collected-' || lpad(s::text, 4, '0'),
  'generation:docfacts-collected-' || lpad(s::text, 4, '0') || ':' || g,
  CASE n % 3 WHEN 0 THEN 'documentation_document' WHEN 1 THEN 'documentation_section' ELSE 'documentation_link' END,
  'stable:' || s || ':' || g || ':' || n, 'proof', 'proof', 'key:' || s || ':' || g || ':' || n,
  TIMESTAMPTZ '2026-09-01 00:00:00+00' + ((s * 7919 + g * 104729 + n) % 500000) * interval '1 second',
  clock_timestamp(),
  jsonb_build_object(
    'document_id', 'doc:' || (n % 500),
    'linked_entities', jsonb_build_array(jsonb_build_object(
      'entity_type', 'repository', 'entity_id', 'repository:decoy-' || ((s * 31 + g * 17 + n) % 2000))),
    'body', (SELECT string_agg(md5('fact:docfacts-collected:' || s || ':' || g || ':' || n || ':' || b), '')
             FROM generate_series(1, ` + strconv.Itoa(docFactsCollectedBodyRepeat) + `) AS b)), fact_domain_family(CASE n % 3 WHEN 0 THEN 'documentation_document' WHEN 1 THEN 'documentation_section' ELSE 'documentation_link' END)
FROM generate_series(1, $1::int) AS s
CROSS JOIN generate_series(1, $2::int) AS g
CROSS JOIN generate_series(1, $3::int) AS n`, []any{docFactsCollectedScopes, docFactsCollectedGens, docFactsCollectedPerGen}}, {`
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  collector_kind, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
)
SELECT 'fact:docfacts-target:' || n, '` + docFactsCollectedScope + `',
  (SELECT active_generation_id FROM ingestion_scopes WHERE scope_id = '` + docFactsCollectedScope + `'),
  'documentation_document', 'stable:target:' || n, 'proof', 'proof', 'key:target:' || n,
  TIMESTAMPTZ '2026-09-01 00:00:00+00' + (n * interval '1 second'),
  clock_timestamp(),
  jsonb_build_object(
    'document_id', 'doc:target:' || n,
    'linked_entities', jsonb_build_array(jsonb_build_object(
      'entity_type', 'repository', 'entity_id', '` + docFactsCollectedTarget + `')),
    'body', (SELECT string_agg(md5('fact:docfacts-target:' || n || ':' || b), '')
             FROM generate_series(1, ` + strconv.Itoa(docFactsCollectedBodyRepeat) + `) AS b)), fact_domain_family('documentation_document')
FROM generate_series(1, $1::int) AS n`, []any{docFactsCollectedHits}}, {`
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  collector_kind, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
)
SELECT 'fact:docfacts-mention:' || n, '` + docFactsCollectedScope + `',
  (SELECT active_generation_id FROM ingestion_scopes WHERE scope_id = '` + docFactsCollectedScope + `'),
  'documentation_entity_mention', 'stable:mention:' || n, 'proof', 'proof', 'key:mention:' || n,
  TIMESTAMPTZ '2026-09-01 00:00:00+00' + ((n + 500) * interval '1 second'),
  clock_timestamp(),
  jsonb_build_object(
    'document_id', 'doc:mention:' || n, 'section_id', 'sec:mention',
    'candidate_refs', jsonb_build_array(jsonb_build_object(
      'kind', 'repository', 'id', '` + docFactsCollectedTarget + `')),
    'body', (SELECT string_agg(md5('fact:docfacts-mention:' || n || ':' || b), '')
             FROM generate_series(1, ` + strconv.Itoa(docFactsCollectedBodyRepeat) + `) AS b)), fact_domain_family('documentation_entity_mention')
FROM generate_series(1, $1::int) AS n`, []any{docFactsCollectedMentions}}, {
		// VACUUM, not just ANALYZE: bulk seeding leaves GIN fastupdate
		// pending lists and dead tuples that price the GIN out of the plan.
		// Production keeps this clean with autovacuum; the fixture must do it
		// explicitly for a deterministic plan. One statement per exec:
		// VACUUM cannot run inside a transaction block.
		"VACUUM (ANALYZE) fact_records", nil,
	}, {
		"VACUUM (ANALYZE) ingestion_scopes", nil,
	}, {
		"VACUUM (ANALYZE) scope_generations", nil,
	}})
}

// planUsesIndex reports whether any node of an EXPLAIN plan scans indexName.
func planUsesIndex(plan docFactsPlan, indexName string) bool {
	used := false
	plan.walk(func(n docFactsPlanNode) {
		if n.IndexName == indexName {
			used = true
		}
	})
	return used
}

// TestDocumentationFactsFleetSearchLateralPlanAndPaginationLive proves the
// #12265 fleet-wide CROSS JOIN LATERAL documentation search plan on live
// PostgreSQL: non-documentation scopes (500 vulnerability_intelligence scopes)
// are excluded via scope_kind, the lateral stops early after limit+offset+1
// without scanning or sorting the full corpus in both literal and
// force_generic_plan modes, multi-page cursor pagination is lossless across
// single-scope and multi-scope boundaries, scoped-token authorization preserves
// cross-scope linked documents while dropping ungranted scopes, and the query
// executes under a role holding ONLY the eshu_api_findings_read column grants.
func TestDocumentationFactsFleetSearchLateralPlanAndPaginationLive(t *testing.T) {
	ctx, db := postgresproof.OpenDisposableDatabase(
		t,
		os.Getenv("ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DSN"),
		os.Getenv("ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DISPOSABLE"),
		6*time.Minute,
	)
	if err := storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("apply bootstrap: %v", err)
	}
	seedDocumentationFleetLateralCorpus(t, ctx, db)

	t.Run("literal and generic EXPLAIN stop early via Nested Loop and scope_generation index", func(t *testing.T) {
		query, args := buildDocumentationFactsSQL(documentationFactFilter{
			Query: "runbook",
			Limit: 3,
		})
		for label, plan := range map[string]docFactsPlan{
			"literal": explainDocumentationFactsLiteral(t, ctx, db, query, args),
			"generic": explainDocumentationFactsGeneric(t, ctx, db, query, args),
		} {
			var hasNestedLoop, hasFactScopeIdx, hasScopeKindIdx, hasFactSeqScan bool
			var factLoops int64
			plan.walk(func(n docFactsPlanNode) {
				if n.NodeType == "Nested Loop" {
					hasNestedLoop = true
				}
				if n.RelationName == "fact_records" && n.NodeType == "Seq Scan" {
					hasFactSeqScan = true
				}
				if n.RelationName == "fact_records" &&
					(n.IndexName == docFactsPlanKeysetIndex || n.IndexName == "fact_records_scope_generation_idx") {
					hasFactScopeIdx = true
					factLoops += n.ActualLoops
				}
				if n.IndexName == "ingestion_scopes_source_idx" {
					hasScopeKindIdx = true
				}
			})
			buffers := plan.Plan.SharedHit + plan.Plan.SharedRead
			t.Logf("DOCFACTS_FLEET_LATERAL mode=%s nested_loop=%v scope_kind_idx=%v fact_scope_idx=%v fact_loops=%d fact_seq_scan=%v exec_ms=%.3f buffers=%d",
				label, hasNestedLoop, hasScopeKindIdx, hasFactScopeIdx, factLoops, hasFactSeqScan, plan.ExecutionTime, buffers)
			if !hasNestedLoop {
				t.Fatalf("%s plan missing Nested Loop:\n%s", label, plan.raw)
			}
			if !hasScopeKindIdx {
				t.Fatalf("%s plan did not use ingestion_scopes_source_idx to exclude non-documentation scopes:\n%s", label, plan.raw)
			}
			if !hasFactScopeIdx || hasFactSeqScan {
				t.Fatalf("%s plan did not probe fact_records via scope_generation index (fact_scope_idx=%v seq_scan=%v):\n%s",
					label, hasFactScopeIdx, hasFactSeqScan, plan.raw)
			}
			if factLoops > 2 {
				t.Fatalf("%s plan probed %d scopes for limit=3 (first scope already has 5 matches; expected early stop <= 2):\n%s",
					label, factLoops, plan.raw)
			}
		}
	})

	t.Run("multi-page pagination is lossless across single-scope and cross-scope boundaries", func(t *testing.T) {
		reader := NewContentReader(db)
		var collected []string
		seen := map[string]struct{}{}
		offset := 0
		for pageNum := 0; pageNum < 20; pageNum++ {
			model, err := reader.DocumentationFacts(ctx, documentationFactFilter{
				Query:  "runbook",
				Limit:  3,
				Offset: offset,
			})
			if err != nil {
				t.Fatalf("page %d (offset=%d): %v", pageNum, offset, err)
			}
			for _, fact := range model.Facts {
				id, _ := fact["fact_id"].(string)
				if strings.Contains(id, ":superseded:") {
					t.Fatalf("page %d leaked superseded generation row %s", pageNum, id)
				}
				if _, dup := seen[id]; dup {
					t.Fatalf("page %d duplicated fact_id %s (collected=%v)", pageNum, id, collected)
				}
				seen[id] = struct{}{}
				collected = append(collected, id)
			}
			if model.NextCursor == "" {
				break
			}
			nextOffset, err := strconv.Atoi(model.NextCursor)
			if err != nil {
				t.Fatalf("parse next_cursor %q: %v", model.NextCursor, err)
			}
			offset = nextOffset
		}
		// 5 (docsrc-04) + 2 (docsrc-03) + 2 (docsrc-01) + 2 (repo-100) + 1 (repo-099) = 12 active runbook matches.
		if got, want := len(collected), 12; got != want {
			t.Fatalf("paginated count = %d, want %d; ids=%v", got, want, collected)
		}
		// First 5 rows must all come from scope:docsrc-04 (documentation_source prioritized ahead of repository).
		for i := 0; i < 5; i++ {
			if !strings.HasPrefix(collected[i], "fact:fleet:docsrc-04:") {
				t.Fatalf("row %d = %s, want scope:docsrc-04 first", i, collected[i])
			}
		}
		// Last 3 rows must come from repository scopes after documentation_source scopes.
		for i := 9; i < 12; i++ {
			if !strings.HasPrefix(collected[i], "fact:fleet:repo-") {
				t.Fatalf("row %d = %s, want repository scope after documentation_source", i, collected[i])
			}
		}
	})

	t.Run("scoped token preserves cross-scope linked docs and excludes ungranted scopes", func(t *testing.T) {
		reader := NewContentReader(db)
		model, err := reader.DocumentationFacts(ctx, documentationFactFilter{
			Query:                "runbook",
			AllowedRepositoryIDs: []string{"repository:r_granted_099"},
			Limit:                20,
		})
		if err != nil {
			t.Fatalf("scoped DocumentationFacts: %v", err)
		}
		got := make(map[string]struct{}, len(model.Facts))
		for _, fact := range model.Facts {
			id, _ := fact["fact_id"].(string)
			got[id] = struct{}{}
		}
		wantIDs := []string{
			"fact:fleet:docsrc-01:linked",
			"fact:fleet:repo-099:runbook:1",
		}
		if len(got) != len(wantIDs) {
			t.Fatalf("scoped matches = %v, want %v", got, wantIDs)
		}
		for _, want := range wantIDs {
			if _, ok := got[want]; !ok {
				t.Fatalf("scoped matches missing %s: %v", want, got)
			}
		}
	})

	t.Run("executes cleanly under restricted eshu_api_findings_read column grants", func(t *testing.T) {
		const roleName = "eshu_api_findings_read_fleet_proof"
		execProofStatements(t, ctx, db, []proofStatement{
			{`DO $$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '` + roleName + `') THEN CREATE ROLE ` + roleName + ` NOLOGIN; END IF; END $$`, nil},
			{`REVOKE ALL ON ALL TABLES IN SCHEMA public FROM ` + roleName, nil},
			{`GRANT USAGE ON SCHEMA public TO ` + roleName, nil},
			{`GRANT SELECT (active_generation_id, payload, scope_id, scope_kind, source_key, status) ON ingestion_scopes TO ` + roleName, nil},
			{`GRANT SELECT (domain_family, fact_id, fact_kind, generation_id, is_tombstone, observed_at, payload, scope_id, source_record_id, source_system, source_uri) ON fact_records TO ` + roleName, nil},
		})
		for _, tc := range []struct {
			name   string
			filter documentationFactFilter
			want   int
		}{
			{"unscoped", documentationFactFilter{Query: "runbook", Limit: 3}, 4},
			{"scoped", documentationFactFilter{Query: "runbook", AllowedRepositoryIDs: []string{"repository:r_granted_099"}, Limit: 10}, 2},
		} {
			tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
			if err != nil {
				t.Fatalf("%s begin tx: %v", tc.name, err)
			}
			if _, err := tx.ExecContext(ctx, "SET LOCAL ROLE "+roleName); err != nil {
				_ = tx.Rollback()
				t.Fatalf("%s set local role: %v", tc.name, err)
			}
			sqlText, args := buildDocumentationFactsSQL(tc.filter)
			rows, err := tx.QueryContext(ctx, sqlText, args...)
			if err != nil {
				_ = tx.Rollback()
				t.Fatalf("%s query under restricted role failed: %v", tc.name, err)
			}
			count := 0
			for rows.Next() {
				var raw []byte
				if err := rows.Scan(&raw); err != nil {
					_ = rows.Close()
					_ = tx.Rollback()
					t.Fatalf("%s scan: %v", tc.name, err)
				}
				count++
			}
			_ = rows.Close()
			_ = tx.Rollback()
			if count != tc.want {
				t.Fatalf("%s restricted role returned %d rows, want %d", tc.name, count, tc.want)
			}
		}
	})
}

func seedDocumentationFleetLateralCorpus(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	execProofStatements(t, ctx, db, []proofStatement{
		// 5,000 non-documentation scopes (vulnerability_intelligence) that MUST be excluded
		// via ingestion_scopes_source_idx (mirroring a 20:1 non-doc ratio in QA).
		{`INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload
)
SELECT 'scope:vuln-' || lpad(s::text, 5, '0'), 'vulnerability_intelligence', 'nvd',
  'nvd:' || s, 'nvd', 'nvd', clock_timestamp(), clock_timestamp(), 'active', '{}'::jsonb
FROM generate_series(1, 5000) AS s`, nil},
		{`INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at
)
SELECT 'gen:vuln-' || lpad(s::text, 5, '0'), 'scope:vuln-' || lpad(s::text, 5, '0'),
  'proof', clock_timestamp(), clock_timestamp(), 'active', clock_timestamp()
FROM generate_series(1, 5000) AS s`, nil},
		{`UPDATE ingestion_scopes SET active_generation_id = 'gen:' || substr(scope_id, length('scope:') + 1)
WHERE scope_id LIKE 'scope:vuln-%'`, nil},

		// 4 documentation_source scopes with active + superseded generations.
		{`INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload
)
SELECT 'scope:docsrc-' || lpad(s::text, 2, '0'), 'documentation_source', 'confluence',
  'conf:' || s, 'confluence', 'conf', clock_timestamp(), clock_timestamp(), 'active', '{}'::jsonb
FROM generate_series(1, 4) AS s`, nil},
		{`INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at
)
SELECT 'gen:docsrc-' || lpad(s::text, 2, '0') || ':' || g,
  'scope:docsrc-' || lpad(s::text, 2, '0'), 'proof', clock_timestamp(), clock_timestamp(),
  CASE WHEN g = 2 THEN 'active' ELSE 'superseded' END, clock_timestamp()
FROM generate_series(1, 4) AS s CROSS JOIN generate_series(1, 2) AS g`, nil},
		{`UPDATE ingestion_scopes SET active_generation_id = 'gen:' || substr(scope_id, length('scope:') + 1) || ':2'
WHERE scope_id LIKE 'scope:docsrc-%'`, nil},

		// 100 repository scopes.
		{`INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload
)
SELECT 'scope:repo-' || lpad(s::text, 3, '0'), 'repository', 'git',
  'repo:' || s, 'git', 'git', clock_timestamp(), clock_timestamp(), 'active',
  jsonb_build_object('repo', CASE WHEN s = 99 THEN 'repository:r_granted_099' ELSE 'repository:r_' || lpad(s::text, 3, '0') END)
FROM generate_series(1, 100) AS s`, nil},
		{`INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at
)
SELECT 'gen:repo-' || lpad(s::text, 3, '0'), 'scope:repo-' || lpad(s::text, 3, '0'),
  'proof', clock_timestamp(), clock_timestamp(), 'active', clock_timestamp()
FROM generate_series(1, 100) AS s`, nil},
		{`UPDATE ingestion_scopes SET active_generation_id = 'gen:' || substr(scope_id, length('scope:') + 1)
WHERE scope_id LIKE 'scope:repo-%'`, nil},

		// 5 active + 2 superseded runbook matches + 50 filler facts in docsrc-04.
		{`INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  collector_kind, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
)
SELECT 'fact:fleet:docsrc-04:runbook:' || n, 'scope:docsrc-04', 'gen:docsrc-04:2',
  'documentation_section', 'st:d4:' || n, 'confluence', 'confluence', 'k:d4:' || n,
  TIMESTAMPTZ '2026-10-01 00:00:00+00' + (n * interval '1 minute'), clock_timestamp(),
  jsonb_build_object('title', 'Incident Runbook ' || n, 'content', 'Production runbook steps ' || n), fact_domain_family('documentation_section')
FROM generate_series(1, 5) AS n`, nil},
		{`INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  collector_kind, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
)
SELECT 'fact:fleet:docsrc-04:superseded:' || n, 'scope:docsrc-04', 'gen:docsrc-04:1',
  'documentation_section', 'st:d4:old:' || n, 'confluence', 'confluence', 'k:d4:old:' || n,
  TIMESTAMPTZ '2026-10-01 00:00:00+00' + (n * interval '1 minute'), clock_timestamp(),
  jsonb_build_object('title', 'Superseded Runbook ' || n, 'content', 'Old runbook'), fact_domain_family('documentation_section')
FROM generate_series(1, 2) AS n`, nil},
		{`INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  collector_kind, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
)
SELECT 'fact:fleet:docsrc-04:filler:' || n, 'scope:docsrc-04', 'gen:docsrc-04:2',
  'documentation_section', 'st:d4:f:' || n, 'confluence', 'confluence', 'k:d4:f:' || n,
  TIMESTAMPTZ '2026-09-01 00:00:00+00' + (n * interval '1 minute'), clock_timestamp(),
  jsonb_build_object('title', 'Architecture Overview ' || n, 'content', 'General notes'), fact_domain_family('documentation_section')
FROM generate_series(1, 50) AS n`, nil},

		// 2 active matches in docsrc-03.
		{`INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  collector_kind, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
)
SELECT 'fact:fleet:docsrc-03:runbook:' || n, 'scope:docsrc-03', 'gen:docsrc-03:2',
  'documentation_document', 'st:d3:' || n, 'confluence', 'confluence', 'k:d3:' || n,
  TIMESTAMPTZ '2026-10-02 00:00:00+00' + (n * interval '1 minute'), clock_timestamp(),
  jsonb_build_object('title', 'Database Runbook ' || n, 'content', 'Failover runbook'), fact_domain_family('documentation_document')
FROM generate_series(1, 2) AS n`, nil},

		// 50 non-matching filler facts in docsrc-02.
		{`INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  collector_kind, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
)
SELECT 'fact:fleet:docsrc-02:filler:' || n, 'scope:docsrc-02', 'gen:docsrc-02:2',
  'documentation_section', 'st:d2:f:' || n, 'confluence', 'confluence', 'k:d2:f:' || n,
  TIMESTAMPTZ '2026-09-01 00:00:00+00' + (n * interval '1 minute'), clock_timestamp(),
  jsonb_build_object('title', 'Meeting Notes ' || n, 'content', 'Weekly sync'), fact_domain_family('documentation_section')
FROM generate_series(1, 50) AS n`, nil},

		// 2 active matches in docsrc-01 (one linked to repository:r_granted_099).
		{`INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  collector_kind, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
) VALUES
  ('fact:fleet:docsrc-01:linked', 'scope:docsrc-01', 'gen:docsrc-01:2', 'documentation_document',
   'st:d1:1', 'confluence', 'confluence', 'k:d1:1', TIMESTAMPTZ '2026-10-03 00:02:00+00', clock_timestamp(),
   jsonb_build_object('title', 'Cross-scope Linked Runbook', 'content', 'runbook for granted repo',
     'linked_entities', jsonb_build_array(jsonb_build_object('entity_type', 'repository', 'entity_id', 'repository:r_granted_099'))), fact_domain_family('documentation_document')),
  ('fact:fleet:docsrc-01:unlinked', 'scope:docsrc-01', 'gen:docsrc-01:2', 'documentation_document',
   'st:d1:2', 'confluence', 'confluence', 'k:d1:2', TIMESTAMPTZ '2026-10-03 00:01:00+00', clock_timestamp(),
   jsonb_build_object('title', 'Unlinked Runbook', 'content', 'runbook for other repo'), fact_domain_family('documentation_document'))`, nil},

		// Filler facts across 100 repo scopes + 2 matches in repo-100 and 1 match in repo-099.
		{`INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  collector_kind, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
)
SELECT 'fact:fleet:repo-' || lpad(s::text, 3, '0') || ':filler:' || n,
  'scope:repo-' || lpad(s::text, 3, '0'), 'gen:repo-' || lpad(s::text, 3, '0'),
  'documentation_section', 'st:r:' || s || ':' || n, 'git', 'git', 'k:r:' || s || ':' || n,
  TIMESTAMPTZ '2026-08-01 00:00:00+00' + ((s * 20 + n) * interval '1 second'), clock_timestamp(),
  jsonb_build_object('title', 'README ' || s, 'content', 'Repository documentation'), fact_domain_family('documentation_section')
FROM generate_series(1, 100) AS s CROSS JOIN generate_series(1, 20) AS n`, nil},
		{`INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  collector_kind, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
) VALUES
  ('fact:fleet:repo-100:runbook:1', 'scope:repo-100', 'gen:repo-100', 'documentation_section',
   'st:r100:1', 'git', 'git', 'k:r100:1', TIMESTAMPTZ '2026-10-04 00:02:00+00', clock_timestamp(),
   jsonb_build_object('title', 'Repo 100 Runbook 1', 'content', 'deploy runbook'), fact_domain_family('documentation_section')),
  ('fact:fleet:repo-100:runbook:2', 'scope:repo-100', 'gen:repo-100', 'documentation_section',
   'st:r100:2', 'git', 'git', 'k:r100:2', TIMESTAMPTZ '2026-10-04 00:01:00+00', clock_timestamp(),
   jsonb_build_object('title', 'Repo 100 Runbook 2', 'content', 'rollback runbook'), fact_domain_family('documentation_section')),
  ('fact:fleet:repo-099:runbook:1', 'scope:repo-099', 'gen:repo-099', 'documentation_section',
   'st:r099:1', 'git', 'git', 'k:r099:1', TIMESTAMPTZ '2026-10-04 00:01:00+00', clock_timestamp(),
   jsonb_build_object('title', 'Repo 099 Granted Runbook', 'content', 'granted runbook'), fact_domain_family('documentation_section'))`, nil},

		{"VACUUM (ANALYZE) fact_records", nil},
		{"VACUUM (ANALYZE) ingestion_scopes", nil},
		{"VACUUM (ANALYZE) scope_generations", nil},
	})
}
