// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
)

// Index set g (#10880 PR-C1): the keyed active_facts probe over the supports
// table. The QA replica plan (qa-prc-plans-2026-11-24) shows the probe as a
// Parallel Seq Scan on supports at estimated cost 3.05M against a 1.3 s index
// lookup on fact_records, because the supports table has no btree on the five
// payload expressions the probe equates. Migration 354 mirrors the legacy index's
// key expressions (migration 291) on the supports payload. The probe statement is
// unchanged by this: it stays the legacy statement with the row source swapped, so
// the index is usable only while its expressions are byte-equivalent to the probe's.
// The final set is decided after the post-roll QA measurement and must not be
// applied inside W1b; a lab build at 8M rows precedes the roll.

const (
	keyedSupportsIndexMigration = "migrations/354_supply_chain_impact_supports_keyed_probe_idx.sql"
	keyedFactsIndexMigration    = "migrations/291_fact_records_supply_chain_impact_winners_keyed_idx.sql"
)

// migrationStatement returns the executable text of a migration with comment lines
// removed and whitespace collapsed.
func keyedIndexStatement(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var lines []string
	for _, line := range strings.Split(string(raw), "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" && !strings.HasPrefix(trimmed, "--") {
			lines = append(lines, trimmed)
		}
	}
	return strings.Join(lines, " ")
}

// normalizeKeyExpr removes whitespace and one pair of wrapping parentheses, so the
// index's parenthesized expression and the probe's bare one compare equal.
func normalizeKeyExpr(expr string) string {
	expr = regexp.MustCompile(`\s+`).ReplaceAllString(expr, "")
	for strings.HasPrefix(expr, "(") && strings.HasSuffix(expr, ")") && balancedOuter(expr) {
		expr = expr[1 : len(expr)-1]
	}
	return expr
}

// balancedOuter reports whether the first parenthesis closes at the last character.
func balancedOuter(expr string) bool {
	depth := 0
	for i, r := range expr {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 && i != len(expr)-1 {
				return false
			}
		}
	}
	return depth == 0
}

// splitTopLevel splits on commas outside parentheses and string literals.
func splitTopLevel(list string) []string {
	var parts []string
	depth, start, inString := 0, 0, false
	for i, r := range list {
		switch {
		case r == '\'':
			inString = !inString
		case inString:
		case r == '(':
			depth++
		case r == ')':
			depth--
		case r == ',' && depth == 0:
			parts = append(parts, list[start:i])
			start = i + 1
		}
	}
	return append(parts, list[start:])
}

// indexKeyExpressions returns the normalized key list of the single index column
// list in a CREATE INDEX statement, in order.
func indexKeyExpressions(ddl string) ([]string, error) {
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
	var keys []string
	for _, part := range splitTopLevel(rest[lp+1 : end]) {
		keys = append(keys, normalizeKeyExpr(part))
	}
	return keys, nil
}

var keyedProbeEquality = regexp.MustCompile(`(?m)^\s+(?:WHERE|AND) (.+?) = ident\.\w+\s*$`)

// keyedProbeLenientTriple matches one lenient triple leg (Refs #11691): the
// bare `->>` equality first, then exactly the NULL-only leniency arm. The arm
// shape is pinned, not just the strict equality, so a widening rewrite (for
// example a bare COALESCE, which defeats the 291/354 indexes) fails here
// instead of silently passing as index-covered.
var keyedProbeLenientTriple = regexp.MustCompile(`^\s+(?:WHERE|AND) \((f\.payload->>'(\w+)') = ident\.(\w+) OR \(ident\.(\w+) = '' AND \(f\.payload->>'(\w+)'\) IS NULL\)\)\s*$`)

// keyedProbeSupportsAlias strips the supports-table qualifier from a probe
// expression: the plain-column probe (#9975 round 6, lenient since #11691)
// equates plain columns qualified with its table alias, while the index DDL
// names bare columns.
var keyedProbeSupportsAlias = regexp.MustCompile(`\bs\.([a-z_]+)`)

// keyedProbeExpressions returns, in order, the left-hand expressions the keyed
// probe equates to the identifier columns, normalized over the unaliased payload
// or the de-aliased plain columns. A lenient triple leg contributes its bare
// `->>` equality; the leniency arm must match exactly or the leg contributes
// nothing and the cover rule below rejects the probe.
func keyedProbeExpressions(probe string) []string {
	var exprs []string
	for _, line := range strings.Split(probe, "\n") {
		if match := keyedProbeEquality.FindStringSubmatch(line); match != nil {
			// A lenient triple leg never ends its line at the strict
			// equality, so this only matches the strict c0/advisory legs
			// and the plain-column probe legs.
			expr := strings.ReplaceAll(match[1], "f.payload", "payload")
			expr = keyedProbeSupportsAlias.ReplaceAllString(expr, "$1")
			exprs = append(exprs, normalizeKeyExpr(expr))
			continue
		}
		if match := keyedProbeLenientTriple.FindStringSubmatch(line); match != nil {
			// match[2] is the payload key, match[3] the identifier column,
			// match[4] the arm's identifier column, match[5] the arm's
			// payload key: all four must name the same key or the leg
			// contributes nothing and the cover rule below rejects the
			// probe.
			if match[2] != match[3] || match[2] != match[4] || match[2] != match[5] {
				continue
			}
			exprs = append(exprs, normalizeKeyExpr(strings.ReplaceAll(match[1], "f.payload", "payload")))
		}
	}
	return exprs
}

// keyedProbeCoveredByIndex reports an error unless the index's leading key
// expressions equal the probe's equality expressions, in order.
func keyedProbeCoveredByIndex(probe, ddl string) error {
	want := keyedProbeExpressions(probe)
	if len(want) != 5 {
		return fmt.Errorf("probe has %d identifier equalities, want 5", len(want))
	}
	keys, err := indexKeyExpressions(ddl)
	if err != nil {
		return err
	}
	if len(keys) < len(want) {
		return fmt.Errorf("index has %d keys, fewer than the probe's %d equalities", len(keys), len(want))
	}
	for i, expr := range want {
		if keys[i] != expr {
			return fmt.Errorf("index key %d is %s, the probe equates %s", i+1, keys[i], expr)
		}
	}
	return nil
}

const keyedTripleGuardIndexMigration = "migrations/363_supply_chain_impact_supports_keyed_triple_guard_idx.sql"

// indexIncludeExpressions returns the normalized column list of a CREATE
// INDEX ... INCLUDE clause, in order.
func indexIncludeExpressions(ddl string) ([]string, error) {
	up := strings.ToUpper(ddl)
	at := strings.Index(up, "INCLUDE")
	if at < 0 {
		return nil, fmt.Errorf("no INCLUDE clause in %q", ddl)
	}
	lp := strings.Index(ddl[at:], "(")
	if lp < 0 {
		return nil, fmt.Errorf("no INCLUDE list in %q", ddl)
	}
	lp += at
	depth, end := 0, -1
	for i := lp; i < len(ddl); i++ {
		switch ddl[i] {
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
		return nil, fmt.Errorf("unterminated INCLUDE list in %q", ddl)
	}
	var cols []string
	for _, part := range splitTopLevel(ddl[lp+1 : end]) {
		cols = append(cols, normalizeKeyExpr(part))
	}
	return cols, nil
}
