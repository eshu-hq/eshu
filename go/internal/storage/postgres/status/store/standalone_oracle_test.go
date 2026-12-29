// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/scalars"

	"github.com/eshu-hq/eshu/go/internal/status/queue"
)

// This file keeps the pre-#6794 standalone status reads as a test oracle for
// the leaf unit tests. The root package keeps the same oracle for its live
// differential tests; both compose from the same production fragments, so
// the statements cannot drift from the shipped summary query.
// Each statement is composed from the same pieces activeWorkSummaryQuery uses
// and is byte-identical to the statement the status snapshot ran before the
// five reads were folded into one; the scanners are the original ones. The
// live differential test compares readActiveWorkSummary against them.

const (
	stageCountsQuery = `
WITH ` + pgshared.ActiveFactWorkItemsCTE + `
` + StageCountsSelect + `
ORDER BY ` + StageCountsOrder + `
`
	domainBacklogQuery = `
WITH ` + pgshared.ActiveFactWorkItemsCTE + `,
` + DomainBacklogCTEs + `
` + DomainBacklogSelect + `
ORDER BY ` + DomainBacklogOrder + `
`
	queueSnapshotQuery = `
WITH ` + pgshared.ActiveFactWorkItemsCTE + `
` + QueueSnapshotSelect + `
`
)

var reducerConflictBlockageQuery = `
WITH ` + pgshared.ActiveFactWorkItemsCTE + `,
` + ReducerConflictBlockageCTEs + `
` + ReducerConflictBlockageSelect + `
ORDER BY ` + ReducerConflictBlockageOrder + `
LIMIT 10
`

const latestQueueFailureQuery = `
WITH ` + pgshared.ActiveFactWorkItemsCTE + `
` + LatestQueueFailureSelect + `
ORDER BY ` + LatestQueueFailureOrder + `
LIMIT 1
`

// listReducerConflictBlockages reports reducer rows that are otherwise
// claimable but fenced by an active row in the same durable conflict key.
func listReducerConflictBlockages(
	ctx context.Context,
	queryer db.Queryer,
	asOf time.Time,
) ([]queue.Blockage, error) {
	rows, err := queryer.QueryContext(ctx, reducerConflictBlockageQuery, asOf)
	if err != nil {
		return nil, fmt.Errorf("list reducer conflict blockages: %w", err)
	}
	defer func() { _ = rows.Close() }()

	blockages := []queue.Blockage{}
	for rows.Next() {
		var stage string
		var domain string
		var conflictDomain string
		var conflictKey string
		var holderDomain string
		var blockedCount int64
		var oldestBlockedAgeSeconds float64
		if scanErr := rows.Scan(
			&stage,
			&domain,
			&conflictDomain,
			&conflictKey,
			&holderDomain,
			&blockedCount,
			&oldestBlockedAgeSeconds,
		); scanErr != nil {
			return nil, fmt.Errorf("list reducer conflict blockages: %w", scanErr)
		}
		blockages = append(blockages, queue.Blockage{
			Stage:          stage,
			Domain:         domain,
			ConflictDomain: conflictDomain,
			ConflictKey:    conflictKey,
			HolderDomain:   holderDomain,
			Blocked:        int(blockedCount),
			OldestAge:      scalars.DurationFromSeconds(oldestBlockedAgeSeconds),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list reducer conflict blockages: %w", err)
	}

	return blockages, nil
}
