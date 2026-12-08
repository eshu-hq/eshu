// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"regexp"
	"strings"
	"testing"
)

// The writer's in-memory supports upsert casts each payload from text to jsonb
// once per row (#11780). Before, the cast sat in a subquery the planner flattens,
// so every fact.payload reference in the projection re-parsed the payload: about
// 49 parses of a ~1.7 KB payload per row, and the plan inlined (t.payload)::jsonb
// 97 times. These tests pin the cast-once source and the contract re-pin that
// shipping it needed.

// supportsContractBeforeCastOncePin is the version-1 full-list pin before
// #11780 moved the payload cast into the unnest argument: the same statements
// with the in-memory upsert's row source rendered by
// supportRowsSelectSQLCastPerReference.
const supportsContractBeforeCastOncePin = "92e4491996ad9bb6ade8fe83b2049ece3c6ddfd9d208c37bbff927563d5394a6"

// supportRowsSelectSQLCastPerReference renders the in-memory select as it
// shipped before #11780, byte for byte: the payload cast inside a subquery the
// planner flattens, so the cast is inlined into every reference. It is the
// seeded violation of the cast-once guards and the input of the re-pin
// differentials, never a statement the writer runs.
func supportRowsSelectSQLCastPerReference(fillOnly []supplyChainImpactSupportColumn) string {
	return supplyChainImpactSupportsProjectionSQL(fillOnly) + `
FROM (
    SELECT t.fact_id, t.scope_id, t.generation_id, t.source_confidence, t.stable_fact_key,
           t.payload::jsonb AS payload
    FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::text[], $6::text[])
        AS t(fact_id, scope_id, generation_id, source_confidence, stable_fact_key, payload)
) AS fact
ORDER BY fact.fact_id`
}

// ProofSupportRowsUpsertSQL returns the statement the impact writer runs to
// upsert its supports (#10880 PR-C2): arguments $1 fact ids, $2 scope ids,
// $3 generation ids, $4 source confidences, $5 stable fact keys, $6 payloads
// (JSON text), one array element per row. It lives in a _test.go file so no
// binary carries it; the live cast-once proof and the CVE shard writer's
// EXPLAIN proof in the external test package read it here instead of copying
// its text.
func ProofSupportRowsUpsertSQL() string { return upsertSupplyChainImpactSupportRowsSQL }

// ProofSupportRowsUpsertSQLCastPerReference returns the in-memory supports
// upsert as it shipped before #11780 (the payload cast per reference), the
// live proof's seeded violation and its row-set baseline.
func ProofSupportRowsUpsertSQLCastPerReference() string {
	return supplyChainImpactUpsertSupportsStatement(
		supportRowsSelectSQLCastPerReference(supplyChainImpactSupportFillOnlyColumns))
}

// payloadTextCastPattern matches a text-to-jsonb cast of a payload column in
// statement text (t.payload::jsonb, payload::jsonb), the shape the planner
// inlines into every reference once its subquery is flattened.
var payloadTextCastPattern = regexp.MustCompile(`\bpayload::jsonb\b`)

// supportRowsCastViolations returns why selectSQL does not cast the payload
// once per row, or nil when it does: the cast must be the unnest argument's
// array cast, the relation must be the unnest itself (no subquery the planner
// could flatten), and no payload column may be cast on its own.
func supportRowsCastViolations(selectSQL string) []string {
	_, source, ok := strings.Cut(selectSQL, "\nFROM ")
	if !ok {
		return []string{"the statement has no FROM clause"}
	}
	var violations []string
	if n := strings.Count(source, "$6::text[]::jsonb[]"); n != 1 {
		violations = append(violations, "the payload argument is not cast to jsonb[] exactly once in the unnest")
	}
	if !strings.HasPrefix(source, "unnest(") {
		violations = append(violations, "the relation is not the unnest itself: a subquery around it is flattened and inlines the cast")
	}
	if payloadTextCastPattern.MatchString(selectSQL) {
		violations = append(violations, "a payload column is cast to jsonb on its own: the planner inlines that cast into every reference")
	}
	return violations
}

// TestSupportRowsSelectCastsThePayloadOnce is the hermetic cast-once guard with
// its seeded RED: the shipped select passes, and the pre-#11780 select, which
// inlined the cast into every reference, fails on every count.
func TestSupportRowsSelectCastsThePayloadOnce(t *testing.T) {
	t.Parallel()

	if violations := supportRowsCastViolations(supplyChainImpactSupportRowsSelectSQL()); len(violations) != 0 {
		t.Fatalf("the shipped in-memory select re-parses the payload per reference: %v", violations)
	}
	legacy := supportRowsSelectSQLCastPerReference(supplyChainImpactSupportFillOnlyColumns)
	if violations := supportRowsCastViolations(legacy); len(violations) != 3 {
		t.Fatalf("the per-reference cast render reported %v, want all three violations: the guard cannot bite", violations)
	}
	// The upsert the writer runs carries the shipped select, not a copy.
	if !strings.Contains(upsertSupplyChainImpactSupportRowsSQL, supplyChainImpactSupportRowsSelectSQL()) {
		t.Fatal("the writer's upsert does not carry the shipped in-memory select")
	}
}

// TestSupportRowsCastOnceOnlyChangesTheRowSource is the differential that lets
// the version-1 pin be re-pinned instead of bumped for #11780: with the
// in-memory upsert rendered over the per-reference cast source, the shipped
// contract statements hash to the previous full-list pin, so the re-pin changes
// only that row source. The stored rows are unchanged (the live proof
// TestSupplyChainImpactSupportsRowsCastOnceLive compares both statements' rows),
// so no supports backfill is owed.
func TestSupportRowsCastOnceOnlyChangesTheRowSource(t *testing.T) {
	t.Parallel()

	statements := supplyChainImpactSupportsContractStatements()
	last := len(statements) - 1
	if statements[last] != upsertSupplyChainImpactSupportRowsSQL {
		t.Fatal("the last contract statement is not the writer's in-memory upsert")
	}
	legacy := strippedOfOwnerScope()
	legacy[last] = supplyChainImpactUpsertSupportsStatementWith(
		supportRowsSelectSQLCastPerReference(preOwnerScopeFillColumns()), preOwnerScopeFillColumns())
	legacy = stripCanonicalKeyHostDiscriminator(legacy)
	if legacy[last] == statements[last] {
		t.Fatal("the per-reference render equals the shipped upsert: the differential is vacuous")
	}
	if got := supplyChainImpactSupportsContractHashOf(legacy); got != supportsContractBeforeCastOncePin {
		t.Fatalf("the statements with the per-reference row source hash to %s, want the pre-#11780 pin %s: the re-pin changed more than the row source", got, supportsContractBeforeCastOncePin)
	}
	if supplyChainImpactSupportsContractPins[SupplyChainImpactSupportsContractVersion] == supportsContractBeforeCastOncePin {
		t.Fatal("the version-1 pin is still the pre-#11780 hash: the pin was not re-derived")
	}
}
