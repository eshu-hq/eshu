// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

// The impact rows of the work budget never loosen (#10880 PR-C2 n, arbiter-c2-n-armed section 2).
// Each ceiling is the value the shipped table may carry at most: 2,403 blocks on both legs.
// The winners leg measures 1,605 blocks per request since c2954693da (#10880 route V: the
// supports readiness probe, the watermark probe, the jit=off transaction, and a second scan of
// the canonical winners table), so its committed 2,403 is a 1.5x margin over the reading, held
// by scripts/generate/refresh-read-api-work-budgets.sh --hold-blks instead of the formula's 3x (4,815).
// The fact leg reads an empty impact corpus since the PR-C2 write stop (migration 358) and
// renders at the default floor; per the rule below it takes the winners value as its ceiling.
// A table that carries more than its ceiling fails here, so a regeneration from a worse run
// cannot raise a budget quietly. This test only moves in one direction, and the ceiling
// constants move down in the same commit that lowers the table.
const (
	factLegImpactBlksCeiling    = 2403
	winnersLegImpactBlksCeiling = 2403
)

// impactBudgetOver returns every impact route of the table text whose block budget exceeds
// ceiling.
func impactBudgetOver(t *testing.T, table string, ceiling int) []string {
	t.Helper()
	budgets, err := ParseRouteWorkBudgets(strings.NewReader(table))
	if err != nil {
		t.Fatalf("parse the work budget table: %v", err)
	}
	var over []string
	for _, route := range impactAggregateRoutes {
		if !budgets.Named(route) {
			over = append(over, route+" (no row: it would take the default budget)")
			continue
		}
		if blks := budgets.For(route).Blks; blks > ceiling {
			over = append(over, route)
		}
	}
	return over
}

// TestImpactWorkBudgetsNeverLoosen is the GREEN half: both shipped tables keep their impact
// rows at or under their ceilings.
func TestImpactWorkBudgetsNeverLoosen(t *testing.T) {
	t.Parallel()

	for path, ceiling := range map[string]int{
		shippedRouteWorkBudgetsPath:   factLegImpactBlksCeiling,
		shippedWinnersWorkBudgetsPath: winnersLegImpactBlksCeiling,
	} {
		raw, err := os.ReadFile(path) // #nosec G304 -- shipped fixture path, not user input
		if err != nil {
			t.Fatal(err)
		}
		if over := impactBudgetOver(t, string(raw), ceiling); len(over) != 0 {
			t.Errorf("%s loosens the impact work budget past %d blocks: %q", path, ceiling, over)
		}
	}
}

// TestImpactWorkBudgetRatchetCatchesALoosenedRow is the seeded RED half for the winners
// table: the shipped table with one impact row raised by a block is reported, so the ratchet
// cannot pass a loosened budget.
func TestImpactWorkBudgetRatchetCatchesALoosenedRow(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(shippedWinnersWorkBudgetsPath) // #nosec G304 -- shipped fixture path, not user input
	if err != nil {
		t.Fatal(err)
	}
	planted := strings.Replace(string(raw), "\t2403\t", "\t2404\t", 1)
	if planted == string(raw) {
		t.Fatal("the plant did not change the table: the test would pass vacuously")
	}
	if over := impactBudgetOver(t, planted, winnersLegImpactBlksCeiling); len(over) != 1 {
		t.Fatalf("a loosened impact row was reported as %q, want exactly one route", over)
	}
}

// TestFactLegImpactWorkBudgetRatchetCatchesALoosenedRow is the seeded RED half for the fact
// leg's table: its impact rows render at the default floor, so the plant sets one of them to
// one block over the ceiling by route rather than by value (the floor value repeats on every
// floored row).
func TestFactLegImpactWorkBudgetRatchetCatchesALoosenedRow(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(shippedRouteWorkBudgetsPath) // #nosec G304 -- shipped fixture path, not user input
	if err != nil {
		t.Fatal(err)
	}
	planted := plantRowBlks(t, string(raw), impactAggregateRoutes[0], factLegImpactBlksCeiling+1)
	if over := impactBudgetOver(t, planted, factLegImpactBlksCeiling); len(over) != 1 {
		t.Fatalf("a loosened fact-leg impact row was reported as %q, want exactly one route", over)
	}
}

// plantRowBlks returns table with the blks column of route's row set to blks. It fails the
// test when the route has no row, so a renamed route cannot make the plant a no-op.
func plantRowBlks(t *testing.T, table, route string, blks int) string {
	t.Helper()
	lines := strings.Split(table, "\n")
	for i, line := range lines {
		fields := strings.Split(line, "\t")
		if len(fields) >= 4 && fields[0] == route {
			fields[2] = strconv.Itoa(blks)
			lines[i] = strings.Join(fields, "\t")
			return strings.Join(lines, "\n")
		}
	}
	t.Fatalf("no row for %s: the plant would pass vacuously", route)
	return ""
}
