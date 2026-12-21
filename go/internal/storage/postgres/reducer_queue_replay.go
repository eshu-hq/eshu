// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	queuestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/wake"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// reopenSucceededBatchSize caps the number of work_item_id values per set-based
// ReopenSucceededBatch statement (#11942 Stage 2A). Because the caller's slice
// is sorted ascending in byte order (COLLATE "C") before chunking, consecutive
// chunks acquire row locks in strictly increasing global work_item_id order
// (Lock-Order Rule L1) while bounding per-statement lock-hold time.
const reopenSucceededBatchSize = 500

// ReopenSucceededReducerSetClause is the SET list every succeeded-to-pending
// reducer reopen shares: status, attempt_count, the identity authorization
// statuses, lease columns, visible_at, failure evidence, updated_at,
// reopened_at, and the requeue reason -- every state column the reducer claim
// path reads. It is the single source (#7731): reopenSucceededReducerWork,
// replaySucceededReducerDomain, and the admin reopen compose it, so the lists
// cannot drift.
//
// It is a function of the closed-vocabulary reason, not a constant, so the
// compiler forces every composer to declare its own reason (#11615): a
// shared constant could not hardcode one reason for all callers. The reason
// is embedded as a validated literal (never a bind parameter) so composers
// keep their own WHERE arg numbering after $1, the reopen timestamp.
func ReopenSucceededReducerSetClause(reason telemetry.RequeueReason) string {
	return `status = 'pending',
    attempt_count = 0,
    replay_attempt_baseline = 0,
    container_image_identity_v2_authorized_status = CASE
        WHEN container_image_identity_v2_required THEN 'pending'
        ELSE ''
    END,
    container_image_identity_v3_authorized_status = CASE
        WHEN container_image_identity_v3_required THEN 'pending'
        ELSE ''
    END,
    lease_owner = NULL,
    claim_until = NULL,
    visible_at = $1,
    next_attempt_at = NULL,
    updated_at = $1,
    reopened_at = $1,
    ` + queuestore.RequeueReasonSetAssignment(reason.SQLLiteral()) + `,
    failure_class = NULL,
    failure_message = NULL,
    failure_details = NULL`
}

// reopenSucceededReducerWork builds the single-row succeeded-to-pending
// reopen for one reason. It resets reopened_at to the reopen timestamp ($1)
// alongside attempt_count -- both mark the start of a fresh repair cycle --
// but never touches created_at, which stays the row's original enqueue time
// for every other consumer of Intent.EnqueuedAt (see migration 088's doc
// comment). It also zeroes replay_attempt_baseline (#11184) so a reopened
// row never inherits a stale baseline that would grant unearned retries.
func reopenSucceededReducerWork(reason telemetry.RequeueReason) string {
	return `
UPDATE fact_work_items
SET ` + ReopenSucceededReducerSetClause(reason) + `
WHERE work_item_id = $2
  AND stage = 'reducer'
  AND status = 'succeeded'
`
}

// reopenSucceededReducerWorkBatch builds the ordered set-based
// succeeded-to-pending reopen for one reason (#11942 Stage 2A). The locked CTE
// acquires FOR NO KEY UPDATE row locks strictly in ascending work_item_id
// COLLATE "C" order (Lock-Order Rule L1, #11728) before the outer UPDATE
// modifies rows, preventing 40P01 deadlocks between concurrent whole and
// targeted reopen passes. Under Read Committed, EvalPlanQual re-evaluates the
// locked CTE's stage/status predicates on any row committed concurrently, and
// the outer UPDATE re-asserts them as a second guard.
func reopenSucceededReducerWorkBatch(reason telemetry.RequeueReason) string {
	return `
WITH locked AS (
    SELECT work_item_id
    FROM fact_work_items
    WHERE work_item_id = ANY($2::text[])
      AND stage = 'reducer'
      AND status = 'succeeded'
    ORDER BY work_item_id COLLATE "C" ASC
    FOR NO KEY UPDATE
)
UPDATE fact_work_items AS f
SET ` + ReopenSucceededReducerSetClause(reason) + `
FROM locked
WHERE f.work_item_id = locked.work_item_id
  AND f.stage = 'reducer'
  AND f.status = 'succeeded'
`
}

// ReopenSucceededBatch moves a slice of succeeded reducer work items back to
// pending in ordered set-based batches (#11942 Stage 2A), preserving Lock-Order
// Rule L1 (ascending work_item_id COLLATE "C" order) and Read Committed
// EvalPlanQual recheck. Returns the exact count of rows transitioned from
// 'succeeded' to 'pending'.
func (q ReducerQueue) ReopenSucceededBatch(
	ctx context.Context,
	workItemIDs []string,
	reason telemetry.RequeueReason,
) (int64, error) {
	if err := q.validateDB(); err != nil {
		return 0, err
	}
	if err := reason.Validate(); err != nil {
		return 0, fmt.Errorf("reopen succeeded reducer work batch: %w", err)
	}
	if len(workItemIDs) == 0 {
		return 0, nil
	}
	sorted := make([]string, 0, len(workItemIDs))
	for _, id := range workItemIDs {
		if strings.TrimSpace(id) == "" {
			return 0, errors.New("reducer work item id is required")
		}
		sorted = append(sorted, id)
	}
	sort.Strings(sorted)
	deduped := sorted[:0]
	for _, id := range sorted {
		if len(deduped) == 0 || deduped[len(deduped)-1] != id {
			deduped = append(deduped, id)
		}
	}

	now := q.now()
	query := reopenSucceededReducerWorkBatch(reason)
	var totalTransitioned int64
	for start := 0; start < len(deduped); start += reopenSucceededBatchSize {
		end := min(start+reopenSucceededBatchSize, len(deduped))
		result, err := q.database.ExecContext(ctx, query, now, array.StringArray(deduped[start:end]))
		if err != nil {
			return 0, fmt.Errorf("reopen succeeded reducer work: %w", err)
		}
		rowsAffected, err := result.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("reopen succeeded reducer work: rows affected: %w", err)
		}
		totalTransitioned += rowsAffected
	}
	if totalTransitioned > 0 {
		if err := wake.NotifyReducerDomains(ctx, q.database); err != nil {
			return 0, fmt.Errorf("notify reopened reducer work: %w", err)
		}
	}
	return totalTransitioned, nil
}

// replaySucceededReducerDomain builds ReopenSucceeded's domain-wide sibling
// for one reason (see reopenSucceededReducerWork's doc comment for why
// reopened_at resets here too).
func replaySucceededReducerDomain(reason telemetry.RequeueReason) string {
	return `
UPDATE fact_work_items
SET ` + ReopenSucceededReducerSetClause(reason) + `
WHERE scope_id = $2
  AND generation_id = $3
  AND domain = $4
  AND stage = 'reducer'
  AND status = 'succeeded'
`
}

// CountInFlightByDomain returns the number of reducer work items for one domain
// that have not yet reached a terminal status.
func (q ReducerQueue) CountInFlightByDomain(
	ctx context.Context,
	domain reducercontract.Domain,
) (int, error) {
	if err := q.validateDB(); err != nil {
		return 0, err
	}
	if err := domain.Validate(); err != nil {
		return 0, fmt.Errorf("count in-flight reducer work: %w", err)
	}

	rows, err := q.database.QueryContext(
		ctx,
		countInFlightReducerWorkByDomainQuery,
		string(domain),
	)
	if err != nil {
		return 0, fmt.Errorf("count in-flight reducer work: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, fmt.Errorf("count in-flight reducer work: %w", err)
		}
		return 0, errors.New("count in-flight reducer work: missing count row")
	}

	var count int
	if err := rows.Scan(&count); err != nil {
		return 0, fmt.Errorf("count in-flight reducer work: %w", err)
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("count in-flight reducer work: %w", err)
	}

	return count, nil
}

func (q ReducerQueue) validateDB() error {
	if q.database == nil {
		return errors.New("reducer queue database is required")
	}

	return nil
}
