// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/scalars"

	"github.com/eshu-hq/eshu/go/internal/status/cloud"
)

const awsFreshnessStatusCountsQuery = `
SELECT status, COUNT(*) AS count
FROM aws_freshness_triggers
GROUP BY status
ORDER BY status
`

// awsFreshnessQueuedBacklogQuery reads the oldest claimable queued age and
// the deferred count in one pass over the queued rows. A queued row whose
// not_before is still in the future was deferred on purpose (#12470): it is
// counted as deferred and left out of the age, so the age keeps meaning "work
// the coordinator could claim now but has not". Every queued row is read to
// count the deferred ones. Rows are one per account:region:service freshness
// key, so the read is bounded by distinct keys: with few queued rows the
// planner uses the (status, received_at, trigger_id) index, and with a large
// queued share it scans the table (#12470 PR evidence).
const awsFreshnessQueuedBacklogQuery = `
SELECT
    COALESCE(GREATEST(EXTRACT(EPOCH FROM ($1::timestamptz - MIN(received_at) FILTER (
        WHERE not_before IS NULL OR not_before <= $1::timestamptz
    ))), 0), 0) AS oldest_queued_age_seconds,
    COUNT(*) FILTER (WHERE not_before > $1::timestamptz) AS deferred_count
FROM aws_freshness_triggers
WHERE status = 'queued'
`

func readAWSFreshnessSnapshot(
	ctx context.Context,
	queryer db.Queryer,
	asOf time.Time,
) (cloud.AWSFreshnessSnapshot, error) {
	counts, err := listNamedCounts(ctx, queryer, awsFreshnessStatusCountsQuery, "list AWS freshness status counts")
	if err != nil {
		return cloud.AWSFreshnessSnapshot{}, err
	}
	oldestQueuedAge, deferred, err := readAWSFreshnessQueuedBacklog(ctx, queryer, asOf.UTC())
	if err != nil {
		return cloud.AWSFreshnessSnapshot{}, err
	}
	return cloud.AWSFreshnessSnapshot{
		StatusCounts:    counts,
		OldestQueuedAge: oldestQueuedAge,
		DeferredCount:   deferred,
	}, nil
}

func readAWSFreshnessQueuedBacklog(ctx context.Context, queryer db.Queryer, asOf time.Time) (time.Duration, int, error) {
	rows, err := queryer.QueryContext(ctx, awsFreshnessQueuedBacklogQuery, asOf.UTC())
	if err != nil {
		return 0, 0, fmt.Errorf("read AWS freshness queued backlog: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, 0, fmt.Errorf("read AWS freshness queued backlog: %w", err)
		}
		return 0, 0, nil
	}
	var seconds float64
	var deferred int64
	if err := rows.Scan(&seconds, &deferred); err != nil {
		return 0, 0, fmt.Errorf("read AWS freshness queued backlog: %w", err)
	}
	if err := rows.Err(); err != nil {
		return 0, 0, fmt.Errorf("read AWS freshness queued backlog: %w", err)
	}
	if seconds < 0 {
		seconds = 0
	}
	return scalars.DurationFromSeconds(seconds), int(deferred), nil
}
