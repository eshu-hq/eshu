// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"fmt"
	"strings"
)

// Batch range statement of the bounded full winners resweep (#11119, ruling
// decisions 2 and 3). The range read is the probe: one statement reads the
// next $1 covering_winner_idx (migration 366) entries after the cursor ($2..$6),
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
//   - and it drains the kind='fact' dirty-log marks in the same interval,
//     through the fact-key unique index (migration 305), with
//     winnersDirtyTallyCTEs, so the NVD baseline trip tally counts the
//     drained marks as every other drain does (round-3 ruling decision 4),
//     and returns the drained marks (dirty_version sums) in total and by
//     capture source.
//
// Staging is not drained here (#11119 proof M5): staging has no identifier
// index, so an interval delete is a full scan per batch that grows with the
// queue. The batch transaction folds staging into the dirty log through the
// shipped bounded collapse first (collapseWinnersStaging), in an earlier
// statement of the same transaction, so a folded mark is visible to this
// statement's dirty-log drain.
//
// The drain shares the range read's snapshot because it is a data-modifying
// CTE of the same statement: a mark the drain sees was committed with its
// change (capture stages the mark in the changing transaction), so the range
// read sees that change too. A mark committed after the statement stays
// queued and caps the final stamp. Scope marks are never drained here: the
// start records them and the final transaction drains the recorded ones
// (supply_chain_impact_winners_full_sweep_marks.go). The one-snapshot argument
// needs every dirty-log writer to hold the resweep advisory lock, which the
// batch holds (see supply_chain_impact_winners_full_sweep_driver.go).
//
// Interval rules: a cut only at an identifier edge; an identifier with $1 or
// more copies runs alone and whole (oversize); the first range has no lower
// bound; the last range (fewer than $1 entries) has no upper bound on the
// stored arm or the drain, because stored winners and marks can sort after
// every support.
//
// The open-last-range choice is split into two arms, one gated on is_last and
// one on NOT is_last (#11119 review P2-2). Each gate is a one-time InitPlan
// filter, so the row comparisons stay index bounds; an OR of the gate and the
// upper bound would turn the upper bound into a filter and scan from the
// cursor to the end of the index on every batch.
//
// It runs only while the supports-ready gate is open: then the supports
// plain identifier columns are NOT NULL (migration 338 stores a missing key
// and a JSON null as ''), equal the payload-derived coalesced identifier, and
// the cursor never holds a NULL component. The closed-gate key space is not
// built here; the sweep refuses to start while the gate is closed.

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
// fact mark (alias d); fact marks hold all five NOT NULL (migration 272), in
// the fact-key unique index order (migration 305).
var winnersFullSweepMarkIdentExprs = []string{"d.package_id", "d.repository_id", "d.subject_digest", "d.c0", "d.advisory_id"}

// winnersFullSweepStoredIdentExprs are the stored winners' identifiers
// (alias w), the same tuple the keyed apply matches.
var winnersFullSweepStoredIdentExprs = []string{
	"w.package_id", "w.repository_id", "w.subject_digest", winnersStoredIdentC0("w"), "w.advisory_id",
}

// winnersFullSweepLastGate and winnersFullSweepMidGate are the one-time
// filters that pick the open last range or the closed (lo, hi] range.
const (
	winnersFullSweepLastGate = "(SELECT is_last FROM range_bounds)"
	winnersFullSweepMidGate  = "(SELECT NOT is_last FROM range_bounds)"
)

// winnersFullSweepIdent is one identifier in keyed index order: the sweep
// cursor, or a range's new cursor. The fields compare in SQL only, never in
// Go, so the database collation decides the order on both sides.
type winnersFullSweepIdent struct {
	PackageID     string
	RepositoryID  string
	SubjectDigest string
	C0            string
	AdvisoryID    string
}

func (i winnersFullSweepIdent) args() []any {
	return []any{i.PackageID, i.RepositoryID, i.SubjectDigest, i.C0, i.AdvisoryID}
}

// winnersFullSweepCursorArgs renders a cursor as five text arguments, all NULL
// for a nil cursor.
func winnersFullSweepCursorArgs(c *winnersFullSweepIdent) []any {
	if c == nil {
		return []any{nil, nil, nil, nil, nil}
	}
	return c.args()
}

// winnersFullSweepIdentColumns name the identifier columns the range CTEs
// carry, in key order.
var winnersFullSweepIdentColumns = []string{"i_package_id", "i_repository_id", "i_subject_digest", "i_c0", "i_advisory_id"}

// winnersFullSweepBoundColumns name the new-cursor columns of range_bounds.
var winnersFullSweepBoundColumns = []string{"hi_package_id", "hi_repository_id", "hi_subject_digest", "hi_c0", "hi_advisory_id"}

// winnersFullSweepCursorParams are the cursor parameters $2..$6; $1 is the
// row budget in both variants.
var winnersFullSweepCursorParams = []string{"$2::text", "$3::text", "$4::text", "$5::text", "$6::text"}

func winnersFullSweepPrefixed(prefix string, columns []string) []string {
	out := make([]string, len(columns))
	for i, column := range columns {
		out[i] = fmt.Sprintf("%s%s", prefix, column)
	}
	return out
}

func winnersFullSweepRow(exprs []string) string {
	return "ROW(" + strings.Join(exprs, ", ") + ")"
}

func winnersFullSweepOrder(exprs []string, direction string) string {
	out := make([]string, len(exprs))
	for i, expr := range exprs {
		out[i] = fmt.Sprintf("%s%s", expr, direction)
	}
	return strings.Join(out, ", ")
}

// winnersFullSweepBoundSubselects read the new cursor from range_bounds as
// InitPlan parameters, so they can be index conditions.
func winnersFullSweepBoundSubselects() []string {
	out := make([]string, len(winnersFullSweepBoundColumns))
	for i, column := range winnersFullSweepBoundColumns {
		out[i] = "(SELECT " + column + " FROM range_bounds)"
	}
	return out
}

// winnersFullSweepIntervalArms renders the two predicates over exprs: the
// closed (lo, hi] arm gated on NOT is_last, and the open (lo, +inf) arm gated
// on is_last. The first range has no lower bound.
func winnersFullSweepIntervalArms(exprs []string, first bool) (mid, last string) {
	row := winnersFullSweepRow(exprs)
	lower := ""
	if !first {
		lower = "\n      AND " + row + " > " + winnersFullSweepRow(winnersFullSweepCursorParams)
	}
	mid = winnersFullSweepMidGate + lower + "\n      AND " + row + " <= " +
		winnersFullSweepRow(winnersFullSweepBoundSubselects())
	last = winnersFullSweepLastGate + lower
	return mid, last
}

// renderWinnersFullSweepRangeSQL renders the batch range statement. first
// renders the sweep's opening range, which has no lower bound and takes
// only $1. It returns one row: entries read, is_last, oversize, the new
// cursor (hi_*), copies staged, identifiers staged, marks drained, and the
// drained marks by capture source as jsonb text.
func renderWinnersFullSweepRangeSQL(first bool) string {
	factRow := winnersFullSweepRow(winnersFullSweepSupportsIdentExprs)
	factLower := ""
	if !first {
		factLower = "\n    WHERE " + factRow + " > " + winnersFullSweepRow(winnersFullSweepCursorParams)
	}
	identCols := winnersFullSweepIdentColumns
	rawIdent := winnersFullSweepRow(winnersFullSweepPrefixed("r.", identCols))
	tailIdent := winnersFullSweepRow(winnersFullSweepPrefixed("t.", identCols))
	boundRow := winnersFullSweepRow(winnersFullSweepBoundSubselects())

	identSelect := make([]string, len(winnersFullSweepSupportsIdentExprs))
	oversizeMatch := make([]string, len(winnersFullSweepSupportsIdentExprs))
	for i, expr := range winnersFullSweepSupportsIdentExprs {
		identSelect[i] = expr + " AS " + identCols[i]
		oversizeMatch[i] = expr + " = " + winnersFullSweepBoundSubselects()[i]
	}
	hiSelect := make([]string, len(identCols))
	for i, column := range identCols {
		hiSelect[i] = "CASE WHEN b.present THEN b." + column + " ELSE t." + column + " END AS " + winnersFullSweepBoundColumns[i]
	}
	cols := strings.Join(identCols, ", ")
	markMid, markLast := winnersFullSweepIntervalArms(winnersFullSweepMarkIdentExprs, first)
	storedMid, storedLast := winnersFullSweepIntervalArms(winnersFullSweepStoredIdentExprs, first)
	drain := func(name, arm string) string {
		return name + ` AS (
    DELETE FROM supply_chain_impact_winners_dirty_log AS d
    WHERE d.kind = 'fact'
      AND ` + arm + `
    RETURNING d.source, d.dirty_version, d.kind, d.captured_at, d.advisory_id, d.scope_id
)`
	}
	storedSelect := "SELECT " + strings.Join(winnersFullSweepStoredIdentExprs, ", ") + `
    FROM supply_chain_impact_canonical_winners AS w
    WHERE `

	return `WITH range_raw AS MATERIALIZED (
    SELECT s.fact_id, s.scope_id, s.generation_id,
        ` + strings.Join(identSelect, ",\n        ") + `
    FROM supply_chain_impact_finding_supports AS s` + factLower + `
    ORDER BY ` + strings.Join(winnersFullSweepSupportsIdentExprs, ", ") + `
    LIMIT $1
),
range_tail AS MATERIALIZED (
    SELECT ` + cols + ` FROM range_raw
    ORDER BY ` + winnersFullSweepOrder(identCols, " DESC") + `
    LIMIT 1
),
range_below_tail AS MATERIALIZED (
    SELECT TRUE AS present, ` + strings.Join(winnersFullSweepPrefixed("r.", identCols), ", ") + `
    FROM range_raw AS r, range_tail AS t
    WHERE ` + rawIdent + ` < ` + tailIdent + `
    ORDER BY ` + winnersFullSweepOrder(winnersFullSweepPrefixed("r.", identCols), " DESC") + `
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
    SELECT r.fact_id, r.scope_id, r.generation_id, ` + strings.Join(winnersFullSweepPrefixed("r.", identCols), ", ") + `
    FROM range_raw AS r
    WHERE (SELECT NOT oversize FROM range_bounds)
      AND (` + winnersFullSweepLastGate + ` OR ` + rawIdent + ` <= ` + boundRow + `)
    UNION ALL
    SELECT s.fact_id, s.scope_id, s.generation_id,
        ` + strings.Join(identSelect, ",\n        ") + `
    FROM supply_chain_impact_finding_supports AS s
    WHERE (SELECT oversize FROM range_bounds)
      AND ` + strings.Join(oversizeMatch, "\n      AND ") + `
),
` + drain("drained_mid", markMid) + `,
` + drain("drained_last", markLast) + `,
deleted AS (
    SELECT * FROM drained_mid
    UNION ALL
    SELECT * FROM drained_last
)` + winnersDirtyTallyCTEs + `,
staged_narrow AS (
    INSERT INTO ` + winnersKeyedNarrowTable + ` (fact_id, scope_id, generation_id)
    SELECT fact_id, scope_id, generation_id FROM range_copies
    RETURNING 1
),
staged_idents AS (
    INSERT INTO ` + winnersKeyedIdentsTable + ` (package_id, repository_id, subject_digest, c0, advisory_id)
    SELECT ` + cols + ` FROM range_copies
    UNION
    ` + storedSelect + storedMid + `
    UNION
    ` + storedSelect + storedLast + `
    RETURNING 1
)
SELECT b.n, b.is_last, b.oversize, ` + strings.Join(winnersFullSweepPrefixed("b.", winnersFullSweepBoundColumns), ", ") + `,
    (SELECT count(*) FROM staged_narrow),
    (SELECT count(*) FROM staged_idents),
    (SELECT COALESCE(sum(dirty_version), 0)::bigint FROM deleted),
    (SELECT COALESCE(jsonb_object_agg(source, marks), '{}'::jsonb)::text
     FROM (SELECT source, sum(dirty_version)::bigint AS marks FROM deleted GROUP BY source) AS by_source)
FROM range_bounds AS b`
}

// winnersFullSweepFirstRangeSQL and winnersFullSweepNextRangeSQL are the
// rendered batch range statements (opening range and every later one).
var (
	winnersFullSweepFirstRangeSQL = renderWinnersFullSweepRangeSQL(true)
	winnersFullSweepNextRangeSQL  = renderWinnersFullSweepRangeSQL(false)
)

// winnersFullSweepRangeSQL picks the range statement for a cursor: the
// opening range while no batch has committed, the cursor range after.
func winnersFullSweepRangeSQL(cursor *winnersFullSweepIdent) string {
	if cursor == nil {
		return winnersFullSweepFirstRangeSQL
	}
	return winnersFullSweepNextRangeSQL
}

// winnersFullSweepRangeArgs binds the range statement: the copies budget,
// then the cursor for every range after the first.
func winnersFullSweepRangeArgs(budget int64, cursor *winnersFullSweepIdent) []any {
	if cursor == nil {
		return []any{budget}
	}
	return append([]any{budget}, cursor.args()...)
}
