// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/query/support"
	linksfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links"
)

// Seeded pairs for fact_kind in a projection (#11212 lane 0d). A fact_kind
// passed to a function, or compared with LIKE, in a SELECT list, an ORDER BY or
// GROUP BY item, an aggregate FILTER, or a CASE there, shapes an output column
// and selects no rows, so the read's kinds come from its row predicates alone.
// The same expression in a WHERE, ON, or HAVING clause still fails closed.

// semanticEvidenceShape is the statement shape buildSemanticEvidenceSQL issues
// (query/semantic_evidence_read_model.go): jsonb_build_object projects the kind.
const semanticEvidenceShape = `
SELECT jsonb_build_object(
    'fact_id', fact_records.fact_id,
    'fact_kind', fact_records.fact_kind,
    'payload', fact_records.payload
) AS payload
FROM fact_records
WHERE fact_records.fact_kind = 'semantic_code_hint' AND fact_records.is_tombstone = FALSE
ORDER BY fact_records.observed_at DESC, fact_records.fact_id DESC
LIMIT $1 OFFSET $2`

// sourceOnlyShape is the statement shape buildServiceStoryTargetSupportSourceOnlySQL
// issues (query/service_story_target_support_source_only.go): aggregate FILTER
// clauses count kinds by LIKE over rows the bind kinds already selected.
const sourceOnlyShape = `
SELECT
    COUNT(*) AS support_source_only_count,
    COUNT(*) FILTER (WHERE fact.fact_kind LIKE 'work_item.%') AS work_item_source_only_count,
    COUNT(*) FILTER (WHERE fact.fact_kind LIKE 'incident_routing.%') AS incident_routing_source_only_count
FROM fact_records AS fact
WHERE fact.fact_kind = ANY($1::text[]) AND fact.is_tombstone = FALSE`

func TestFactKindInAProjectionSelectsNoRows(t *testing.T) {
	t.Parallel()
	routing, routingArgs := support.IncidentRoutingSQL("repository:r", 10)
	collector := []string{audit.StoreFactRecordsCollector}
	cases := map[string]struct {
		statement audit.Statement
		want      []string
	}{
		"jsonb_build_object projection": {audit.Statement{SQL: semanticEvidenceShape, Args: []any{51, 0}}, collector},
		// The routing read also reads the reducer's incident correlation kind.
		"production incident routing read": {
			audit.Statement{SQL: routing, Args: routingArgs},
			[]string{audit.StoreFactRecordsCollector, audit.StoreFactRecordsReducer},
		},
		"aggregate FILTER with LIKE": {
			audit.Statement{SQL: sourceOnlyShape, Args: []any{[]string{"work_item.external_link"}}}, collector,
		},
		"MIN and COALESCE in a select list": {audit.Statement{SQL: `SELECT MIN(fact_kind) AS k, COALESCE(a.fact_kind, b.fact_kind) AS c
			FROM fact_records a, fact_records b WHERE a.fact_kind = 'file' AND b.fact_kind = 'file'`}, collector},
		"CASE with LIKE in a select list": {audit.Statement{SQL: `SELECT CASE WHEN fact_kind LIKE 'reducer\_%' THEN 'r' ELSE 'c' END AS k
			FROM fact_records WHERE fact_kind = 'file'`}, collector},
		"function in ORDER BY and GROUP BY": {audit.Statement{SQL: `SELECT count(*) FROM fact_records WHERE fact_kind = 'file'
			GROUP BY lower(fact_kind) ORDER BY upper(fact_kind)`}, collector},
		"string_agg ordered by the kind": {audit.Statement{SQL: `SELECT string_agg(fact_kind, ',' ORDER BY fact_kind)
			FROM fact_records WHERE fact_kind = 'file'`}, collector},
		"projection inside a CTE body": {audit.Statement{SQL: `WITH k AS (SELECT jsonb_build_object('fact_kind', f.fact_kind) AS j
			FROM fact_records f WHERE f.fact_kind = 'file') SELECT j FROM k`}, collector},
		"CASE with boolean words in a select list": {audit.Statement{SQL: `SELECT CASE WHEN scope_id IS NULL AND is_tombstone
			THEN lower(fact_kind) ELSE '' END AS k FROM fact_records WHERE fact_kind = 'file'`}, collector},
		"a select list item after a CASE": {audit.Statement{SQL: `SELECT CASE WHEN scope_id IS NULL THEN 1 END AS n,
			coalesce(fact_kind, '') AS k FROM fact_records WHERE fact_kind = 'file'`}, collector},
		"a function in an aggregate FILTER": {audit.Statement{SQL: `SELECT count(*) FILTER (WHERE lower(fact_kind) = 'x')
			FROM fact_records WHERE fact_kind = 'file'`}, collector},
		// A FILTER counts rows the read already selected; its LIKE adds no kind.
		"aggregate FILTER with a reducer LIKE": {audit.Statement{SQL: `SELECT count(*) FILTER (WHERE fact_kind LIKE 'reducer\_%')
			FROM fact_records WHERE fact_kind = 'file'`}, collector},
		"NOT LIKE in a select list": {audit.Statement{SQL: `SELECT CASE WHEN fact_kind NOT LIKE 'red%' THEN 1 END AS n
			FROM fact_records WHERE fact_kind = 'file'`}, collector},
		"window ORDER BY the kind in a select list": {audit.Statement{SQL: `SELECT row_number() OVER (ORDER BY lower(fact_kind))
			FROM fact_records WHERE fact_kind = 'file'`}, collector},
	}
	for name, tc := range cases {
		used := audit.Classify(tc.statement)
		if len(used.Unresolved) != 0 {
			t.Errorf("RED %s: a projected fact_kind was reported as selecting kinds: %v", name, used.Unresolved)
			continue
		}
		if got := audit.Undeclared(nil, used); len(got) == 0 {
			t.Errorf("RED %s: an empty declaration passed: %v", name, used.Stores)
		}
		if got := storeSet(used); !slices.Equal(got, tc.want) {
			t.Errorf("GREEN %s: stores = %v, want %v", name, got, tc.want)
		}
	}
}

func TestFactKindInARowPredicateStillFailsClosed(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"function in WHERE":              `SELECT 1 FROM fact_records WHERE fact_kind = 'file' OR starts_with(fact_kind, 'reducer_')`,
		"function in ON":                 `SELECT 1 FROM ingestion_scopes s JOIN fact_records f ON lower(f.fact_kind) = s.scope_id WHERE f.fact_kind = 'file'`,
		"function in HAVING":             `SELECT 1 FROM fact_records WHERE fact_kind = 'file' GROUP BY scope_id HAVING bool_or(lower(fact_kind) = 'x')`,
		"CASE in WHERE":                  `SELECT 1 FROM fact_records WHERE fact_kind = 'file' OR CASE WHEN fact_kind ILIKE 'reducer%' THEN TRUE END`,
		"ILIKE in WHERE":                 `SELECT 1 FROM fact_records WHERE fact_kind = 'file' OR fact_kind ILIKE 'REDUCER\_%'`,
		"function in a subquery's WHERE": `SELECT (SELECT count(*) FROM fact_records WHERE lower(fact_kind) = 'x') FROM fact_records WHERE fact_kind = 'file'`,
	}
	for name, sql := range cases {
		used := audit.Classify(audit.Statement{SQL: sql})
		if !slices.ContainsFunc(used.Unresolved, func(reason string) bool { return strings.Contains(reason, "fact_kind") }) {
			t.Errorf("RED %s: a kind predicate the classifier cannot name passed: stores %v unresolved %v", name, used.Stores, used.Unresolved)
		}
	}
}

// TestChangedSinceExclusionResolvesToCollectorKinds is the seeded pair for the
// changed-since read (storage/postgres/changed_since_sql.go): every scan keeps
// reducer-derived rows out with ExcludeReducerDerivedKinds, a NOT LIKE that
// selects exactly the collector kinds of the closed registry.
func TestChangedSinceExclusionResolvesToCollectorKinds(t *testing.T) {
	t.Parallel()
	sql := `WITH prior_keys AS (
    SELECT CASE WHEN fact_kind = 'file' THEN 'files' ELSE 'facts' END AS fact_category,
        stable_fact_key, MIN(fact_kind) AS fact_kind,
        MIN(sha256(convert_to((` + linksfreshnessstore.PayloadDigestInput + `)::text, 'UTF8'))) AS single_payload_hash
    FROM fact_records
    WHERE scope_id = $1 AND generation_id = $2 AND is_tombstone = FALSE
      AND ` + linksfreshnessstore.ExcludeReducerDerivedKinds + `
    GROUP BY fact_category, stable_fact_key
)
SELECT COALESCE(prior.fact_kind, '') AS fact_kind FROM prior_keys AS prior`
	used := audit.Classify(audit.Statement{SQL: sql, Args: []any{"s", "g"}})
	if len(used.Unresolved) != 0 {
		t.Fatalf("RED: the changed-since exclusion was reported unresolved: %v", used.Unresolved)
	}
	if got, want := storeSet(used), []string{audit.StoreFactRecordsCollector}; !slices.Equal(got, want) {
		t.Fatalf("stores = %v, want %v", got, want)
	}
	if got := audit.Undeclared([]string{audit.StoreFactRecordsReducer}, used); len(got) == 0 {
		t.Fatal("RED: a reducer-only declaration passed the collector exclusion")
	}
	// The production tombstone probe of the changed-since link reader.
	probe := audit.Classify(audit.Statement{SQL: linksfreshnessstore.ReadTombstoneProbeQuery, Args: []any{"s", "g", []string{"k"}}})
	if got, want := storeSet(probe), []string{audit.StoreFactRecordsCollector}; !slices.Equal(got, want) || len(probe.Unresolved) != 0 {
		t.Fatalf("tombstone probe: stores = %v unresolved = %v, want only %v", got, probe.Unresolved, want)
	}
}
