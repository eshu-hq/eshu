// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// Seeded pairs for R2 of the arbiter ruling on
// operator.delta_union_completeness.check (#10880): a fact_records read that
// restricts no kind attributes both fact_records tokens only when pinned.

// deltaUnionShape has the shape of deltaUnionActiveFactsQuery
// (storage/postgres/delta_union_completeness.go): it joins fact_records with
// no WHERE and mentions fact_kind only in its SELECT list.
const deltaUnionShape = `
SELECT fr.scope_id,
       fr.generation_id,
       g.status,
       fr.fact_kind,
       CASE WHEN fr.fact_kind IN ('file', 'content_entity', 'parsed_file_data') THEN COALESCE(fr.payload ->> 'relative_path', '')
            WHEN fr.fact_kind = 'content' THEN COALESCE(fr.payload ->> 'content_path', '')
            ELSE '' END,
       (fr.fact_kind = 'content_entity' AND COALESCE(fr.payload ->> 'entity_type', '') IN ('function', 'Function'))
FROM (SELECT unnest($1::text[]) AS scope_id, unnest($2::text[]) AS generation_id) AS wanted
JOIN scope_generations AS g USING (scope_id, generation_id)
JOIN fact_records AS fr USING (scope_id, generation_id)`

const deltaUnionPinFragment = "JOIN fact_records AS fr USING (scope_id, generation_id)"

var deltaUnionPin = audit.NewKindFreeRead(deltaUnionPinFragment, "fr",
	"planted: the completeness check counts rows of every kind")

var deltaUnionArgs = []any{[]string{"s"}, []string{"g"}}

func hasNoKindReason(used audit.Used) bool {
	return slices.ContainsFunc(used.Unresolved, func(reason string) bool {
		return strings.Contains(reason, "no resolvable fact_kind") && strings.Contains(reason, "kindFreeReads")
	})
}

func TestPinnedKindFreeReadAttributesEveryKind(t *testing.T) {
	t.Parallel()
	used := audit.ClassifyWithKindFreeReads([]audit.KindFreeRead{deltaUnionPin}, audit.Statement{SQL: deltaUnionShape, Args: deltaUnionArgs})
	if len(used.Unresolved) != 0 {
		t.Fatalf("GREEN: the pinned kind-free read is unresolved: %v", used.Unresolved)
	}
	for _, declared := range [][]string{
		{audit.StoreGraph},
		{audit.StoreGraph, audit.StoreFactRecordsCollector},
		{audit.StoreGraph, audit.StoreFactRecordsReducer},
	} {
		if got := audit.UndeclaredFor("", declared, used); len(got) == 0 {
			t.Errorf("RED: the pinned kind-free read passed under %v", declared)
		}
	}
	all := []string{audit.StoreGraph, audit.StoreFactRecordsCollector, audit.StoreFactRecordsReducer}
	if got := audit.UndeclaredFor("", all, used); len(got) != 0 {
		t.Errorf("GREEN: the pinned kind-free read failed under %v: %v", all, got)
	}
	for _, token := range []string{audit.StoreFactRecordsCollector, audit.StoreFactRecordsReducer} {
		if !strings.HasSuffix(used.Stores[token], "[no fact_kind restriction: every kind]") {
			t.Errorf("%s evidence %q lacks the every-kind marker", token, used.Stores[token])
		}
	}
}

func TestUnpinnedOrRestrictedKindFreeReadIsNotEveryKind(t *testing.T) {
	t.Parallel()
	all := []string{audit.StoreGraph, audit.StoreFactRecordsCollector, audit.StoreFactRecordsReducer}
	unpinned := audit.ClassifyWithKindFreeReads(nil, audit.Statement{SQL: deltaUnionShape, Args: deltaUnionArgs})
	if !hasNoKindReason(unpinned) || len(audit.UndeclaredFor("", all, unpinned)) == 0 {
		t.Errorf("RED: an unpinned kind-free read passed: stores %v unresolved %v", unpinned.Stores, unpinned.Unresolved)
	}
	pins := []audit.KindFreeRead{deltaUnionPin}
	cast := audit.ClassifyWithKindFreeReads(pins, audit.Statement{SQL: deltaUnionShape + "\nWHERE fr.fact_kind::text = 'x'", Args: deltaUnionArgs})
	if !hasNoKindReason(cast) {
		t.Errorf("RED: a pinned read with a cast kind predicate was read as every kind: stores %v unresolved %v", cast.Stores, cast.Unresolved)
	}
	restricted := audit.ClassifyWithKindFreeReads(pins, audit.Statement{SQL: deltaUnionShape + "\nWHERE fr.fact_kind = 'file'", Args: deltaUnionArgs})
	if got := storeSet(restricted); !slices.Equal(got, []string{audit.StoreFactRecordsCollector}) || len(restricted.Unresolved) != 0 {
		t.Errorf("GREEN: a pinned read restricted to file: stores = %v unresolved = %v, want only %s",
			got, restricted.Unresolved, audit.StoreFactRecordsCollector)
	}
	// The pin matches the statement's SQL, not its comments or literals.
	commented := audit.ClassifyWithKindFreeReads(pins, audit.Statement{
		SQL: "SELECT f.payload FROM fact_records AS f -- " + deltaUnionPinFragment + "\nWHERE f.scope_id = $1", Args: []any{"s"},
	})
	if !hasNoKindReason(commented) {
		t.Errorf("RED: a fragment in a comment applied the pin: stores %v unresolved %v", commented.Stores, commented.Unresolved)
	}
	// A census fragment classifies as before the pins: its projected literals
	// still name kinds and no pin applies.
	census := audit.ClassifyCensusFragment(deltaUnionShape, deltaUnionPin)
	if got := storeSet(census); !slices.Equal(got, []string{audit.StoreFactRecordsCollector}) || len(census.Unresolved) != 0 {
		t.Errorf("census: stores = %v unresolved = %v, want only %s", got, census.Unresolved, audit.StoreFactRecordsCollector)
	}
	bare := audit.ClassifyCensusFragment(`SELECT fr.payload FROM ingestion_scopes AS wanted `+deltaUnionPinFragment, deltaUnionPin)
	if len(bare.Stores) != 0 || !hasNoKindReason(bare) {
		t.Errorf("census: a pinned fragment with no kind was read as every kind: stores %v unresolved %v", bare.Stores, bare.Unresolved)
	}
}

// TestKindCanaryAcceptsOnlyAnExercisedKindFreePin is the canary half: a pinned
// alias passes, an unpinned kindless alias is flagged, and a pin no statement
// exercises fails, also when its statement gained a kind predicate.
func TestKindCanaryAcceptsOnlyAnExercisedKindFreePin(t *testing.T) {
	t.Parallel()
	pins := []audit.KindFreeRead{deltaUnionPin}
	if got := kindCanaryProblems([]canaryStatement{{"pinned", deltaUnionShape, deltaUnionArgs}}, nil, pins); len(got) != 0 {
		t.Errorf("GREEN: the canary rejected the pinned alias: %v", got)
	}
	got := kindCanaryProblems([]canaryStatement{{"unpinned", `SELECT f.payload FROM fact_records AS f WHERE f.scope_id = $1`, []any{"s"}}}, nil, pins)
	if !slices.ContainsFunc(got, func(p string) bool { return strings.Contains(p, `alias "f" has no recognized kind predicate`) }) {
		t.Errorf("RED: the canary accepted an unpinned kindless alias: %v", got)
	}
	if !slices.ContainsFunc(got, func(p string) bool {
		return strings.Contains(p, "kind-free read \"fr\"") && strings.Contains(p, "no longer exercised")
	}) {
		t.Errorf("RED: an unexercised pin passed: %v", got)
	}
	other := kindCanaryProblems([]canaryStatement{{"second alias", deltaUnionShape + "\nJOIN fact_records AS other ON other.fact_id = fr.fact_id", deltaUnionArgs}}, nil, pins)
	if !slices.ContainsFunc(other, func(p string) bool { return strings.Contains(p, `alias "other" has no recognized kind predicate`) }) {
		t.Errorf("RED: the pin accepted a kindless alias it does not name: %v", other)
	}
	// The classifier applies a pin only to a statement with no read kind at
	// all: a sibling alias or a subquery that names a kind keeps fr's read
	// attributed to that kind alone, so the canary must not accept fr there.
	for name, sql := range map[string]string{
		"a sibling alias with its own kind": deltaUnionShape +
			"\nJOIN fact_records AS k ON k.fact_id = fr.fact_id AND k.fact_kind = 'repository'",
		"a subquery with its own kind": deltaUnionShape +
			"\nWHERE fr.scope_id IN (SELECT x.scope_id FROM fact_records x WHERE x.fact_kind = 'repository')",
	} {
		got := kindCanaryProblems([]canaryStatement{{name, sql, deltaUnionArgs}}, nil, pins)
		if !slices.ContainsFunc(got, func(p string) bool { return strings.Contains(p, `alias "fr" has no recognized kind predicate`) }) {
			t.Errorf("RED %s: the canary accepted a pin the classifier did not apply: %v", name, got)
		}
	}
	// A kind value or bind that ends with the every-kind marker must not pass
	// for an applied pin: only the exact every-kind evidence counts.
	spoof := "SELECT fr.payload FROM fact_records fr JOIN fact_records k ON k.fact_id = fr.fact_id AND "
	marker := " [no fact_kind restriction: every kind"
	for name, statement := range map[string]canaryStatement{
		"a kind literal ending with the marker": {
			"literal spoof",
			spoof + "k.fact_kind IN ('reducer_" + marker + "', 'x" + marker + "') WHERE fr.scope_id = $1",
			[]any{"s"},
		},
		"a kind bind ending with the marker": {
			"bind spoof",
			spoof + "k.fact_kind = ANY($2) WHERE fr.scope_id = $1",
			[]any{"s", []string{"reducer_" + marker, "x" + marker}},
		},
	} {
		got := kindCanaryProblems([]canaryStatement{statement}, nil, pins)
		if !slices.ContainsFunc(got, func(p string) bool { return strings.Contains(p, `alias "fr" has no recognized kind predicate`) }) {
			t.Errorf("RED %s: the canary accepted a pin that never applied: %v", name, got)
		}
	}
	restricted := kindCanaryProblems([]canaryStatement{{"restricted", deltaUnionShape + "\nWHERE fr.fact_kind = 'file'", deltaUnionArgs}}, nil, pins)
	if !slices.ContainsFunc(restricted, func(p string) bool { return strings.Contains(p, "no longer exercised") }) {
		t.Errorf("RED: a pin whose statement now restricts a kind did not read as stale: %v", restricted)
	}
}

// TestKindCanaryVerdictCacheKeepsEveryStatement is the seeded pair for the
// canary's verdict cache (one judgement per classifyMemo key, which holds the
// SQL text and the arguments the classifier reads, so AppliedTo sees what
// Classify sees). GREEN: the pinned statement, sent twice, passes and its pin
// counts as exercised. RED: one flagged text under two labels reports both
// labels, not only the label of the statement that filled the cache.
func TestKindCanaryVerdictCacheKeepsEveryStatement(t *testing.T) {
	t.Parallel()
	pins := []audit.KindFreeRead{deltaUnionPin}
	const flagged = `SELECT f.payload FROM fact_records AS f WHERE f.scope_id = $1`
	got := kindCanaryProblems([]canaryStatement{
		{"pinned", deltaUnionShape, deltaUnionArgs},
		{"pinned again", deltaUnionShape, deltaUnionArgs},
		{"first", flagged, []any{"s"}},
		{"second", flagged, []any{"s"}},
	}, nil, pins)
	for _, label := range []string{"first", "second"} {
		if !slices.ContainsFunc(got, func(p string) bool { return strings.HasPrefix(p, label+": fact_records alias \"f\"") }) {
			t.Errorf("RED: the cached verdict dropped the %q statement: %v", label, got)
		}
	}
	if len(got) != 2 {
		t.Errorf("GREEN: want exactly the two flagged statements, got %v", got)
	}
}

// TestKindCanaryCacheRecheckCatchesAStaleVerdict is the seeded pair for the
// canary cache's live re-check. Two statements share one classifyMemo key
// (no kind predicate, so the argument view drops their scope binds) but
// differ in raw arguments. GREEN: a judge that ignores the arguments records
// no mismatch. RED: a judge whose verdict changes with the raw arguments (the
// cached one is stale for the second statement) records one, which TestMain
// fails on.
func TestKindCanaryCacheRecheckCatchesAStaleVerdict(t *testing.T) {
	t.Parallel()
	const text = `SELECT f.payload FROM fact_records AS f WHERE f.scope_id = $1`
	statements := []canaryStatement{{"first", text, []any{"scope:a"}}, {"second", text, []any{"scope:b"}}}
	clean := &classifyCache{}
	kindCanaryProblemsCached(statements, nil, nil, clean, judgeCanaryStatement)
	if got := clean.problems(); len(got) != 0 {
		t.Fatalf("GREEN: an argument-free verdict recorded mismatches: %v", got)
	}
	stale := &classifyCache{}
	byArgs := func(s canaryStatement, _ []kindJoinBack, _ []audit.KindFreeRead) canaryVerdict {
		return canaryVerdict{flagged: []string{fmt.Sprint(s.args...)}}
	}
	kindCanaryProblemsCached(statements, nil, nil, stale, byArgs)
	if got := stale.problems(); len(got) != 1 || !strings.Contains(got[0], "kind canary cache") {
		t.Fatalf("RED: a stale cached verdict recorded %v; want one kind canary cache mismatch", got)
	}
}
