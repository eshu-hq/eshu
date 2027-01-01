// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #10005 and #13461 disposable PostgreSQL plan-shape guards: on a bootstrapped database with many non-XRD content entities, the active Crossplane XRD text and its derived delta-base text are both served by fact_records_crossplane_xrd_entity_idx (migration 280) with no sequential scan of fact_records, and on a scope with 50,000 noise content entities both CrossplaneComposition texts prune to fact_records_code and are served by the existing scope-generation or partitioned active fact_kind indexes (bounding fact_kind, scope_id, and generation_id) with no fact_records sequential scan under EXPLAIN (ANALYZE, BUFFERS) with default planner settings; reads ESHU_PACKAGE_CONSUMPTION_SCOPE_PROOF_DSN with its disposable opt-in
//eshu:readiness:env ESHU_PACKAGE_CONSUMPTION_SCOPE_PROOF_DISPOSABLE ESHU_PACKAGE_CONSUMPTION_SCOPE_PROOF_DSN

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
	factoverlay "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// TestCrossplaneXRDReadsUseThePartialIndexLive is the plan-shape guard for
// migration 280 (#10005). On a bootstrapped database with many non-XRD
// content entities, both the active XRD text and its derived delta-base text
// must be served by fact_records_crossplane_xrd_entity_idx, with no
// sequential scan of fact_records. A predicate drift between the reader and
// the index, or a dropped index, falls back to the scope-generation scan with
// a heap filter and fails here.
func TestCrossplaneXRDReadsUseThePartialIndexLive(t *testing.T) {
	f := openDeltaManifestFixtureWithin(t, 5*time.Minute)
	c := crossplaneDeltaCase{prefix: "plan"}
	for i := range 40 {
		scopeID := "plan-scope-" + strconv.Itoa(i)
		seedCrossplaneFull(f, scopeID, c.xrd("xrd-"+strconv.Itoa(i)))
		f.exec("seed non-XRD entities "+scopeID, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
     source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT $1 || ':e' || d, $1, $1 || '-full', 'content_entity', $1 || ':e' || d,
       'git', $1 || ':e' || d, clock_timestamp(), clock_timestamp(), FALSE,
       jsonb_build_object('relative_path', 'src/f' || d || '.go', 'entity_type', 'Function', 'entity_id', $1 || ':e' || d),
       fact_domain_family('content_entity')
FROM generate_series(1, 500) AS d`, scopeID)
		if i < 10 {
			seedCrossplaneDelta(f, scopeID, []string{"src/f1.go"}, nil)
		}
	}
	f.exec("analyze", "ANALYZE fact_records")
	f.exec("analyze", "ANALYZE scope_generations")
	f.exec("analyze", "ANALYZE ingestion_scopes")

	base, err := factoverlay.DeriveBaseQuery(activefacts.ListActiveCrossplaneXRDFactsQuery, activefacts.CrossplaneXRDDeltaOverlayScopeParam)
	if err != nil {
		t.Fatal(err)
	}
	// The base statement binds candidate base generation ids
	// (deltaOverlayBaseGenerations), not scope ids (#9611): each seeded
	// delta overlays its scope's activated c0 full generation, so the
	// EXPLAIN binds exactly the generation ids production binds.
	baseGenerations := make([]string, 0, 10)
	for i := range 10 {
		baseGenerations = append(baseGenerations, "plan-scope-"+strconv.Itoa(i)+"-full")
	}
	for name, run := range map[string]struct {
		query string
		args  []any
	}{
		"active": {activefacts.ListActiveCrossplaneXRDFactsQuery, []any{nil, "", pgshared.ListFactsByKindPageSize}},
		"base":   {base, []any{nil, "", pgshared.ListFactsByKindPageSize, baseGenerations}},
	} {
		var plan string
		if err := f.database.QueryRowContext(f.ctx, "EXPLAIN (FORMAT JSON) "+run.query, run.args...).Scan(&plan); err != nil {
			t.Fatalf("%s: EXPLAIN: %v", name, err)
		}
		if !strings.Contains(plan, `"Index Name": "`+crossplaneXRDIndexName+`"`) {
			t.Fatalf("%s XRD read does not use %s:\n%s", name, crossplaneXRDIndexName, plan)
		}
		if regexp.MustCompile(`"Node Type": "Seq Scan",[^}]*"Relation Name": "fact_records"`).MatchString(plan) {
			t.Fatalf("%s XRD read sequentially scans fact_records:\n%s", name, plan)
		}
	}
}

// TestCrossplaneCompositionReadsRideTheKeysetIndexLive is the plan-shape
// guard for the composition reader's index posture (#13461). #12922 bars a
// new selective payload-partial index on fact_records, so the reader rides
// the existing scope-generation or partitioned active fact_kind indexes: on
// one scope carrying 50,000 noise content entities beside a handful of
// CrossplaneComposition rows, both the active Composition text and its
// derived delta-base text must prune the partitioned parent to the
// fact_records_code leaf and be served by an existing scope-generation index
// or fact_records_code_active_fact_kind_idx bounding fact_kind, scope_id, and
// generation_id — never a fact_records sequential scan — under EXPLAIN
// (ANALYZE, BUFFERS) with default planner settings (no enable_seqscan=off
// anywhere). The text plans are logged verbatim so the run output itself is
// the plan evidence, including the accepted heap payload filter cost over the
// scope's generation.
func TestCrossplaneCompositionReadsRideTheKeysetIndexLive(t *testing.T) {
	f := openDeltaManifestFixtureWithin(t, 5*time.Minute)
	scopeID := "comp-plan-scope"
	seedCrossplaneFull(f, scopeID)
	f.exec("seed noise entities", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
     source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT $1 || ':e' || d, $1, $1 || '-full', 'content_entity', $1 || ':e' || d,
       'git', $1 || ':e' || d,
       TIMESTAMPTZ '2026-01-01 00:00:00+00' + d * INTERVAL '1 second',
       TIMESTAMPTZ '2026-01-01 00:00:00+00' + d * INTERVAL '1 second', FALSE,
       jsonb_build_object('relative_path', 'src/f' || d || '.go', 'entity_type', 'Function', 'entity_id', $1 || ':e' || d),
       fact_domain_family('content_entity')
FROM generate_series(1, 50000) AS d`, scopeID)
	f.exec("seed composition entities", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
     source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT $1 || ':comp' || d, $1, $1 || '-full', 'content_entity', $1 || ':comp' || d,
       'git', $1 || ':comp' || d,
       TIMESTAMPTZ '2026-01-01 00:00:00+00' + (d * 10000) * INTERVAL '1 second',
       TIMESTAMPTZ '2026-01-01 00:00:00+00' + (d * 10000) * INTERVAL '1 second', FALSE,
       jsonb_build_object('relative_path', 'deploy/comp' || d || '.yaml', 'entity_type', 'CrossplaneComposition', 'entity_id', $1 || ':comp' || d),
       fact_domain_family('content_entity')
FROM generate_series(1, 5) AS d`, scopeID)
	// The production leaf holds every scope's code facts, not just the
	// target scope's: seed ten neighbour scopes with 20,000 noise entities
	// each so the leaf (250k+ rows) dwarfs the target scope's generation,
	// the shape in which a leaf sequential scan is the expensive choice the
	// keyset index exists to avoid.
	for i := range 10 {
		neighbour := "comp-plan-neighbour-" + strconv.Itoa(i)
		seedCrossplaneFull(f, neighbour)
		f.exec("seed neighbour noise "+neighbour, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
     source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT $1 || ':e' || d, $1, $1 || '-full', 'content_entity', $1 || ':e' || d,
       'git', $1 || ':e' || d,
       TIMESTAMPTZ '2026-01-01 00:00:00+00' + d * INTERVAL '1 second',
       TIMESTAMPTZ '2026-01-01 00:00:00+00' + d * INTERVAL '1 second', FALSE,
       jsonb_build_object('relative_path', 'src/f' || d || '.go', 'entity_type', 'Function', 'entity_id', $1 || ':e' || d),
       fact_domain_family('content_entity')
FROM generate_series(1, 20000) AS d`, neighbour)
	}
	f.exec("analyze", "ANALYZE fact_records")
	f.exec("analyze", "ANALYZE scope_generations")
	f.exec("analyze", "ANALYZE ingestion_scopes")

	base, err := factoverlay.DeriveBaseQuery(listActiveCrossplaneCompositionCandidateFactsQuery, crossplaneCompositionDeltaOverlayScopeParam)
	if err != nil {
		t.Fatal(err)
	}
	// prove runs one text for real (exactly the five seeded compositions,
	// so the plan proof is never vacuous), then asserts its
	// EXPLAIN (ANALYZE, BUFFERS) shape. The active text is proven while the
	// full generation is active; the base text is proven after the scope
	// goes delta-active over that same full generation, matching the
	// bindings production passes each text.
	prove := func(name, query string, args []any) {
		t.Helper()
		var found int
		if err := f.database.QueryRowContext(f.ctx, "SELECT count(*) FROM ("+query+") AS proven", args...).Scan(&found); err != nil {
			t.Fatalf("%s: execute: %v", name, err)
		}
		if found != 5 {
			t.Fatalf("%s composition read returned %d rows, want the 5 seeded compositions", name, found)
		}
		var plan string
		if err := f.database.QueryRowContext(f.ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...).Scan(&plan); err != nil {
			t.Fatalf("%s: EXPLAIN: %v", name, err)
		}
		rows, err := f.database.QueryContext(f.ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
		if err != nil {
			t.Fatalf("%s: EXPLAIN text: %v", name, err)
		}
		var textPlan strings.Builder
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("%s: scan EXPLAIN text: %v", name, err)
			}
			textPlan.WriteString(line + "\n")
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("%s: EXPLAIN text rows: %v", name, err)
		}
		_ = rows.Close()
		t.Logf("%s composition plan:\n%s", name, textPlan.String())
		if problem := crossplaneCompositionPlanProblem(t, plan); problem != "" {
			t.Fatalf("%s composition read %s:\n%s", name, problem, textPlan.String())
		}
	}
	prove("active", listActiveCrossplaneCompositionCandidateFactsQuery, []any{scopeID, nil, "", pgshared.ListFactsByKindPageSize})
	seedCrossplaneDelta(f, scopeID, []string{"src/f1.go"}, nil)
	f.exec("analyze", "ANALYZE fact_records")
	f.exec("analyze", "ANALYZE scope_generations")
	f.exec("analyze", "ANALYZE ingestion_scopes")
	prove("base", base, []any{scopeID, nil, "", pgshared.ListFactsByKindPageSize, []string{scopeID + "-full"}})
}

// crossplaneCompositionPlanProblem verifies an EXPLAIN (FORMAT JSON) plan for
// the CrossplaneComposition candidate reader: it must prune strictly to
// fact_records_code, avoid any Seq Scan of a fact_records relation, and seek
// fact_records_code via either an existing scope-generation index or
// fact_records_code_active_fact_kind_idx with fact_kind, scope_id, and
// generation_id bounded in Index Cond.
func crossplaneCompositionPlanProblem(t *testing.T, rawPlan string) string {
	t.Helper()
	var plans []struct {
		Plan map[string]any `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(rawPlan), &plans); err != nil || len(plans) != 1 {
		t.Fatalf("decode composition plan: %v (%d plans)\n%s", err, len(plans), rawPlan)
	}
	sawAcceptedIndex := false
	var problem string
	var walk func(node map[string]any, parentRelation string)
	walk = func(node map[string]any, parentRelation string) {
		if problem != "" {
			return
		}
		nodeType, _ := node["Node Type"].(string)
		relation, _ := node["Relation Name"].(string)
		effectiveRelation := relation
		if effectiveRelation == "" {
			effectiveRelation = parentRelation
		}
		index, _ := node["Index Name"].(string)
		indexCond, _ := node["Index Cond"].(string)
		if nodeType == "Seq Scan" && strings.HasPrefix(relation, "fact_records") {
			problem = "sequentially scans a fact_records relation"
			return
		}
		if strings.HasPrefix(relation, "fact_records") && relation != "fact_records_code" {
			problem = "does not prune to fact_records_code; reached " + relation
			return
		}
		if (nodeType == "Index Scan" || nodeType == "Index Only Scan" || nodeType == "Bitmap Index Scan") &&
			effectiveRelation == "fact_records_code" {
			isScopeGen := strings.HasPrefix(index, "fact_records_code_scope_id_generation_id") ||
				strings.HasPrefix(index, "fact_records_scope_generation")
			isBoundedActiveFactKind := index == "fact_records_code_active_fact_kind_idx" &&
				strings.Contains(indexCond, "fact_kind") &&
				strings.Contains(indexCond, "scope_id") &&
				strings.Contains(indexCond, "generation_id")
			if isScopeGen || isBoundedActiveFactKind {
				sawAcceptedIndex = true
			}
		}
		if children, ok := node["Plans"].([]any); ok {
			for _, child := range children {
				if m, ok := child.(map[string]any); ok {
					walk(m, effectiveRelation)
				}
			}
		}
	}
	walk(plans[0].Plan, "")
	if problem != "" {
		return problem
	}
	if !sawAcceptedIndex {
		return "does not use an existing scope-generation index or fact_kind/scope/generation-bounded fact_records_code_active_fact_kind_idx"
	}
	return ""
}
