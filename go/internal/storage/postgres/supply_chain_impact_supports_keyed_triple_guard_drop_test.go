// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/coordination"
)

var (
	plainSQLIdentPattern = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)
	trailingNullsPattern = regexp.MustCompile(`(?i)\s+NULLS\s+(?:FIRST|LAST)$`)
	trailingDescPattern  = regexp.MustCompile(`(?i)\s+DESC$`)
	trailingAscPattern   = regexp.MustCompile(`(?i)\s+ASC$`)
)

// TestSupplyChainImpactSupportsKeyedTripleGuardIndexRetired pins the #11905
// Option W2a retirement of supply_chain_impact_finding_supports_keyed_triple_guard_idx.
// Migration 366's covering_winner_idx shares the exact five-column identifier
// prefix and covers every output column of the TOP-1, full-sweep, and
// key-presence probes. Dropping the narrower 363 index concurrently eliminates
// the planner tie when visibility-map maintenance lags, while leaving 363
// byte-identical (#7002), TOP-1 SQL unchanged, and the winners contract at v9.
func TestSupplyChainImpactSupportsKeyedTripleGuardIndexRetired(t *testing.T) {
	t.Parallel()

	const (
		retired  = "supply_chain_impact_finding_supports_keyed_triple_guard_idx"
		covering = "supply_chain_impact_finding_supports_covering_winner_idx"
		dropName = "drop_supply_chain_impact_supports_keyed_triple_guard_idx"
		dropPath = "go/internal/storage/postgres/migrations/379_drop_supply_chain_impact_supports_keyed_triple_guard_idx.sql"
	)

	defs := BootstrapDefinitions()
	idx363, idx366, idx379 := -1, -1, -1
	var dropSQL string
	for i, def := range defs {
		switch def.Name {
		case "supply_chain_impact_supports_keyed_triple_guard_idx":
			idx363 = i
		case "supply_chain_impact_supports_covering_winner_idx":
			idx366 = i
		case dropName:
			idx379 = i
			dropSQL = def.SQL
			if def.Path != dropPath {
				t.Fatalf("drop migration path = %q, want %q", def.Path, dropPath)
			}
		}
	}
	if idx379 < 0 {
		t.Fatalf("drop migration %q missing; create %s", dropName, dropPath)
	}
	if idx363 < 0 || idx366 < 0 {
		t.Fatalf("expected migrations 363 (%d) and 366 (%d) in BootstrapDefinitions()", idx363, idx366)
	}
	if idx363 >= idx366 || idx366 >= idx379 {
		t.Fatalf("migration order invalid: 363=%d 366=%d 379=%d, want 363 < 366 < 379",
			idx363, idx366, idx379)
	}

	wantStmt := "DROP INDEX CONCURRENTLY IF EXISTS " + retired + ";"
	stmt := migrationStatement(dropSQL)
	if stmt != wantStmt {
		t.Fatalf("drop migration statement = %q, want exactly %q", stmt, wantStmt)
	}
	if !coordination.IsSoleConcurrentIndexStatement(dropSQL) {
		t.Fatalf("drop migration is not one isolated concurrent-index statement:\n%s", dropSQL)
	}

	// Migration 366's covering_winner_idx is created once and dropped once
	// (#12366: migration 539 retires it after 538 builds the KEV-first v2);
	// the surviving v2 index is created once and never dropped, and its
	// leading five keys must cover the key-presence, TOP-1, and full-sweep
	// probes.
	const coveringV2 = "supply_chain_impact_finding_supports_covering_winner_v2_idx"
	creates, drops := migrationIndexCreateDropCounts()
	if creates[covering] != 1 || drops[covering] != 1 {
		t.Errorf("%s has %d creates and %d drops, want 1 and 1", covering, creates[covering], drops[covering])
	}
	if creates[coveringV2] != 1 || drops[coveringV2] != 0 {
		t.Errorf("%s has %d creates and %d drops, want 1 and 0", coveringV2, creates[coveringV2], drops[coveringV2])
	}
	if creates[retired] != 1 || drops[retired] != 1 {
		t.Errorf("%s has %d creates and %d drops, want 1 and 1", retired, creates[retired], drops[retired])
	}

	ddl366 := keyedIndexStatement(t, "migrations/538_supply_chain_impact_supports_covering_winner_v2_idx.sql")
	top1Probe := winnersTop1NarrowProbeSelect(winnersKeyedBatchIdentsTable)
	if err := keyedProbeCoveredByIndex(buildWinnersKeyedNarrowKeyPresenceSQL, ddl366); err != nil {
		t.Errorf("migration 538 does not cover buildWinnersKeyedNarrowKeyPresenceSQL: %v", err)
	}
	if err := keyedProbeCoveredByIndex(top1Probe, ddl366); err != nil {
		t.Errorf("migration 538 does not cover winnersTop1NarrowProbeSelect: %v", err)
	}

	leading5, err := indexLeadingAscKeyExpressions(ddl366, 5)
	if err != nil {
		t.Fatalf("parse migration 538 leading 5 ASC key expressions: %v", err)
	}
	gotIdentExprs := make([]string, len(winnersFullSweepSupportsIdentExprs))
	for i, expr := range winnersFullSweepSupportsIdentExprs {
		gotIdentExprs[i] = normalizeSupportsExpr(expr)
	}
	if !slices.Equal(gotIdentExprs, leading5) {
		t.Errorf("winnersFullSweepSupportsIdentExprs = %v, want migration 538 leading 5 keys %v", gotIdentExprs, leading5)
	}

	for name, rangeSQL := range map[string]string{
		"winnersFullSweepFirstRangeSQL": winnersFullSweepFirstRangeSQL,
		"winnersFullSweepNextRangeSQL":  winnersFullSweepNextRangeSQL,
	} {
		orderExprs, err := rangeRawOrderByAscExprs(rangeSQL)
		if err != nil {
			t.Errorf("%s: extract range_raw ORDER BY: %v", name, err)
			continue
		}
		if !slices.Equal(orderExprs, leading5) {
			t.Errorf("%s range_raw ORDER BY = %v, want migration 538 leading 5 ASC keys %v", name, orderExprs, leading5)
		}
	}

	// Verify Index Only Scan column coverage: every s.* column referenced by
	// all four probes (including cve_id, which must appear as a plain key or
	// INCLUDE column because Postgres expression keys do not supply base
	// columns for IOS).
	covered366, err := indexCoveredPlainColumns(ddl366)
	if err != nil {
		t.Fatalf("parse migration 538 covered plain columns: %v", err)
	}
	includes366, err := indexIncludeExpressions(ddl366)
	if err != nil {
		t.Fatalf("parse migration 538 INCLUDE columns: %v", err)
	}
	if !slices.Contains(includes366, "cve_id") {
		t.Errorf("migration 538 INCLUDE = %v, must include cve_id for expression-index IOS eligibility", includes366)
	}

	probeSQLs := map[string]string{
		"winnersTop1NarrowProbeSelect":                top1Probe,
		"buildWinnersKeyedNarrowKeyPresenceSQL":       buildWinnersKeyedNarrowKeyPresenceSQL,
		"winnersFullSweepFirstRangeSQL":               winnersFullSweepFirstRangeSQL,
		"winnersFullSweepFirstRangeSQL(range_raw)":    winnersFullSweepCTE(t, winnersFullSweepFirstRangeSQL, "range_raw"),
		"winnersFullSweepFirstRangeSQL(range_copies)": winnersFullSweepCTE(t, winnersFullSweepFirstRangeSQL, "range_copies"),
		"winnersFullSweepNextRangeSQL":                winnersFullSweepNextRangeSQL,
		"winnersFullSweepNextRangeSQL(range_raw)":     winnersFullSweepCTE(t, winnersFullSweepNextRangeSQL, "range_raw"),
		"winnersFullSweepNextRangeSQL(range_copies)":  winnersFullSweepCTE(t, winnersFullSweepNextRangeSQL, "range_copies"),
	}
	for label, sqlText := range probeSQLs {
		refs := referencedSupportsColumns(sqlText)
		if len(refs) == 0 {
			t.Errorf("%s referenced zero s.* columns; parser may be broken", label)
			continue
		}
		if !slices.Contains(refs, "cve_id") {
			t.Errorf("%s referenced columns %v did not include cve_id", label, refs)
		}
		if missing := missingSupportsColumns(sqlText, covered366); len(missing) > 0 {
			t.Errorf("%s references s.* columns not covered by migration 538 key+INCLUDE: %v", label, missing)
		}
	}

	// Option W2a does not edit TOP-1 SQL; v10 (#11943) adds owner_scope_id only.
	if SupplyChainImpactWinnersContractVersion < 9 {
		t.Errorf("SupplyChainImpactWinnersContractVersion = %d, want >= 9", SupplyChainImpactWinnersContractVersion)
	}
}

// TestSupplyChainImpactCoveringIndexCoverageHelpersRejectViolations proves the
// coverage and ORDER BY assertions fail on planted defects (dropped cve_id from
// INCLUDE, uncovered s.payload reference, and DESC sort direction).
func TestSupplyChainImpactCoveringIndexCoverageHelpersRejectViolations(t *testing.T) {
	t.Parallel()

	ddl366 := keyedIndexStatement(t, "migrations/538_supply_chain_impact_supports_covering_winner_v2_idx.sql")
	top1Probe := winnersTop1NarrowProbeSelect(winnersKeyedBatchIdentsTable)

	withoutCVE := strings.Replace(ddl366, ", cve_id)", ")", 1)
	if withoutCVE == ddl366 {
		t.Fatal("failed to remove cve_id from migration 538 INCLUDE")
	}
	coveredNoCVE, err := indexCoveredPlainColumns(withoutCVE)
	if err != nil {
		t.Fatalf("parse mutated DDL: %v", err)
	}
	if missing := missingSupportsColumns(top1Probe, coveredNoCVE); !slices.Equal(missing, []string{"cve_id"}) {
		t.Errorf("dropping cve_id from INCLUDE gave missing = %v, want [cve_id]", missing)
	}

	withoutKEV := strings.Replace(ddl366, "known_exploited DESC, ", "", 1)
	if withoutKEV == ddl366 {
		t.Fatal("failed to remove known_exploited from migration 538 key list")
	}
	coveredNoKEV, err := indexCoveredPlainColumns(withoutKEV)
	if err != nil {
		t.Fatalf("parse KEV-stripped DDL: %v", err)
	}
	if missing := missingSupportsColumns(top1Probe, coveredNoKEV); !slices.Equal(missing, []string{"known_exploited"}) {
		t.Errorf("dropping known_exploited from the key list gave missing = %v, want [known_exploited]", missing)
	}

	covered366, err := indexCoveredPlainColumns(ddl366)
	if err != nil {
		t.Fatalf("parse migration 538 DDL: %v", err)
	}
	uncoveredProbe := strings.Replace(top1Probe, "s.fact_id,", "s.fact_id, s.payload,", 1)
	if uncoveredProbe == top1Probe {
		t.Fatal("failed to plant s.payload into TOP-1 probe")
	}
	if missing := missingSupportsColumns(uncoveredProbe, covered366); !slices.Equal(missing, []string{"payload"}) {
		t.Errorf("planting s.payload gave missing = %v, want [payload]", missing)
	}

	wildcardProbe := strings.Replace(top1Probe, "s.fact_id,", "s.fact_id, s.*,", 1)
	if wildcardProbe == top1Probe {
		t.Fatal("failed to plant s.* wildcard into TOP-1 probe")
	}
	if missing := missingSupportsColumns(wildcardProbe, covered366); !slices.Equal(missing, []string{"*"}) {
		t.Errorf("planting s.* wildcard gave missing = %v, want [*]", missing)
	}

	descRange := strings.Replace(winnersFullSweepFirstRangeSQL, "ORDER BY s.package_id,", "ORDER BY s.package_id DESC,", 1)
	if descRange == winnersFullSweepFirstRangeSQL {
		t.Fatal("failed to plant DESC into range_raw ORDER BY")
	}
	if _, err := rangeRawOrderByAscExprs(descRange); err == nil {
		t.Error("rangeRawOrderByAscExprs accepted DESC in range_raw ORDER BY")
	}
}

// TestSupplyChainImpactCoveringWinnerV2ReplacesV1NetZero pins the #12366
// adjacent net-zero replacement: migration 366 (byte-immutable) < 538 (v2
// build) < 539 (sole concurrent drop of the v1 name, exact text).
func TestSupplyChainImpactCoveringWinnerV2ReplacesV1NetZero(t *testing.T) {
	t.Parallel()

	const (
		v1       = "supply_chain_impact_finding_supports_covering_winner_idx"
		dropName = "drop_supply_chain_impact_supports_covering_winner_idx"
		dropPath = "go/internal/storage/postgres/migrations/539_drop_supply_chain_impact_supports_covering_winner_idx.sql"
	)
	defs := BootstrapDefinitions()
	idx366, idx538, idx539 := -1, -1, -1
	var dropSQL string
	for i, def := range defs {
		switch def.Name {
		case "supply_chain_impact_supports_covering_winner_idx":
			idx366 = i
		case "supply_chain_impact_supports_covering_winner_v2_idx":
			idx538 = i
		case dropName:
			idx539 = i
			dropSQL = def.SQL
			if def.Path != dropPath {
				t.Fatalf("drop migration path = %q, want %q", def.Path, dropPath)
			}
		}
	}
	if idx366 < 0 || idx538 < 0 || idx539 < 0 {
		t.Fatalf("expected migrations 366 (%d), 538 (%d) and 539 (%d)", idx366, idx538, idx539)
	}
	if idx366 >= idx538 || idx538 >= idx539 {
		t.Fatalf("migration order invalid: 366=%d 538=%d 539=%d, want 366 < 538 < 539", idx366, idx538, idx539)
	}
	wantStmt := "DROP INDEX CONCURRENTLY IF EXISTS " + v1 + ";"
	if stmt := migrationStatement(dropSQL); stmt != wantStmt {
		t.Fatalf("drop migration statement = %q, want exactly %q", stmt, wantStmt)
	}
	if !coordination.IsSoleConcurrentIndexStatement(dropSQL) {
		t.Fatalf("drop migration is not one isolated concurrent-index statement:\n%s", dropSQL)
	}
}

func rawIndexKeyParts(ddl string) ([]string, error) {
	open := strings.Index(ddl, " ON ")
	if open < 0 {
		return nil, fmt.Errorf("no ON clause in %q", ddl)
	}
	rest := ddl[open:]
	lp := strings.Index(rest, "(")
	if lp < 0 {
		return nil, fmt.Errorf("no key list in %q", ddl)
	}
	depth, end := 0, -1
	for i := lp; i < len(rest); i++ {
		switch rest[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				end = i
			}
		}
		if end >= 0 {
			break
		}
	}
	if end < 0 {
		return nil, fmt.Errorf("unterminated key list in %q", ddl)
	}
	return splitTopLevel(rest[lp+1 : end]), nil
}

func indexLeadingAscKeyExpressions(ddl string, n int) ([]string, error) {
	parts, err := rawIndexKeyParts(ddl)
	if err != nil {
		return nil, err
	}
	if len(parts) < n {
		return nil, fmt.Errorf("index has %d key expressions, want at least %d", len(parts), n)
	}
	out := make([]string, n)
	for i := range n {
		expr, err := stripAscOrderExpr(parts[i])
		if err != nil {
			return nil, fmt.Errorf("key %d: %w", i+1, err)
		}
		out[i] = normalizeKeyExpr(expr)
	}
	return out, nil
}

func stripAscOrderExpr(part string) (string, error) {
	trimmed := strings.TrimSpace(part)
	if trailingNullsPattern.MatchString(trimmed) {
		return "", fmt.Errorf("unexpected NULLS ordering modifier in %q", trimmed)
	}
	if trailingDescPattern.MatchString(trimmed) {
		return "", fmt.Errorf("expected ASC order, got DESC in %q", trimmed)
	}
	trimmed = trailingAscPattern.ReplaceAllString(trimmed, "")
	return strings.TrimSpace(trimmed), nil
}

func normalizeSupportsExpr(expr string) string {
	return normalizeKeyExpr(keyedProbeSupportsAlias.ReplaceAllString(expr, "$1"))
}

func rangeRawOrderByAscExprs(stmt string) ([]string, error) {
	const head = "range_raw AS MATERIALIZED ("
	start := strings.Index(stmt, head)
	if start < 0 {
		return nil, fmt.Errorf("missing %q", head)
	}
	body := stmt[start+len(head):]
	end := strings.Index(body, "\n),\n")
	if end < 0 {
		return nil, fmt.Errorf("unterminated range_raw CTE")
	}
	body = body[:end]
	orderIdx := strings.Index(body, "ORDER BY ")
	if orderIdx < 0 {
		return nil, fmt.Errorf("range_raw has no ORDER BY")
	}
	tail := body[orderIdx+len("ORDER BY "):]
	limitIdx := strings.Index(tail, "LIMIT ")
	if limitIdx < 0 {
		return nil, fmt.Errorf("range_raw has no LIMIT after ORDER BY")
	}
	parts := splitTopLevel(strings.TrimSpace(tail[:limitIdx]))
	out := make([]string, len(parts))
	for i, part := range parts {
		expr, err := stripAscOrderExpr(part)
		if err != nil {
			return nil, fmt.Errorf("ORDER BY term %d: %w", i+1, err)
		}
		out[i] = normalizeSupportsExpr(expr)
	}
	return out, nil
}

// indexCoveredPlainColumns returns plain column names directly supplied by an
// index for Index Only Scans: plain key columns (excluding expression keys such
// as COALESCE(...), whose base columns Postgres does not supply from the
// expression entry) plus INCLUDE columns.
func indexCoveredPlainColumns(ddl string) (map[string]bool, error) {
	keyParts, err := rawIndexKeyParts(ddl)
	if err != nil {
		return nil, err
	}
	covered := make(map[string]bool)
	for _, part := range keyParts {
		trimmed := strings.TrimSpace(part)
		trimmed = trailingNullsPattern.ReplaceAllString(trimmed, "")
		trimmed = trailingDescPattern.ReplaceAllString(trimmed, "")
		trimmed = trailingAscPattern.ReplaceAllString(trimmed, "")
		norm := normalizeKeyExpr(trimmed)
		if plainSQLIdentPattern.MatchString(norm) {
			covered[norm] = true
		}
	}
	includes, err := indexIncludeExpressions(ddl)
	if err != nil {
		return nil, err
	}
	for _, col := range includes {
		if plainSQLIdentPattern.MatchString(col) {
			covered[col] = true
		}
	}
	return covered, nil
}

func referencedSupportsColumns(sqlText string) []string {
	matches := keyedProbeSupportsAlias.FindAllStringSubmatch(sqlText, -1)
	seen := make(map[string]bool, len(matches))
	var cols []string
	for _, m := range matches {
		if !seen[m[1]] {
			seen[m[1]] = true
			cols = append(cols, m[1])
		}
	}
	slices.Sort(cols)
	return cols
}

var supportsWildcardPattern = regexp.MustCompile(`\bs\.\*`)

func missingSupportsColumns(sqlText string, covered map[string]bool) []string {
	var missing []string
	if supportsWildcardPattern.MatchString(sqlText) {
		missing = append(missing, "*")
	}
	for _, col := range referencedSupportsColumns(sqlText) {
		if !covered[col] {
			missing = append(missing, col)
		}
	}
	return missing
}
