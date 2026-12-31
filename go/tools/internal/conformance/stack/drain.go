// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package stack

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/tools/internal/ifa"
)

const drainSnapshotSQL = `
SELECT
    (SELECT count(*) FROM fact_work_items),
    (SELECT count(*) FROM fact_work_items
     WHERE status NOT IN ('succeeded', 'superseded')),
    (SELECT count(*) FROM fact_work_items
     WHERE status NOT IN ('succeeded', 'superseded', 'dead_letter')),
    (SELECT count(*) FROM fact_work_items
     WHERE status = 'dead_letter'),
    (SELECT count(*) FROM shared_projection_intents
     WHERE completed_at IS NULL),
    (SELECT count(*) FROM cross_scope_completion_events
     WHERE status IN ('pending', 'claimed', 'running', 'retrying'))`

const deadLettersSQL = `
SELECT work_item_id, stage, domain, COALESCE(failure_class, '')
FROM fact_work_items
WHERE status = 'dead_letter'
ORDER BY work_item_id`

// DrainCounts holds one atomic MVCC snapshot of Eshu's Postgres work queues.
type DrainCounts struct {
	FactWorkItemsTotal       int64
	FactWorkItemsResidual    int64
	FactWorkItemsNonTerminal int64
	FactWorkItemsDeadLetter  int64
	SharedIntentsNonTerminal int64
	CompletionEventsActive   int64
}

// QueryDrainCounts reads an atomic snapshot of all queue residuals from Postgres.
func QueryDrainCounts(ctx context.Context, db *sql.DB) (DrainCounts, error) {
	var c DrainCounts
	err := db.QueryRowContext(ctx, drainSnapshotSQL).Scan(
		&c.FactWorkItemsTotal,
		&c.FactWorkItemsResidual,
		&c.FactWorkItemsNonTerminal,
		&c.FactWorkItemsDeadLetter,
		&c.SharedIntentsNonTerminal,
		&c.CompletionEventsActive,
	)
	if err != nil {
		return DrainCounts{}, fmt.Errorf("query drain counts: %w", err)
	}
	return c, nil
}

// WaitForCleanDrain polls Postgres until at least one fact_work_items row exists
// and every queue reaches zero residual (including zero dead letters). It fails
// fast if all non-terminal items finish while dead letters are present, or if
// any watched background process exits unexpectedly.
func WaitForCleanDrain(ctx context.Context, db *sql.DB, timeout time.Duration, watched ...*Process) (DrainCounts, error) {
	deadline := time.Now().Add(timeout)
	var last DrainCounts
	for {
		counts, err := QueryDrainCounts(ctx, db)
		if err != nil {
			return last, err
		}
		last = counts
		if counts.FactWorkItemsTotal > 0 {
			if counts.FactWorkItemsResidual == 0 &&
				counts.SharedIntentsNonTerminal == 0 &&
				counts.CompletionEventsActive == 0 {
				return counts, nil
			}
			if counts.FactWorkItemsNonTerminal == 0 &&
				counts.SharedIntentsNonTerminal == 0 &&
				counts.CompletionEventsActive == 0 &&
				counts.FactWorkItemsDeadLetter > 0 {
				return counts, fmt.Errorf("pipeline finished with %d dead-letter row(s)", counts.FactWorkItemsDeadLetter)
			}
		}
		for _, proc := range watched {
			if proc != nil && !proc.Alive() {
				return last, fmt.Errorf("process %s exited unexpectedly while draining", proc.Name)
			}
		}
		if !time.Now().Before(deadline) {
			breakdown := describeResidualRows(ctx, db)
			return last, fmt.Errorf(
				"timed out after %s waiting for clean drain (total=%d residual=%d dead_letters=%d shared_intents=%d completion_events=%d)%s",
				timeout,
				last.FactWorkItemsTotal,
				last.FactWorkItemsResidual,
				last.FactWorkItemsDeadLetter,
				last.SharedIntentsNonTerminal,
				last.CompletionEventsActive,
				breakdown,
			)
		}
		select {
		case <-ctx.Done():
			return last, fmt.Errorf("wait for clean drain canceled: %w", ctx.Err())
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// WaitForTerminalDrain polls Postgres until at least one work item exists and
// every work item has reached a terminal state (succeeded, superseded, or
// dead_letter) with no active shared intents or completion events.
func WaitForTerminalDrain(ctx context.Context, db *sql.DB, timeout time.Duration, watched ...*Process) (DrainCounts, error) {
	deadline := time.Now().Add(timeout)
	var last DrainCounts
	for {
		counts, err := QueryDrainCounts(ctx, db)
		if err != nil {
			return last, err
		}
		last = counts
		if counts.FactWorkItemsTotal > 0 &&
			counts.FactWorkItemsNonTerminal == 0 &&
			counts.SharedIntentsNonTerminal == 0 &&
			counts.CompletionEventsActive == 0 {
			return counts, nil
		}
		for _, proc := range watched {
			if proc != nil && !proc.Alive() {
				return last, fmt.Errorf("process %s exited unexpectedly while draining", proc.Name)
			}
		}
		if !time.Now().Before(deadline) {
			return last, fmt.Errorf(
				"timed out after %s waiting for terminal drain (total=%d non_terminal=%d dead_letters=%d shared_intents=%d completion_events=%d)",
				timeout,
				last.FactWorkItemsTotal,
				last.FactWorkItemsNonTerminal,
				last.FactWorkItemsDeadLetter,
				last.SharedIntentsNonTerminal,
				last.CompletionEventsActive,
			)
		}
		select {
		case <-ctx.Done():
			return last, fmt.Errorf("wait for terminal drain canceled: %w", ctx.Err())
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// ReadDeadLetters queries all durable dead-letter rows from fact_work_items in
// deterministic WorkItemID order.
func ReadDeadLetters(ctx context.Context, db *sql.DB) ([]ifa.DeadLetterRecord, error) {
	rows, err := db.QueryContext(ctx, deadLettersSQL)
	if err != nil {
		return nil, fmt.Errorf("query dead letters: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var records []ifa.DeadLetterRecord
	for rows.Next() {
		var r ifa.DeadLetterRecord
		if err := rows.Scan(&r.WorkItemID, &r.Stage, &r.Domain, &r.FailureClass); err != nil {
			return nil, fmt.Errorf("scan dead letter row: %w", err)
		}
		records = append(records, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate dead letter rows: %w", err)
	}
	ifa.SortDeadLetterRecords(records)
	return records, nil
}

// WaitForClaimedReducerRow polls Postgres on a dedicated connection until at
// least one reducer row reaches status 'claimed' or 'running'.
func WaitForClaimedReducerRow(ctx context.Context, db *sql.DB, timeout time.Duration) (int, error) {
	secs := int(timeout.Seconds())
	if secs < 1 {
		secs = 1
	}
	deadline := time.Now().Add(timeout)
	conn, err := db.Conn(ctx)
	if err != nil {
		return 0, fmt.Errorf("acquire postgres connection for claim wait: %w", err)
	}
	defer func() { _ = conn.Close() }()

	for time.Now().Before(deadline) {
		var observed int
		err := conn.QueryRowContext(
			ctx,
			`SELECT count(*) FROM fact_work_items WHERE stage = 'reducer' AND status IN ('claimed', 'running')`,
		).Scan(&observed)
		if err != nil {
			return 0, fmt.Errorf("poll claimed reducer rows: %w", err)
		}
		if observed > 0 {
			return observed, nil
		}
		select {
		case <-ctx.Done():
			return 0, fmt.Errorf("wait for claimed reducer row canceled: %w", ctx.Err())
		case <-time.After(2 * time.Millisecond):
		}
	}
	return 0, fmt.Errorf("no claimed or running reducer row observed within %ds", secs)
}

// CountRetriedReducerRows counts succeeded reducer rows for domain whose
// attempt_count exceeded 1.
func CountRetriedReducerRows(ctx context.Context, db *sql.DB, domain string) (int64, error) {
	var count int64
	err := db.QueryRowContext(
		ctx,
		`SELECT count(*) FROM fact_work_items WHERE stage = 'reducer' AND status = 'succeeded' AND attempt_count > 1 AND domain = $1`,
		domain,
	).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count retried reducer rows for domain %q: %w", domain, err)
	}
	return count, nil
}

// RedeliverSucceededReducerRows resets every succeeded reducer row back to a
// claimable pending state and returns the number of rows reset.
func RedeliverSucceededReducerRows(ctx context.Context, db *sql.DB) (int64, error) {
	const sqlQuery = `
WITH redelivered AS (
	UPDATE fact_work_items
	   SET status = 'pending',
	       lease_owner = NULL,
	       claim_until = NULL,
	       visible_at = now(),
	       updated_at = now()
	 WHERE stage = 'reducer'
	   AND status = 'succeeded'
	RETURNING 1
)
SELECT count(*) FROM redelivered`
	var count int64
	if err := db.QueryRowContext(ctx, sqlQuery).Scan(&count); err != nil {
		return 0, fmt.Errorf("redeliver succeeded reducer rows: %w", err)
	}
	if count == 0 {
		return 0, errors.New("redeliver succeeded reducer rows: updated 0 rows")
	}
	return count, nil
}

func describeResidualRows(ctx context.Context, db *sql.DB) string {
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rows, err := db.QueryContext(
		probeCtx,
		`SELECT stage, domain, status, COALESCE(failure_class, ''), count(*)
		   FROM fact_work_items
		  WHERE status NOT IN ('succeeded', 'superseded')
		  GROUP BY stage, domain, status, failure_class
		  ORDER BY count(*) DESC
		  LIMIT 10`,
	)
	if err != nil {
		return ""
	}
	defer func() { _ = rows.Close() }()
	var parts []string
	for rows.Next() {
		var stage, domain, status, failClass string
		var cnt int64
		if scanErr := rows.Scan(&stage, &domain, &status, &failClass, &cnt); scanErr != nil {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s/%s:%s(%s)=%d", stage, domain, status, failClass, cnt))
	}
	if len(parts) == 0 {
		return ""
	}
	return fmt.Sprintf(" residual_breakdown=%v", parts)
}
