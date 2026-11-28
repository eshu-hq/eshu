// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import "strings"

// Batch range statement of the bounded full winners resweep (#11119, ruling
// decisions 2 and 3). The range read is the probe: one statement reads the
// next $1 supports_keyed_triple_guard_idx entries after the cursor ($2..$6),
// trims the last identifier when the budget cut through it, and stages the
// batch for the shipped active-facts, operator, rank and apply statements:
//
//   - every copy of every kept identifier into winners_keyed_narrow (the
//     probe output the chunk active-facts build reads), so no second probe
//     re-reads the index;
//   - the kept identifiers plus the stored winners' identifiers in the same
//     interval into winners_keyed_idents, so the apply deletes a stored-only
//     key (tombstoned facts, a rotated canonical key, an orphan) in the batch
//     whose interval holds it;
//   - and it drains the kind='fact' dirty-log and staging marks in the same
//     interval.
//
// The drains share the range read's snapshot because they are data-modifying
// CTEs of the same statement: a mark the drain sees was committed with its
// change, so the range read sees that change too. A mark committed after the
// statement stays queued and caps the final stamp. Scope marks are never
// drained here; they stay with the keyed ticks (#11119 criteria).
//
// Interval rules, the audit sweep's (supply_chain_impact_winners_audit_range.go):
// a cut only at an identifier edge; an identifier with $1 or more copies runs
// alone and whole (oversize); the first range has no lower bound; the last
// range (fewer than $1 entries) has no upper bound on the stored arm or the
// drains, because stored winners and marks can sort after every support.
//
// It runs only while the supports-ready gate is open: then the supports
// plain identifier columns are NOT NULL (migration 338 stores a missing key
// and a JSON null as ''), equal the payload-derived coalesced identifier, and
// the cursor never holds a NULL component. The closed-gate key space is not
// built here (see the #11119 handoff).

// winnersFullSweepSupportsIdentExprs are the five triple-guard index key
// expressions over alias s, byte-identical to migration 363 so the row
// comparison and the ORDER BY are index conditions and index order.
var winnersFullSweepSupportsIdentExprs = []string{
	`s.package_id`,
	`s.repository_id`,
	`s.subject_digest`,
	`COALESCE(NULLIF(s.cve_id, ''), NULLIF(s.advisory_id, ''), '')`,
	`s.advisory_id`,
}

// winnersFullSweepMarkIdentExprs are the identifier columns of a dirty-log
// or staging fact mark (alias d); fact marks hold all five NOT NULL
// (migrations 272 and 309).
var winnersFullSweepMarkIdentExprs = []string{"d.package_id", "d.repository_id", "d.subject_digest", "d.c0", "d.advisory_id"}

// winnersFullSweepStoredIdentExprs are the stored winners' identifiers
// (alias w), the same tuple the keyed apply matches.
var winnersFullSweepStoredIdentExprs = []string{
	"w.package_id", "w.repository_id", "w.subject_digest", winnersStoredIdentC0("w"), "w.advisory_id",
}

// winnersFullSweepInterval renders the (lo, hi] predicate over exprs: no
// lower bound on the first range, and no upper bound on the last.
func winnersFullSweepInterval(exprs []string, first bool) string {
	row := winnersAuditRangeRow(exprs)
	out := ""
	if !first {
		out = row + " > " + winnersAuditRangeRow(winnersAuditRangeCursorParams) + "\n      AND "
	}
	return out + "((SELECT is_last FROM range_bounds) OR " + row + " <= " +
		winnersAuditRangeRow(winnersAuditRangeBoundSubselects()) + ")"
}

// renderWinnersFullSweepRangeSQL renders the batch range statement. first
// renders the sweep's opening range, which has no lower bound and takes
// only $1. It returns one row: entries read, is_last, oversize, the new
// cursor (hi_*), copies staged, identifiers staged, and marks drained.
func renderWinnersFullSweepRangeSQL(first bool) string {
	factRow := winnersAuditRangeRow(winnersFullSweepSupportsIdentExprs)
	factLower := ""
	if !first {
		factLower = "\n    WHERE " + factRow + " > " + winnersAuditRangeRow(winnersAuditRangeCursorParams)
	}
	identCols := winnersAuditRangeIdentColumns
	rawIdent := winnersAuditRangeRow(winnersAuditRangePrefixed("r.", identCols))
	tailIdent := winnersAuditRangeRow(winnersAuditRangePrefixed("t.", identCols))
	boundRow := winnersAuditRangeRow(winnersAuditRangeBoundSubselects())

	identSelect := make([]string, len(winnersFullSweepSupportsIdentExprs))
	oversizeMatch := make([]string, len(winnersFullSweepSupportsIdentExprs))
	for i, expr := range winnersFullSweepSupportsIdentExprs {
		identSelect[i] = expr + " AS " + identCols[i]
		oversizeMatch[i] = expr + " = " + winnersAuditRangeBoundSubselects()[i]
	}
	hiSelect := make([]string, len(identCols))
	for i, column := range identCols {
		hiSelect[i] = "CASE WHEN b.present THEN b." + column + " ELSE t." + column + " END AS " + winnersAuditRangeBoundColumns[i]
	}
	cols := strings.Join(identCols, ", ")
	drain := func(name, table string) string {
		return name + ` AS (
    DELETE FROM ` + table + ` AS d
    WHERE d.kind = 'fact'
      AND ` + winnersFullSweepInterval(winnersFullSweepMarkIdentExprs, first) + `
    RETURNING 1
)`
	}

	return `WITH range_raw AS MATERIALIZED (
    SELECT s.fact_id, s.scope_id, s.generation_id,
        ` + strings.Join(identSelect, ",\n        ") + `
    FROM supply_chain_impact_finding_supports AS s` + factLower + `
    ORDER BY ` + strings.Join(winnersFullSweepSupportsIdentExprs, ", ") + `
    LIMIT $1
),
range_tail AS MATERIALIZED (
    SELECT ` + cols + ` FROM range_raw
    ORDER BY ` + winnersAuditRangeOrder(identCols, " DESC") + `
    LIMIT 1
),
range_below_tail AS MATERIALIZED (
    SELECT TRUE AS present, ` + strings.Join(winnersAuditRangePrefixed("r.", identCols), ", ") + `
    FROM range_raw AS r, range_tail AS t
    WHERE ` + rawIdent + ` < ` + tailIdent + `
    ORDER BY ` + winnersAuditRangeOrder(winnersAuditRangePrefixed("r.", identCols), " DESC") + `
    LIMIT 1
),
range_bounds AS MATERIALIZED (
    SELECT c.n,
        c.n < $1 AS is_last,
        (c.n >= $1 AND b.present IS NULL) AS oversize,
        ` + strings.Join(hiSelect, ",\n        ") + `
    FROM (SELECT count(*) AS n FROM range_raw) AS c
    LEFT JOIN range_tail AS t ON TRUE
    LEFT JOIN range_below_tail AS b ON TRUE
),
range_copies AS MATERIALIZED (
    SELECT r.fact_id, r.scope_id, r.generation_id, ` + strings.Join(winnersAuditRangePrefixed("r.", identCols), ", ") + `
    FROM range_raw AS r
    WHERE (SELECT NOT oversize FROM range_bounds)
      AND ((SELECT is_last FROM range_bounds) OR ` + rawIdent + ` <= ` + boundRow + `)
    UNION ALL
    SELECT s.fact_id, s.scope_id, s.generation_id,
        ` + strings.Join(identSelect, ",\n        ") + `
    FROM supply_chain_impact_finding_supports AS s
    WHERE (SELECT oversize FROM range_bounds)
      AND ` + strings.Join(oversizeMatch, "\n      AND ") + `
),
` + drain("drained_log", "supply_chain_impact_winners_dirty_log") + `,
` + drain("drained_staging", winnersStagingTable) + `,
staged_narrow AS (
    INSERT INTO ` + winnersKeyedNarrowTable + ` (fact_id, scope_id, generation_id)
    SELECT fact_id, scope_id, generation_id FROM range_copies
    RETURNING 1
),
staged_idents AS (
    INSERT INTO ` + winnersKeyedIdentsTable + ` (package_id, repository_id, subject_digest, c0, advisory_id)
    SELECT ` + cols + ` FROM range_copies
    UNION
    SELECT ` + strings.Join(winnersFullSweepStoredIdentExprs, ", ") + `
    FROM supply_chain_impact_canonical_winners AS w
    WHERE ` + winnersFullSweepInterval(winnersFullSweepStoredIdentExprs, first) + `
    RETURNING 1
)
SELECT b.n, b.is_last, b.oversize, ` + strings.Join(winnersAuditRangePrefixed("b.", winnersAuditRangeBoundColumns), ", ") + `,
    (SELECT count(*) FROM staged_narrow),
    (SELECT count(*) FROM staged_idents),
    (SELECT count(*) FROM drained_log) + (SELECT count(*) FROM drained_staging)
FROM range_bounds AS b`
}

// winnersFullSweepFirstRangeSQL and winnersFullSweepNextRangeSQL are the
// rendered batch range statements (opening range and every later one).
var (
	winnersFullSweepFirstRangeSQL = renderWinnersFullSweepRangeSQL(true)
	winnersFullSweepNextRangeSQL  = renderWinnersFullSweepRangeSQL(false)
)
