// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func explainAnalyzeRollback(t *testing.T, ctx context.Context, db *sql.DB, query string, args []any) []string {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin explain tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT) "+query, args...)
	if err != nil {
		t.Fatalf("explain analyze: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan explain line: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate explain lines: %v", err)
	}
	if len(lines) == 0 {
		t.Fatal("explain returned no plan lines")
	}
	return lines
}

var planExecutionTimeRe = regexp.MustCompile(`Execution Time: ([\d.]+) ms`)

func planExecutionTime(plan []string) string {
	for _, line := range plan {
		if m := planExecutionTimeRe.FindStringSubmatch(line); m != nil {
			return m[1] + " ms"
		}
	}
	return "unknown"
}

func planBufferLines(plan []string) []string {
	var out []string
	for _, line := range plan {
		if strings.Contains(line, "Buffers:") {
			out = append(out, strings.TrimSpace(line))
		}
	}
	return out
}

func planCTESection(t *testing.T, plan []string, name string) []string {
	t.Helper()
	start := -1
	for i, line := range plan {
		if strings.TrimSpace(line) == "CTE "+name {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatalf("explain plan has no CTE %q section:\n%s", name, strings.Join(plan, "\n"))
	}
	end := len(plan)
	for i := start + 1; i < len(plan); i++ {
		trimmed := strings.TrimSpace(plan[i])
		if strings.HasPrefix(trimmed, "CTE ") && !strings.HasPrefix(trimmed, "CTE Scan") {
			end = i
			break
		}
	}
	return plan[start:end]
}

var fullClaimUpdateRowsRe = regexp.MustCompile(`Update on fact_work_items.*rows=([\d.]+) loops=`)

// fullClaimUpdateRows sums actual rows across every Update on fact_work_items
// node in a plan (the claim's claimed-rows update, or the standalone
// sweep's terminalizing update). It proves the explained statement really
// executed that write volume instead of planning it away. Summing (not
// first-match) keeps the count independent of CTE plan-print order.
func fullClaimUpdateRows(t *testing.T, plan []string) int {
	t.Helper()
	total := 0
	for _, line := range plan {
		if m := fullClaimUpdateRowsRe.FindStringSubmatch(line); m != nil {
			f, err := strconv.ParseFloat(m[1], 64)
			if err != nil {
				t.Fatalf("parse Update actual rows %q: %v", m[1], err)
			}
			total += int(f)
		}
	}
	if total == 0 {
		t.Fatalf("full-claim plan has no Update on fact_work_items rows:\n%s", strings.Join(plan, "\n"))
	}
	return total
}
