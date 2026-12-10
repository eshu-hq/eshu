// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var placeholderPattern = regexp.MustCompile(`\$(\d+)`)

// TestAggregateCountSingleStatement10970 is the TDD failing test for #10970:
// the count envelope must answer in one Postgres statement (one CTE build,
// one DISTINCT ON sort), not three sequential full-CTE statements.
func TestAggregateCountSingleStatement10970(t *testing.T) {
	t.Parallel()

	if !strings.Contains(AggregateCombinedCountQuery, "canonical_facts") {
		t.Fatalf("combined count query must read canonical_facts")
	}
	for _, needle := range []string{
		"COALESCE(NULLIF(fact.priority_bucket, ''), 'unknown')",
		"COALESCE(NULLIF(fact.severity_bucket, ''), 'none')",
	} {
		if !strings.Contains(AggregateCombinedCountQuery, needle) {
			t.Fatalf("combined count query missing bucket expression %q", needle)
		}
	}
	// The combined shape must keep the positional parameters of the three
	// existing count queries plus the KEV ($27) and reachability ($28) rank
	// filters (Lane 2A, #12259).
	for _, needle := range []string{"$1", "$14", "$20::timestamptz", "$26", "$27", "$28"} {
		if !strings.Contains(AggregateCombinedCountQuery, needle) {
			t.Fatalf("combined count query missing placeholder %q", needle)
		}
	}
	highest := 0
	for _, m := range placeholderPattern.FindAllStringSubmatch(AggregateCombinedCountQuery, -1) {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			t.Fatalf("placeholder $%s is not numeric: %v", m[1], err)
		}
		if n > highest {
			highest = n
		}
	}
	if highest != 28 {
		t.Fatalf("combined count query highest placeholder = $%d, want $28 (26-arg contract plus KEV $27 and reachability $28)", highest)
	}
}

func TestAggregateCombinedCountQueriesIncludeDistinctReposAndPackages(t *testing.T) {
	t.Parallel()

	queries := map[string]string{
		"legacy":     AggregateCombinedCountQuery,
		"supports":   AggregateSupportsCombinedCountQuery,
		"image":      AggregateSupportsImageCombinedCountQuery,
		"winners":    AggregateWinnersCombinedCountQuery,
		"supplement": AggregateSupplementCombinedCountQuery,
	}
	for name, q := range queries {
		for _, want := range []string{"affected_repositories", "affected_packages"} {
			if !strings.Contains(q, want) {
				t.Errorf("%s combined count query missing %q:\n%s", name, want, q)
			}
		}
		highest := 0
		for _, m := range placeholderPattern.FindAllStringSubmatch(q, -1) {
			n, err := strconv.Atoi(m[1])
			if err != nil {
				t.Fatalf("%s placeholder $%s is not numeric: %v", name, m[1], err)
			}
			if n > highest {
				highest = n
			}
		}
		if highest != 28 {
			t.Errorf("%s combined count query highest placeholder = $%d, want $28", name, highest)
		}
	}
}

// TestAggregateWinnersUnscopedCombinedCountQueryIsIndexOnlySafe pins the
// covering-index fast path (#12415): AggregateWinnersUnscopedCombinedCountQuery
// must reference only the eight columns covered by migration 479's partial
// index plus the partial predicate w.winner_scope_id NOT LIKE 'image://derived/%',
// preserve static-winner and suppression semantics, bind only ($1, $2), and
// reject every optional filter field via AggregateFilter.isUnscopedRollup.
func TestAggregateWinnersUnscopedCombinedCountQueryIsIndexOnlySafe(t *testing.T) {
	t.Parallel()

	q := AggregateWinnersUnscopedCombinedCountQuery
	for _, want := range []string{
		"FROM supply_chain_impact_canonical_winners AS w",
		"scanner_image_result_fact_associations",
		"w.winner_scope_id NOT LIKE 'image://derived/%'",
		supplyChainImpactHiddenSuppressionStatesSQL,
		"$1::boolean",
		"$2::timestamptz",
		"affected_repositories",
		"affected_packages",
	} {
		if !strings.Contains(q, want) {
			t.Errorf("unscoped winners count query missing %q:\n%s", want, q)
		}
	}
	for _, forbidden := range []string{
		"w.payload",
		"w.ecosystem",
		"w.cve_id",
		"w.advisory_id",
		"w.subject_digest",
		"w.image_ref",
		"w.detection_profile",
		"w.observed_version",
		"w.match_reason",
		"w.priority_score",
		"w.owner_scope_id",
		"runtime_filter",
	} {
		if strings.Contains(q, forbidden) {
			t.Errorf("unscoped winners count query references unindexed column/CTE %q (breaks Index Only Scan):\n%s", forbidden, q)
		}
	}
	highest := 0
	for _, m := range placeholderPattern.FindAllStringSubmatch(q, -1) {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			t.Fatalf("placeholder $%s is not numeric: %v", m[1], err)
		}
		if n > highest {
			highest = n
		}
	}
	if highest != 2 {
		t.Fatalf("unscoped winners count query highest placeholder = $%d, want $2", highest)
	}

	// Exhaustive reflection guard: every AggregateFilter field other than
	// IncludeSuppressed must disable isUnscopedRollup so a future filter field
	// can never silently take the unscoped fast path.
	if !(AggregateFilter{}).isUnscopedRollup() {
		t.Fatal("zero AggregateFilter must be eligible for unscoped rollup")
	}
	if !(AggregateFilter{IncludeSuppressed: true}).isUnscopedRollup() {
		t.Fatal("AggregateFilter{IncludeSuppressed: true} must be eligible for unscoped rollup")
	}
	ft := reflect.TypeOf(AggregateFilter{})
	for i := range ft.NumField() {
		field := ft.Field(i)
		if field.Name == "IncludeSuppressed" {
			continue
		}
		var f AggregateFilter
		v := reflect.ValueOf(&f).Elem().Field(i)
		switch v.Kind() {
		case reflect.String:
			v.SetString("non-empty")
		case reflect.Int:
			v.SetInt(1)
		case reflect.Bool:
			v.SetBool(true)
		case reflect.Slice:
			v.Set(reflect.ValueOf([]string{"x"}))
		default:
			t.Fatalf("unhandled AggregateFilter field %s kind %s — update this guard and isUnscopedRollup", field.Name, v.Kind())
		}
		if f.isUnscopedRollup() {
			t.Errorf("setting AggregateFilter.%s left isUnscopedRollup() = true, want false", field.Name)
		}
	}
}
