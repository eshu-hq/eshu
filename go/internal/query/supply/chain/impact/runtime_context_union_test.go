// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSelectRuntimeContextQueryIsIndexAnchoredUnion pins the #12445
// production shape: UNION ALL of the scope-closure arm (all four kinds), the
// reducer_ci_cd_run_correlation seek arm on the indexed payload
// repository_id, and one exception arm over the partial exception index.
// Every arm evaluates the byte-identical decoder, grant predicate, and final
// decoded-membership predicate; arms are disjoint prefilters only. The
// per-kind outside arms that scanned every live row of their kind are gone.
func TestSelectRuntimeContextQueryIsIndexAnchoredUnion(t *testing.T) {
	t.Parallel()

	decoder := supplyChainRuntimeRepositoryDecoderJoin(
		"fact.payload",
		"fact.scope_id",
		"runtime_repository",
	)
	if got := strings.Count(SelectRuntimeContextQuery, decoder); got != 3 {
		t.Errorf("decoder join occurrences = %d, want 3 (one per arm, byte-identical)", got)
	}

	const decodedPredicate = "runtime_repository.repository_id = ANY($1::text[])"
	if got := strings.Count(SelectRuntimeContextQuery, decodedPredicate); got != 3 {
		t.Errorf("decoded-membership predicate occurrences = %d, want 3 (one per arm)", got)
	}

	const grantPredicate = `(
          COALESCE(cardinality($2::text[]), 0) = 0
          AND COALESCE(cardinality($3::text[]), 0) = 0
        )
        OR runtime_repository.repository_id = ANY($2::text[])
        OR fact.scope_id = ANY($3::text[])`
	if got := strings.Count(SelectRuntimeContextQuery, grantPredicate); got != 3 {
		t.Errorf("grant predicate occurrences = %d, want 3 (unchanged text, one per arm)", got)
	}

	if got := strings.Count(SelectRuntimeContextQuery, "UNION ALL"); got != 2 {
		t.Errorf("UNION ALL occurrences = %d, want 2 (closure + ci seek + exception)", got)
	}
	if got := strings.Count(SelectRuntimeContextQuery, "scope.scope_id = ANY($4::text[])"); got != 1 {
		t.Errorf("closure prefilter occurrences = %d, want 1 (closure arm only)", got)
	}
	if got := strings.Count(SelectRuntimeContextQuery, "NOT (fact.scope_id = ANY($4::text[]))"); got != 2 {
		t.Errorf("outside-closure prefilter occurrences = %d, want 2 (seek + exception arms)", got)
	}
	if got := strings.Count(SelectRuntimeContextQuery, "OFFSET 0"); got != 2 {
		t.Errorf("OFFSET 0 fences = %d, want 2 (seek + exception arms read fact_records first)", got)
	}

	// The ci seek arm matches the leading key of
	// fact_records_ci_cd_run_correlations_lookup_idx; the exception arm
	// excludes exactly those rows with a NULL-safe IS NOT TRUE so a row with
	// no payload repository_id never falls out of both arms.
	const seek = "fact.payload->>'repository_id' = ANY($1::text[])"
	if got := strings.Count(SelectRuntimeContextQuery, seek); got != 2 {
		t.Errorf("ci seek prefilter occurrences = %d, want 2 (seek arm + exception-arm exclusion)", got)
	}
	if !strings.Contains(SelectRuntimeContextQuery, "OR ("+seek+") IS NOT TRUE") {
		t.Error("exception arm must exclude ci seek rows with a NULL-safe IS NOT TRUE")
	}
	if got := strings.Count(SelectRuntimeContextQuery, "WHERE fact.fact_kind = '"+cicdRunCorrelationFactKind+"'\n"); got != 1 {
		t.Errorf("ci seek kind predicate occurrences = %d, want 1", got)
	}
	if got := strings.Count(SelectRuntimeContextQuery, supplyChainRuntimeContextExceptionPredicate("fact.")); got != 1 {
		t.Errorf("exception predicate occurrences = %d, want 1 (exception arm only)", got)
	}
	if got := strings.Count(SelectRuntimeContextQuery, supplyChainRuntimeContextKindList()); got != 2 {
		t.Errorf("inline kind list occurrences = %d, want 2 (closure + exception arms)", got)
	}
	for _, kind := range []string{WorkloadIdentityFactKindQuery, PlatformMaterializationFactKindQuery, serviceCatalogCorrelationFactKind} {
		if strings.Contains(SelectRuntimeContextQuery, "fact.fact_kind = '"+kind+"'") {
			t.Errorf("per-kind outside arm for %q is back; it scans every live row of the kind", kind)
		}
	}
	if len(RuntimeContextFactKinds) != 4 {
		t.Errorf("RuntimeContextFactKinds = %d kinds, want 4 (closed kind set)", len(RuntimeContextFactKinds))
	}
	if strings.Contains(SelectRuntimeContextQuery, "fact.fact_kind = ANY(") {
		t.Error("query filters kinds by parameter; kinds must be inline literals so the planner can prove kind-partial index predicates")
	}
}

// TestRuntimeContextExceptionPredicateIsParameterFree pins the properties the
// planner needs to prove the partial index from the query arm: no bind
// parameters, no subquery or set-returning function, and an outer COALESCE
// that keeps a NULL result inside the index.
func TestRuntimeContextExceptionPredicateIsParameterFree(t *testing.T) {
	t.Parallel()

	predicate := supplyChainRuntimeContextExceptionPredicate("fact.")
	for _, forbidden := range []string{"$", "SELECT", "jsonb_array_elements", "?"} {
		if strings.Contains(predicate, forbidden) {
			t.Errorf("exception predicate contains %q; index predicates must be immutable, parameter-free, and subquery-free", forbidden)
		}
	}
	if !strings.HasPrefix(predicate, "COALESCE(") || !strings.HasSuffix(predicate, "TRUE)") {
		t.Error("exception predicate must be wrapped in COALESCE(..., TRUE) so a NULL result stays inside the index")
	}
	if bare := supplyChainRuntimeContextExceptionPredicate(""); strings.Contains(bare, "fact.") {
		t.Error("index-side predicate must render bare column names")
	}
	if got, want := strings.Count(predicate, "fact."), strings.Count(supplyChainRuntimeContextExceptionPredicate("x."), "x."); got != want {
		t.Errorf("prefix is not applied uniformly: fact.=%d x.=%d", got, want)
	}
}

// TestRuntimeContextExceptionMigrationMatchesPredicate pins migration 476 to
// the Go-rendered predicate. A shipped migration is immutable, so the query
// arm can never drift from the index predicate without this test failing.
func TestRuntimeContextExceptionMigrationMatchesPredicate(t *testing.T) {
	t.Parallel()

	path := filepath.Join("..", "..", "..", "..", "storage", "postgres", "migrations",
		"476_fact_records_runtime_context_exception_idx.sql")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	normalize := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	want := normalize(`CREATE INDEX CONCURRENTLY IF NOT EXISTS ` + supplyChainRuntimeContextExceptionIndexName + `
    ON fact_records (scope_id, generation_id, fact_id)
    WHERE ` + strings.ReplaceAll(supplyChainRuntimeContextKindList(), "fact.", "") + `
      AND is_tombstone = FALSE
      AND ` + supplyChainRuntimeContextExceptionPredicate("") + `;`)
	var statement []string
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "--") {
			continue
		}
		statement = append(statement, line)
	}
	if got := normalize(strings.Join(statement, "\n")); got != want {
		t.Fatalf("migration 476 statement drifted from supplyChainRuntimeContextExceptionPredicate:\n got: %s\nwant: %s", got, want)
	}
}

// TestSupplyChainRuntimeContextClosureScopes pins the closure derivation the
// scope-closure arm probes and the outside arms exclude: each candidate
// trimmed and raw, plus their git-repository-scope envelope forms,
// deduplicated, space-only blanks dropped. The raw form keeps a tab-padded
// candidate (which the space-only SQL BTRIM can still decode) inside the
// closure.
func TestSupplyChainRuntimeContextClosureScopes(t *testing.T) {
	t.Parallel()

	got := supplyChainRuntimeContextClosureScopes([]string{
		"repository:r_a",
		"  repository:r_b  ",
		"",
		"   ",
		"repository:r_a",
		"repository:r_c\t",
	})
	want := []string{
		"repository:r_a",
		"git-repository-scope:repository:r_a",
		"repository:r_b",
		"git-repository-scope:repository:r_b",
		"  repository:r_b  ",
		"git-repository-scope:  repository:r_b  ",
		"repository:r_c",
		"git-repository-scope:repository:r_c",
		"repository:r_c\t",
		"git-repository-scope:repository:r_c\t",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("closure scopes = %q, want %q", got, want)
	}
	if got := supplyChainRuntimeContextClosureScopes(nil); len(got) != 0 {
		t.Fatalf("nil closure scopes = %v, want empty", got)
	}
}
