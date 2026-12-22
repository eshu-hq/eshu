// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"log"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// logOpenRetirementSourceFilter emits one structured line per deferred
// pass while any repository retirement is open (issue #10822): those
// repositories' scopes, generations, and facts are excluded from the
// pass's source selection by the repository_retirements anti-joins, so
// silence is the steady state and the first line after silence names the
// retirement window. A probe failure never fails the load it observes.
func logOpenRetirementSourceFilter(ctx context.Context, queryer db.Queryer) {
	rows, err := queryer.QueryContext(ctx, OpenRepositoryRetirementsCountQuery)
	if err != nil {
		return
	}
	defer func() { _ = rows.Close() }()
	var open int64
	if rows.Next() {
		if err := rows.Scan(&open); err != nil {
			return
		}
	}
	if err := rows.Err(); err != nil {
		return
	}
	if open > 0 {
		log.Printf("event_name=deferred_backfill.open_retirement_source_filter open_retirements=%d", open)
	}
}
