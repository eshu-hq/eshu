// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store_test

import (
	"fmt"
	"strings"
)

// checkSummaryGateRunsOnce requires the fact_work_summary_mode CTE's node to
// report loops=1: the gate is evaluated once per execution, never per row.
func checkSummaryGateRunsOnce(plan string) error {
	lines := strings.Split(plan, "\n")
	lo, hi, ok := explainCTERange(lines, "fact_work_summary_mode")
	if !ok || hi <= lo+1 {
		return fmt.Errorf("plan has no fact_work_summary_mode CTE")
	}
	if loops, ok := explainLoops(lines[lo+1]); !ok || loops != 1 {
		return fmt.Errorf("gate CTE node %q: want actual loops=1", strings.TrimSpace(lines[lo+1]))
	}
	return nil
}
