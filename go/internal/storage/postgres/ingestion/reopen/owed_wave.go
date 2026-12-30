// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reopen

import (
	"sort"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

// MaintenanceReopenOwedRow is one durable owed partition of one domain
// (deferred_maintenance_reopen_owed, migration 369).
type MaintenanceReopenOwedRow struct {
	Partition backfill.ScopeGenerationPartition
	OwedSince time.Time
}

// MaintenanceReopenWavePlan is the pure decision of one domain's bounded
// reopen wave (#11728). Every wanted item is either in Admitted or belongs to
// a partition that stays owed after the pass (OwedAfter): nothing wanted is
// dropped.
type MaintenanceReopenWavePlan struct {
	// Admitted are the items to reopen, sorted by work item id so every
	// caller locks fact_work_items in the same order.
	Admitted []WorkItemRef
	// DeleteOwed are owed partitions admitted this pass or no longer listed,
	// sorted by (scope_id, generation_id).
	DeleteOwed []backfill.ScopeGenerationPartition
	// InsertOwed are newly deferred partitions not yet owed, sorted by
	// (scope_id, generation_id).
	InsertOwed []backfill.ScopeGenerationPartition
	// OwedAfter is the full owed set after commit, oldest first.
	OwedAfter []MaintenanceReopenOwedRow
	// Wanted is the total wanted items before the wave cap.
	Wanted int
	// Deferred is the count of wanted items held back into the owed set.
	Deferred int
	// OwedReplayed counts owed partitions admitted despite a memo hit.
	OwedReplayed int
	// Inflight is the reopen-attributable in-flight count.
	Inflight int
	// Pool is len(listed) + Inflight.
	Pool int
	// Budget is the item admission budget (-1 when unbounded below min pool).
	Budget int
}

// PlanMaintenanceReopenWave decides one domain's wave. listed is the domain's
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
// always admitted (the schema forbids blanks; see ApplyReopenPartitionMemoGate).
func PlanMaintenanceReopenWave(
	listed []WorkItemRef,
	toReopen []WorkItemRef,
	owed []MaintenanceReopenOwedRow,
	inflight int,
	now time.Time,
) MaintenanceReopenWavePlan {
	if inflight < 0 {
		inflight = 0
	}
	plan := MaintenanceReopenWavePlan{Inflight: inflight, Pool: len(listed) + inflight, Budget: -1}

	owedSince := make(map[backfill.ScopeGenerationPartition]time.Time, len(owed))
	for _, row := range owed {
		owedSince[row.Partition] = row.OwedSince
	}
	byPartition := make(map[backfill.ScopeGenerationPartition][]WorkItemRef)
	order := make([]backfill.ScopeGenerationPartition, 0)
	var blank []WorkItemRef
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
			return PartitionLess(groups[i], groups[j])
		}
		return false
	})

	if plan.Pool >= MaintenanceReopenBreakerMinCandidates {
		plan.Budget = int(MaintenanceReopenBreakerMaxMissFraction*float64(plan.Pool)) - inflight
		if plan.Budget < 0 {
			plan.Budget = 0
		}
	}

	admitted := append([]WorkItemRef(nil), blank...)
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
			plan.OwedAfter = append(plan.OwedAfter, MaintenanceReopenOwedRow{Partition: partition, OwedSince: since})
			continue
		}
		plan.InsertOwed = append(plan.InsertOwed, partition)
		plan.OwedAfter = append(plan.OwedAfter, MaintenanceReopenOwedRow{Partition: partition, OwedSince: now})
	}

	sort.Slice(admitted, func(i, j int) bool { return admitted[i].WorkItemID < admitted[j].WorkItemID })
	plan.Admitted = admitted
	sort.Slice(plan.DeleteOwed, func(i, j int) bool { return PartitionLess(plan.DeleteOwed[i], plan.DeleteOwed[j]) })
	sort.Slice(plan.InsertOwed, func(i, j int) bool { return PartitionLess(plan.InsertOwed[i], plan.InsertOwed[j]) })
	sort.SliceStable(plan.OwedAfter, func(i, j int) bool { return plan.OwedAfter[i].OwedSince.Before(plan.OwedAfter[j].OwedSince) })
	return plan
}

// PartitionLess orders partitions by the owed table's primary key suffix
// (scope_id, generation_id); domain is fixed per call.
func PartitionLess(a, b backfill.ScopeGenerationPartition) bool {
	if a.ScopeID != b.ScopeID {
		return a.ScopeID < b.ScopeID
	}
	return a.GenerationID < b.GenerationID
}

// OldestOwedAge returns the age of the oldest row in owedAfter at now, or 0.
func OldestOwedAge(owedAfter []MaintenanceReopenOwedRow, now time.Time) time.Duration {
	if len(owedAfter) == 0 {
		return 0
	}
	age := now.Sub(owedAfter[0].OwedSince)
	if age < 0 {
		return 0
	}
	return age
}
