// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

const (
	packageManifestConsumptionBackfillIndexName      = "fact_records_package_manifest_consumption_backfill_idx"
	packageManifestConsumptionBackfillIndexMigration = "../../migrations/001_baseline.sql"
	packageManifestConsumptionPagePredicateHead      = "WHERE scope_id = $1\n  AND fact_id > $2\n  AND domain_family IN ('code', 'supply_chain')\n  AND "
	packageManifestConsumptionPagePredicateTail      = "\nORDER BY fact_id\n"
)

// derivePackageManifestConsumptionPagePredicate cuts the fact predicate out
// of the shipped page query, so the index contract below is checked against
// the production text and never against a hand-frozen copy.
func derivePackageManifestConsumptionPagePredicate(t *testing.T) string {
	t.Helper()
	query := listPackageManifestConsumptionKeyScopeFactsSQL
	for _, marker := range []string{packageManifestConsumptionPagePredicateHead, packageManifestConsumptionPagePredicateTail} {
		if count := strings.Count(query, marker); count != 1 {
			t.Fatalf("page query holds %d copies of boundary marker %q, want exactly 1", count, marker)
		}
	}
	start := strings.Index(query, packageManifestConsumptionPagePredicateHead) + len(packageManifestConsumptionPagePredicateHead)
	end := strings.Index(query, packageManifestConsumptionPagePredicateTail)
	if end <= start {
		t.Fatalf("page query boundary markers are out of order")
	}
	predicate := query[start:end]
	// Hermetic prefix guard: the derived predicate, put back between its
	// markers, must be a byte-for-byte slice of the production query.
	if !strings.Contains(query, packageManifestConsumptionPagePredicateHead+predicate+packageManifestConsumptionPagePredicateTail) {
		t.Fatalf("derived page predicate does not reassemble into the production query")
	}
	if !strings.HasPrefix(predicate, "(") || !strings.HasSuffix(predicate, ")") {
		t.Fatalf("derived page predicate %q is not one parenthesized group", predicate)
	}
	return predicate
}

// normalizeIndexPredicate collapses pg_dump formatting differences (casts,
// whitespace, redundant parentheses, operator spacing) so the baseline
// index predicate can be compared against the production page-query
// predicate by token sequence. Any added or dropped conjunct changes the
// token stream and fails the comparison.
func normalizeIndexPredicate(predicate string) string {
	normalized := strings.ReplaceAll(predicate, "::text", "")
	normalized = strings.ReplaceAll(normalized, "(", " ")
	normalized = strings.ReplaceAll(normalized, ")", " ")
	normalized = strings.ReplaceAll(normalized, " ->> ", "->>")
	normalized = strings.ReplaceAll(normalized, " -> ", "->")
	normalized = strings.ReplaceAll(normalized, "->> ", "->>")
	normalized = strings.ReplaceAll(normalized, " ->>", "->>")
	normalized = strings.ReplaceAll(normalized, "-> ", "->")
	normalized = strings.ReplaceAll(normalized, " ->", "->")
	normalized = strings.ReplaceAll(normalized, " ,", ",")
	return strings.Join(strings.Fields(normalized), " ")
}

// TestPackageManifestConsumptionBackfillIndexPredicateMatchesPageSQL locks
// the baseline's per-leaf partial-index predicates to the backfill's page
// query. If the two drift, the page silently falls back to the per-page
// heap walk and sort that held a 63k-fact scope's transaction open for over
// an hour (#7663). Restored against 001_baseline.sql after the Wave 2A
// squash retired migration 181: fact_records is LIST-partitioned, so the
// baseline carries one leaf index per domain family the parent index
// prunes to (code and supply_chain leaves), each with the same predicate.
func TestPackageManifestConsumptionBackfillIndexPredicateMatchesPageSQL(t *testing.T) {
	t.Parallel()

	predicate := derivePackageManifestConsumptionPagePredicate(t)
	raw, err := os.ReadFile(packageManifestConsumptionBackfillIndexMigration)
	if err != nil {
		t.Fatalf("read baseline: %v", err)
	}
	want := normalizeIndexPredicate(predicate)
	found := map[string]bool{}
	for _, leaf := range []string{
		packageManifestConsumptionBackfillIndexName + "_code",
		packageManifestConsumptionBackfillIndexName + "_supply_c",
	} {
		stmt := "CREATE INDEX IF NOT EXISTS " + leaf + " ON "
		start := bytes.Index(raw, []byte(stmt))
		if start < 0 {
			t.Errorf("baseline missing leaf index %s", leaf)
			continue
		}
		rest := string(raw)[start:]
		end := strings.Index(rest, ";\n")
		if end < 0 {
			t.Errorf("leaf index %s statement unterminated", leaf)
			continue
		}
		stmtText := rest[:end]
		where := strings.Index(stmtText, " WHERE ")
		if where < 0 {
			t.Errorf("leaf index %s has no predicate", leaf)
			continue
		}
		if got := normalizeIndexPredicate(stmtText[where+len(" WHERE "):]); got != want {
			t.Errorf("leaf index %s predicate drifted from page query:\n got %s\nwant %s", leaf, got, want)
		} else {
			found[leaf] = true
		}
	}
	if len(found) != 2 {
		t.Fatalf("baseline leaf indexes matching page predicate = %d, want 2 (code + supply_chain)", len(found))
	}
}

// TestPackageManifestConsumptionScopeListSharesPagePredicate keeps the
// initial pass's DISTINCT scope walk on the same predicate, so it reads the
// partial index (an index-only scan) instead of every fact above the cursor.
func TestPackageManifestConsumptionScopeListSharesPagePredicate(t *testing.T) {
	t.Parallel()

	predicate := derivePackageManifestConsumptionPagePredicate(t)
	want := "WHERE scope_id > $1\n  AND domain_family IN ('code', 'supply_chain')\n  AND " + predicate + "\nORDER BY scope_id\n"
	if !containsSQLForTest(listPackageManifestConsumptionKeyScopesSQL, want) {
		t.Fatalf("scope-list query no longer shares the page predicate; want it to contain:\n%s", want)
	}
}

// TestPackageManifestConsumptionBackfillQueriesPruneByDomainFamily locks both
// package-manifest consumption backfill fact_records reads to bare-literal
// domain_family partition pruning derived from facts.DomainFamilyForFactKind
// (#13160).
func TestPackageManifestConsumptionBackfillQueriesPruneByDomainFamily(t *testing.T) {
	t.Parallel()

	contentFamily, err := facts.DomainFamilyForFactKind("content_entity")
	if err != nil {
		t.Fatalf("DomainFamilyForFactKind(content_entity): %v", err)
	}
	registryFamily, err := facts.DomainFamilyForFactKind("package_registry.package")
	if err != nil {
		t.Fatalf("DomainFamilyForFactKind(package_registry.package): %v", err)
	}
	wantClause := "AND domain_family IN ('" + contentFamily + "', '" + registryFamily + "')"
	if wantClause != "AND domain_family IN ('code', 'supply_chain')" {
		t.Fatalf("derived domain_family clause = %q, want %q", wantClause, "AND domain_family IN ('code', 'supply_chain')")
	}
	for _, tc := range []struct {
		name  string
		query string
	}{
		{name: "listPackageManifestConsumptionKeyScopesSQL", query: listPackageManifestConsumptionKeyScopesSQL},
		{name: "listPackageManifestConsumptionKeyScopeFactsSQL", query: listPackageManifestConsumptionKeyScopeFactsSQL},
	} {
		if !strings.Contains(tc.query, wantClause) {
			t.Errorf("%s missing %q", tc.name, wantClause)
		}
		if strings.Contains(tc.query, "domain_family IS NULL") {
			t.Errorf("%s must not include redundant domain_family IS NULL clause", tc.name)
		}
		if strings.Contains(tc.query, "domain_family = ANY") {
			t.Errorf("%s must use bare string literals IN (...), not = ANY(...)", tc.name)
		}
	}
}
