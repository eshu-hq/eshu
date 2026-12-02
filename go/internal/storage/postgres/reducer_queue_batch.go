// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/cicdrun"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/metric"
)

// ClaimBatch claims up to limit reducer work items in a single Postgres
// round-trip using FOR UPDATE SKIP LOCKED. Implements reducer.BatchWorkSource.
func (q ReducerQueue) ClaimBatch(ctx context.Context, limit int) ([]reducercontract.Intent, error) {
	if err := q.validateClaim(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 16
	}

	now := q.now()
	// #10565 box 6 (F3): capture the funnel census BEFORE the claim commits
	// so the counts describe pre-claim membership — the claim that just
	// ran — instead of the post-claim residual its own leases would fence
	// out. Read-only (no locks), best-effort, skipped without instruments.
	funnel, funnelOK := q.captureClaimBatchFunnel(ctx, now)
	rows, err := q.database.QueryContext(
		ctx,
		claimReducerWorkBatchQuery,
		now,
		q.claimDomainFilters(),
		q.LeaseOwner,
		now.Add(q.LeaseDuration),
		q.RequireProjectorDrainBeforeClaim,
		q.ExpectedSourceLocalProjectors,
		q.semanticEntityClaimLimit(),
		limit,
	)
	if err != nil {
		if isReducerLiveLeaseConflict(err) {
			// The batch claim restricts candidates to one representative row per
			// conflict key, so it does not race itself; this only fires if a
			// concurrent single-claim worker took a sibling on the same key
			// first. The whole batch statement rolled back — return empty and let
			// the next poll re-claim (#4137).
			q.noteReducerLiveLeaseConflict(ctx, telemetry.LiveLeaseConflictClaimModeBatch, err)
			return nil, nil
		}
		return nil, fmt.Errorf("batch claim reducer work: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var intents []reducercontract.Intent
	for rows.Next() {
		intent, err := scanReducerIntent(rows)
		if err != nil {
			return nil, fmt.Errorf("batch claim scan: %w", err)
		}
		intents = append(intents, intent)
	}
	if err := rows.Err(); err != nil {
		if isReducerLiveLeaseConflict(err) {
			q.noteReducerLiveLeaseConflict(ctx, telemetry.LiveLeaseConflictClaimModeBatch, err)
			return nil, nil
		}
		return nil, fmt.Errorf("batch claim reducer work: %w", err)
	}
	// #10565 box 6: emit the pre-claim funnel census against the batch this
	// claim admitted. BatchClaimSize stays a service-layer emission
	// (runBatchConcurrent records it once per ClaimBatch with
	// queue=reducer, including the early-return conflict path): recording
	// it here too would double-count every production claim (F4).
	// The census describes the claim admitted (candidates in,
	// representatives after the fence, drops
	// by reason). Best-effort and lock-free; a rolled-back claim returns
	// above and drops its census with it.
	q.emitClaimBatchFunnel(ctx, funnel, funnelOK, len(intents), limit)
	// #10581: one reserved-slot outcome per non-empty batch, so an
	// operator can see the #10568 slot engaging (reserved_used) versus
	// falling back to the rest arm (fallback) without a per-row label.
	q.emitReservedSlotClaim(ctx, intents)
	// #11228: count rows claimed at the backstop with their wait row
	// still present (telemetry only; never fails the claim).
	q.recordBackstopClaims(ctx, intents)

	return intents, nil
}

// emitReservedSlotClaim records one #10581 reserved-slot outcome for the
// batch ClaimBatch just admitted: reserved_used when the batch carries at
// least one eshu_search_document row, fallback when a non-empty batch
// carries none. Empty batches record nothing, so idle polls never inflate
// the fallback series. The claim statement is untouched: this only reads
// the admitted intents, so ordering, fencing, and lease behavior are
// unchanged with or without instruments wired.
func (q ReducerQueue) emitReservedSlotClaim(ctx context.Context, intents []reducercontract.Intent) {
	if len(intents) == 0 {
		return
	}
	inst := q.Instruments
	if inst == nil || inst.ReservedSlotClaims == nil {
		return
	}
	outcome := telemetry.ReservedSlotOutcomeFallback
	for _, intent := range intents {
		if intent.Domain == reducercontract.DomainEshuSearchDocument {
			outcome = telemetry.ReservedSlotOutcomeUsed
			break
		}
	}
	inst.ReservedSlotClaims.Add(ctx, 1, metric.WithAttributes(telemetry.AttrOutcome(outcome)))
}

// AckBatch acknowledges multiple claimed reducer work items. Target-domain
// rows use exact claim epochs; mixed-domain batches use one exact target update
// and one legacy update so unrelated success cannot mask a fully stale target
// subset. Refresh-producer items (issue #6785) are ACKed per domain with a
// same-statement completion event covering only the emit-gated ids.
// Implements reducer.BatchWorkSink.
func (q ReducerQueue) AckBatch(ctx context.Context, intents []reducercontract.Intent, results []reducercontract.Result) error {
	if err := q.validateClaim(); err != nil {
		return err
	}
	if len(intents) == 0 {
		return nil
	}

	now := q.now()

	split, err := splitReducerAckBatchIntents(intents)
	if err != nil {
		return err
	}
	targetIntents, cicdIntents, unrelatedIntents := split.target, split.cicd, split.unrelated

	// results rides parallel to intents at the service call site; a missing
	// entry fails open to emit (a bounded spurious refresh beats a silent
	// missed one), while a paired zero Result still suppresses. The result is
	// keyed off the position the SURVIVING claim held: a lease reclaim puts two
	// claims of one work item in the batch, and pairing the winner with the
	// superseded run's result would drop a refresh the winner earned (#6162).
	resultByID := make(map[string]reducercontract.Result, len(split.keptResultIndexByID))
	for intentID, position := range split.keptResultIndexByID {
		if position >= len(results) {
			continue
		}
		resultByID[intentID] = results[position]
	}

	claimRejected := split.supersededClaims > 0
	// keptCommitted tracks whether every surviving claim's UPDATE matched
	// its row. The Service reports a surviving item as succeeded only when
	// this holds: a shortfall means some surviving claim was stale too, and
	// naming those items succeeded would be a false success (#8007).
	keptCommitted := true

	unrelatedIntents, refreshGroups := splitValueFlowRefreshAckIntents(unrelatedIntents, resultByID)
	for _, group := range refreshGroups {
		if group.domain == reducer.DomainWorkloadMaterialization { // #8169 catalog re-trigger
			complete, err := q.ackWorkloadMaterializationGroup(ctx, now, group)
			if err != nil {
				return err
			}
			if !complete {
				claimRejected, keptCommitted = true, false
			}
			continue
		}
		query, args := ackValueFlowRefreshProducerReducerWorkBatchQuery(
			now,
			q.LeaseOwner,
			string(group.domain),
			group.ids,
			group.claimedAts,
			group.emitIDs,
		)
		result, err := q.database.ExecContext(ctx, query, args...)
		if err != nil {
			return fmt.Errorf(
				"batch ack reducer work (%d %s items): %w",
				len(group.ids),
				group.domain,
				err,
			)
		}
		rowsAffected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("batch ack reducer work: rows affected: %w", err)
		}
		if rowsAffected != int64(len(group.ids)) {
			claimRejected = true
			keptCommitted = false
		}
	}

	if ok, err := q.ackBatchCompletionProducers(ctx, now, targetIntents, cicdIntents, resultByID); err != nil {
		return err
	} else if !ok {
		claimRejected, keptCommitted = true, false
	}

	sciIntents, unrelatedIntents := splitSupplyChainImpactInterestIntents(unrelatedIntents, resultByID)
	if len(sciIntents) > 0 {
		matched, err := q.ackSupplyChainImpactBatch(ctx, now, sciIntents, resultByID)
		if err != nil {
			return err
		}
		if matched != int64(len(sciIntents)) {
			claimRejected, keptCommitted = true, false
		}
	}

	if len(unrelatedIntents) > 0 {
		ids := make([]string, 0, len(unrelatedIntents))
		claimedAt := make([]time.Time, 0, len(unrelatedIntents))
		for _, intent := range unrelatedIntents {
			ids = append(ids, intent.IntentID)
			claimedAt = append(claimedAt, claimedAtValue(intent))
		}

		query := ackReducerWorkBatchQuery()

		matched, err := queryTerminalMatchCount(ctx, q.database,
			fmt.Sprintf("batch ack reducer work (%d unrelated items)", len(unrelatedIntents)),
			query, now, q.LeaseOwner, ids, claimedAt)
		if err != nil {
			return err
		}
		if matched != int64(len(unrelatedIntents)) {
			claimRejected = true
			keptCommitted = false
		}
	}

	if claimRejected {
		// A batch that dropped superseded claims names them, so the Service
		// can log each dropped claim as ack_claim_rejected and each
		// committed survivor as succeeded instead of mapping one error onto
		// the whole flush (#8007). A rejection with no supersession keeps
		// the bare error and the existing all-unknown telemetry.
		if len(split.superseded) > 0 {
			return &reducer.BatchAckSupersededError{
				Superseded:    append([]reducercontract.Intent(nil), split.superseded...),
				KeptCommitted: keptCommitted,
			}
		}
		return ErrReducerClaimRejected
	}

	// #10876: terminal producer ACKs reopen the waits that named them.
	if err := wakeProducerTerminalAfterAck(ctx, q.database, q.Instruments, intents, now); err != nil {
		return fmt.Errorf("wake waiting items after batch ack: %w", err)
	}

	return nil
}

func (q ReducerQueue) ackBatchCompletionProducers(
	ctx context.Context,
	now time.Time,
	targetIntents []reducercontract.Intent,
	cicdIntents []reducercontract.Intent,
	resultByID map[string]reducercontract.Result,
) (bool, error) {
	allMatched := true
	if len(targetIntents) > 0 {
		emitIDs := identityCompletionEmitIDs(targetIntents, resultByID)
		query, args := ackContainerImageIdentityReducerWorkBatchQueryWithKeys(
			now, q.LeaseOwner, targetIntents, emitIDs, mergeEmittingChangedKeys(emitIDs, resultByID),
		)
		result, err := q.database.ExecContext(ctx, query, args...)
		if err != nil {
			return false, fmt.Errorf("batch ack reducer work (%d target items): %w", len(targetIntents), err)
		}
		rowsAffected, err := result.RowsAffected()
		if err != nil {
			return false, fmt.Errorf("batch ack reducer work: rows affected: %w", err)
		}
		if rowsAffected != int64(len(targetIntents)) {
			allMatched = false
		}
	}
	if len(cicdIntents) > 0 {
		emitIDs := cicdCompletionEmitIDs(cicdIntents, resultByID)
		query, args := ackCICDRunCorrelationReducerWorkBatchQueryWithKeys(
			now, q.LeaseOwner, cicdIntents, emitIDs, mergeEmittingChangedKeys(emitIDs, resultByID),
		)
		result, err := q.database.ExecContext(ctx, query, args...)
		if err != nil {
			return false, fmt.Errorf("batch ack reducer work (%d CI/CD items): %w", len(cicdIntents), err)
		}
		rowsAffected, err := result.RowsAffected()
		if err != nil {
			return false, fmt.Errorf("batch ack reducer CI/CD work: rows affected: %w", err)
		}
		if rowsAffected != int64(len(cicdIntents)) {
			allMatched = false
		}
	}
	return allMatched, nil
}

func ackCICDRunCorrelationReducerWorkBatchQuery(
	now time.Time,
	leaseOwner string,
	intents []reducercontract.Intent,
	emitIDs []string,
) (string, []any) {
	return ackCICDRunCorrelationReducerWorkBatchQueryWithKeys(
		now, leaseOwner, intents, emitIDs,
		reducercontract.CrossScopeChangedKeys{
			Digests: []string{}, ImageRefs: []string{}, RepositoryIDs: []string{}, Unbounded: true,
		},
	)
}

func ackCICDRunCorrelationReducerWorkBatchQueryWithKeys(
	now time.Time,
	leaseOwner string,
	intents []reducercontract.Intent,
	emitIDs []string,
	changedKeys reducercontract.CrossScopeChangedKeys,
) (string, []any) {
	ids := make([]string, 0, len(intents))
	claimedAt := make([]time.Time, 0, len(intents))
	for _, intent := range intents {
		ids = append(ids, intent.IntentID)
		claimedAt = append(claimedAt, claimedAtValue(intent))
	}
	return `
WITH requested AS MATERIALIZED (
    SELECT id, claimed_at, 'reducer'::text AS expected_stage,
           'ci_cd_run_correlation'::text AS expected_domain
	FROM unnest($3::text[], $4::timestamptz[]) AS input(id, claimed_at)
	GROUP BY id, claimed_at
    ORDER BY id COLLATE "C"
), locked_work AS MATERIALIZED (
    SELECT lookup.work_item_id, lookup.owed, lookup.owed_prior
    FROM requested
    CROSS JOIN LATERAL (
        SELECT work_item_id,
               COALESCE(payload->>'` + cicdrun.PayloadKeyCompletionOwed + `', '') = 'true' AS owed,
               (COALESCE(payload->>'` + cicdrun.PayloadKeyCompletionOwed + `', '') = 'true'
                AND COALESCE(payload->>'` + cicdrun.PayloadKeyCompletionOwedAttempt + `', '')
                    <> to_char(requested.claimed_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')) AS owed_prior
        FROM fact_work_items
        WHERE work_item_id = requested.id
          AND stage = requested.expected_stage
          AND domain = requested.expected_domain
          AND lease_owner = $2
          AND status IN ('claimed', 'running')
		  AND claim_until > clock_timestamp()
		  AND last_attempt_at = requested.claimed_at
        FOR NO KEY UPDATE
    ) AS lookup
), acknowledged AS MATERIALIZED (
UPDATE fact_work_items AS work
SET status = 'succeeded',
    cross_scope_completion_ack_epoch = cross_scope_completion_ack_epoch + 1,
    payload = CASE
        WHEN work.cross_scope_replay_required AND (work.work_item_id = ANY($5::text[]) OR COALESCE(work.payload->>'` + cicdrun.PayloadKeyCompletionOwed + `', '') = 'true')
            THEN jsonb_set(work.payload, '{` + cicdrun.PayloadKeyCompletionOwed + `}', 'true'::jsonb, TRUE)
        WHEN work.cross_scope_replay_required THEN work.payload
        ELSE work.payload - '` + cicdrun.PayloadKeyCompletionOwed + `' - '` + cicdrun.PayloadKeyCompletionOwedAttempt + `'
    END,
    lease_owner = NULL,
    claim_until = NULL,
    visible_at = NULL,
    updated_at = $1,
    failure_class = NULL,
    failure_message = NULL,
    failure_details = NULL
WHERE work.work_item_id IN (SELECT work_item_id FROM locked_work)
  AND (SELECT count(*) FROM locked_work) > 0
RETURNING work.work_item_id, work.status
), emission_clock AS MATERIALIZED (
    SELECT clock_timestamp() AS emitted_at
), emitted AS (
INSERT INTO cross_scope_completion_events (
    producer_domain, producer_item_count, status,
    visible_at, created_at, updated_at,
    changed_digests, changed_image_refs, changed_repository_ids, changed_keys_unbounded
)
SELECT 'ci_cd_run_correlation', count(*)::BIGINT, 'pending',
       emission_clock.emitted_at + INTERVAL '250 milliseconds',
       emission_clock.emitted_at, emission_clock.emitted_at,
       CASE WHEN ($9::boolean OR bool_or(locked_work.owed_prior OR (locked_work.owed AND NOT COALESCE(acknowledged.work_item_id = ANY($5::text[]), FALSE)))) THEN '{}'::text[] ELSE $6::text[] END,
       CASE WHEN ($9::boolean OR bool_or(locked_work.owed_prior OR (locked_work.owed AND NOT COALESCE(acknowledged.work_item_id = ANY($5::text[]), FALSE)))) THEN '{}'::text[] ELSE $7::text[] END,
       CASE WHEN ($9::boolean OR bool_or(locked_work.owed_prior OR (locked_work.owed AND NOT COALESCE(acknowledged.work_item_id = ANY($5::text[]), FALSE)))) THEN '{}'::text[] ELSE $8::text[] END,
       ($9::boolean OR bool_or(locked_work.owed_prior OR (locked_work.owed AND NOT COALESCE(acknowledged.work_item_id = ANY($5::text[]), FALSE))))
FROM acknowledged
JOIN locked_work ON locked_work.work_item_id = acknowledged.work_item_id
CROSS JOIN emission_clock
WHERE acknowledged.status = 'succeeded'
  AND (acknowledged.work_item_id = ANY($5::text[]) OR locked_work.owed)
GROUP BY emission_clock.emitted_at
ON CONFLICT (producer_domain) WHERE status IN ('pending', 'retrying') DO UPDATE SET
    producer_item_count = cross_scope_completion_events.producer_item_count + EXCLUDED.producer_item_count,
    visible_at = CASE
        WHEN cross_scope_completion_events.status = 'retrying'
            THEN cross_scope_completion_events.visible_at
        ELSE LEAST(cross_scope_completion_events.created_at + INTERVAL '2 seconds', EXCLUDED.visible_at)
    END,
    ` + reducercontract.CrossScopeCompletionMergeKeysSQL + `,
    updated_at = EXCLUDED.updated_at
RETURNING 1
)` + ",\n" + reducerQueueLeaseClearCTE + `
SELECT 1 FROM acknowledged
`, []any{
			now, leaseOwner, ids, claimedAt, emitIDs,
			changedKeys.Digests, changedKeys.ImageRefs, changedKeys.RepositoryIDs, changedKeys.Unbounded,
		}
}

func ackReducerWorkBatchQuery() string {
	return `
WITH requested AS MATERIALIZED (
	SELECT id, claimed_at
	FROM unnest($3::text[], $4::timestamptz[]) AS input(id, claimed_at)
	GROUP BY id, claimed_at
),
locked_work AS MATERIALIZED (
    SELECT work_item_id
	FROM fact_work_items
	JOIN requested ON requested.id = fact_work_items.work_item_id
	WHERE last_attempt_at = requested.claimed_at
      AND stage = 'reducer'
      AND lease_owner = $2
      AND status IN ('claimed', 'running')
	  AND claim_until > clock_timestamp()
    ORDER BY work_item_id COLLATE "C"
    FOR NO KEY UPDATE
),
-- #10879 phase 1: the main update is fenced in done so the lease mirror is
-- cleared in the same statement (main row first, then the lease row).
done AS (
UPDATE fact_work_items
SET status = 'succeeded',
    provenance_edge_identity_upgrade_required = FALSE,
    lease_owner = NULL,
    claim_until = NULL,
    visible_at = NULL,
    updated_at = $1,
    failure_class = NULL,
    failure_message = NULL,
    failure_details = NULL
WHERE work_item_id IN (SELECT work_item_id FROM locked_work)
  AND (SELECT count(*) FROM locked_work) > 0
    RETURNING work_item_id
),
cleared_leases AS (
DELETE FROM fact_work_item_leases AS lease
USING done
WHERE lease.work_item_id = done.work_item_id
)
SELECT (SELECT count(*) FROM done) AS matched
`
}

// FailBatch marks multiple claimed reducer work items as failed in a single
// round-trip. Each intent is failed with its corresponding error.
func (q ReducerQueue) FailBatch(ctx context.Context, intents []reducercontract.Intent, causes []error) error {
	if err := q.validateClaim(); err != nil {
		return err
	}
	if len(intents) == 0 {
		return nil
	}

	now := q.now()
	for i, intent := range intents {
		cause := causes[i]
		if cause == nil {
			continue
		}
		if err := q.failIntent(ctx, intent, cause); err != nil {
			return fmt.Errorf("batch fail item %d (%s): %w", i, intent.IntentID, err)
		}
	}
	_ = now // used by individual failIntent calls via q.now()
	return nil
}
