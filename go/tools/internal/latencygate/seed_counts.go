// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package latencygate

import "time"

// WinnersFreshnessWindow is the maximum age of the supply-chain winners
// watermark the gate accepts before treating the corpus as stale.
const WinnersFreshnessWindow = 2 * time.Minute

// SelectWinnersWatermarkQuery reads the oldest materialization timestamp
// across the complete winners shard set.
const SelectWinnersWatermarkQuery = `
WITH target AS (
    SELECT MAX(shard_count) AS k
    FROM supply_chain_impact_winners_materialization
    WHERE singleton = 1
)
SELECT MIN(m.materialized_at)
FROM supply_chain_impact_winners_materialization AS m
CROSS JOIN target AS t
WHERE m.singleton = 1
  AND t.k IS NOT NULL
  AND m.shard_id >= 0
  AND m.shard_id < t.k
GROUP BY t.k
HAVING COUNT(*) = t.k`

// CountGenerations returns the total generation count across all scopes.
func CountGenerations(plan SeedPlan) int {
	n := 0
	for _, gens := range plan.GenerationsByScope {
		n += len(gens)
	}
	return n
}

// CountWorkItems returns the total work-item count across all generations.
func CountWorkItems(plan SeedPlan) int {
	n := 0
	for _, items := range plan.WorkItemsByGeneration {
		n += len(items)
	}
	return n
}
