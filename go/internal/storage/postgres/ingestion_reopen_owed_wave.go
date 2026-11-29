// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"sort"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

// maintenanceReopenOwedRow is one durable owed partition of one domain
// (deferred_maintenance_reopen_owed, migration 369).
type maintenanceReopenOwedRow struct {
	Partition backfill.ScopeGenerationPartition
	OwedSince time.Time
}

// maintenanceReopenWavePlan is the pure decision of one domain's bounded
// reopen wave (#11728). Every wanted item is either in Admitted or belongs to
// a partition that stays owed after the pass (OwedAfter): nothing wanted is
// dropped.
type maintenanceReopenWavePlan struct {
	// Admitted are the items to reopen, sorted by work item id so every
	// concurrent reopen transaction takes fact_work_items row locks in one
	// canonical order.
	Admitted []reopenWorkItemRef
	// DeleteOwed are owed partitions to clear: replayed this pass, or no
	// longer listing a succeeded item. Sorted by primary key.
	DeleteOwed []backfill.ScopeGenerationPartition
	// InsertOwed are partitions newly deferred this pass (not already owed).
	// Sorted by primary key.
	InsertOwed []backfill.ScopeGenerationPartition
	// OwedAfter is the owed set this pass leaves behind, oldest first.
	OwedAfter []maintenanceReopenOwedRow
	// Wanted counts wanted items (gate misses plus owed partitions' items).
	Wanted int
	// Deferred counts wanted items not admitted this pass.
	Deferred int
	// OwedReplayed counts owed partitions admitted this pass that are not
	// also a gate miss of this pass: debt an earlier pass left. The whole
	// pass owes every changed partition before its fan-in (#11728 F2), so
	// counting a this-pass miss would report every normal replay as owed.
	OwedReplayed int
	// Inflight is the reopen-attributable in-flight count the plan used.
	Inflight int
	// Pool is listed + inflight.
	Pool int
	// Budget is the admission budget, or -1 when the pool is below
	// maintenanceReopenBreakerMinCandidates and every wanted item is admitted.
	Budget int
}

// planMaintenanceReopenWave decides one domain's wave. listed is the domain's
// full succeeded listing in listing order, toReopen the memo gate's misses,
// owed the domain's owed rows oldest first, inflight the reopen-attributable
// in-flight count, now the owed_since stamp for new rows.
//
// wanted = toReopen UNION listed items whose partition is owed, so a memo hit
// never skips an owed partition. Wanted items group by partition (an owed row
// covers a whole partition, so a partition is admitted or deferred whole).
// Owed groups go first by owed_since, then the rest in listing order. Below
// the minimum pool every group is admitted; otherwise the budget is
// max(0, floor(maxFraction * pool) - inflight) and whole groups are admitted
// while the admitted count is under the budget, so the last group may
// overshoot. A wanted item with a blank partition cannot be owed and is
// always admitted (the schema forbids blanks; see applyReopenPartitionMemoGate).
func planMaintenanceReopenWave(
	listed []reopenWorkItemRef,
	toReopen []reopenWorkItemRef,
	owed []maintenanceReopenOwedRow,
	inflight int,
	now time.Time,
) maintenanceReopenWavePlan {
	if inflight < 0 {
		inflight = 0
	}
	plan := maintenanceReopenWavePlan{Inflight: inflight, Pool: len(listed) + inflight, Budget: -1}

	owedSince := make(map[backfill.ScopeGenerationPartition]time.Time, len(owed))
	for _, row := range owed {
		owedSince[row.Partition] = row.OwedSince
	}
	byPartition := make(map[backfill.ScopeGenerationPartition][]reopenWorkItemRef)
	order := make([]backfill.ScopeGenerationPartition, 0)
	var blank []reopenWorkItemRef
	for _, item := range listed {
		if item.Partition.ScopeID == "" || item.Partition.GenerationID == "" {
			continue
		}
		if _, seen := byPartition[item.Partition]; !seen {
			order = append(order, item.Partition)
		}
		byPartition[item.Partition] = append(byPartition[item.Partition], item)
	}
	wanted := make(map[backfill.ScopeGenerationPartition]bool)
	missed := make(map[backfill.ScopeGenerationPartition]bool)
	for _, item := range toReopen {
		if item.Partition.ScopeID == "" || item.Partition.GenerationID == "" {
			blank = append(blank, item)
			continue
		}
		wanted[item.Partition] = true
		missed[item.Partition] = true
	}
	for partition := range owedSince {
		if _, listedNow := byPartition[partition]; listedNow {
			wanted[partition] = true
		} else {
			// Owed with no listed succeeded item: the item finished another
			// way or its generation left the replay floor. Clear the debt.
			plan.DeleteOwed = append(plan.DeleteOwed, partition)
		}
	}

	groups := make([]backfill.ScopeGenerationPartition, 0, len(wanted))
	for _, partition := range order {
		if wanted[partition] {
			groups = append(groups, partition)
		}
	}
	sort.SliceStable(groups, func(i, j int) bool {
		si, iOwed := owedSince[groups[i]]
		sj, jOwed := owedSince[groups[j]]
		if iOwed != jOwed {
			return iOwed
		}
		if iOwed && !si.Equal(sj) {
			return si.Before(sj)
		}
		if iOwed {
			return partitionLess(groups[i], groups[j])
		}
		return false
	})

	if plan.Pool >= maintenanceReopenBreakerMinCandidates {
		plan.Budget = int(maintenanceReopenBreakerMaxMissFraction*float64(plan.Pool)) - inflight
		if plan.Budget < 0 {
			plan.Budget = 0
		}
	}

	admitted := append([]reopenWorkItemRef(nil), blank...)
	plan.Wanted = len(blank)
	for _, partition := range groups {
		group := byPartition[partition]
		plan.Wanted += len(group)
		since, isOwed := owedSince[partition]
		if plan.Budget < 0 || len(admitted) < plan.Budget {
			admitted = append(admitted, group...)
			if isOwed {
				if !missed[partition] {
					plan.OwedReplayed++
				}
				plan.DeleteOwed = append(plan.DeleteOwed, partition)
			}
			continue
		}
		plan.Deferred += len(group)
		if isOwed {
			plan.OwedAfter = append(plan.OwedAfter, maintenanceReopenOwedRow{Partition: partition, OwedSince: since})
			continue
		}
		plan.InsertOwed = append(plan.InsertOwed, partition)
		plan.OwedAfter = append(plan.OwedAfter, maintenanceReopenOwedRow{Partition: partition, OwedSince: now})
	}

	sort.Slice(admitted, func(i, j int) bool { return admitted[i].WorkItemID < admitted[j].WorkItemID })
	plan.Admitted = admitted
	sort.Slice(plan.DeleteOwed, func(i, j int) bool { return partitionLess(plan.DeleteOwed[i], plan.DeleteOwed[j]) })
	sort.Slice(plan.InsertOwed, func(i, j int) bool { return partitionLess(plan.InsertOwed[i], plan.InsertOwed[j]) })
	sort.SliceStable(plan.OwedAfter, func(i, j int) bool { return plan.OwedAfter[i].OwedSince.Before(plan.OwedAfter[j].OwedSince) })
	return plan
}

// partitionLess orders partitions by the owed table's primary key suffix
// (scope_id, generation_id); domain is fixed per call.
func partitionLess(a, b backfill.ScopeGenerationPartition) bool {
	if a.ScopeID != b.ScopeID {
		return a.ScopeID < b.ScopeID
	}
	return a.GenerationID < b.GenerationID
}

// oldestOwedAge returns the age of the oldest row in owedAfter at now, or 0.
func oldestOwedAge(owedAfter []maintenanceReopenOwedRow, now time.Time) time.Duration {
	if len(owedAfter) == 0 {
		return 0
	}
	age := now.Sub(owedAfter[0].OwedSince)
	if age < 0 {
		return 0
	}
	return age
}
