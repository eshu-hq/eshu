// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// reducerClaimConflictAttempts bounds how many times Claim or ClaimBatch runs
// its claim statement when Postgres aborts it with a deadlock (40P01) or
// serialization failure (40001). Each claim statement is atomic, so an
// aborted attempt changes nothing (#12143).
const reducerClaimConflictAttempts = 3

// defaultReducerClaimConflictBackoff is the base retry delay when
// ReducerQueue.ClaimConflictBackoff is unset.
const defaultReducerClaimConflictBackoff = 25 * time.Millisecond

// claimConflictDelay returns attempt*base plus jitter in [0, base).
func (q ReducerQueue) claimConflictDelay(attempt int) time.Duration {
	base := q.ClaimConflictBackoff
	if base <= 0 {
		base = defaultReducerClaimConflictBackoff
	}
	jitter := time.Duration(q.jitterSource()() * float64(base))
	return time.Duration(attempt)*base + jitter
}

// recordClaimConflictRetry emits the shared claim-conflict retry counter
// (queue="reducer") and a warning log carrying the bounded failure_class so
// operators can join retries to Postgres deadlock/serialization logs.
func (q ReducerQueue) recordClaimConflictRetry(ctx context.Context, class string, attempt int, err error) {
	if q.Instruments != nil && q.Instruments.QueueClaimConflictRetries != nil {
		q.Instruments.QueueClaimConflictRetries.Add(ctx, 1, metric.WithAttributes(
			attribute.String("queue", "reducer"),
			attribute.String(telemetry.MetricDimensionFailureClass, class),
		))
	}
	logger := q.Logger
	if logger == nil {
		logger = slog.Default()
	}
	logger.WarnContext(ctx, "reducer claim conflict; retrying claim",
		slog.String("queue", "reducer"),
		slog.String(telemetry.LogKeyFailureClass, class),
		slog.Int("attempt", attempt),
		slog.Int("max_attempts", reducerClaimConflictAttempts),
		slog.String("lease_owner", q.LeaseOwner),
		slog.String("error", err.Error()),
	)
}

func (q ReducerQueue) claimOnce(ctx context.Context) (reducercontract.Intent, bool, error) {
	now := q.now()
	rows, err := q.database.QueryContext(
		ctx,
		claimReducerWorkQuery,
		now,
		q.claimDomainFilters(),
		q.LeaseOwner,
		now.Add(q.LeaseDuration),
		q.RequireProjectorDrainBeforeClaim,
		q.ExpectedSourceLocalProjectors,
		q.semanticEntityClaimLimit(),
	)
	if err != nil {
		if isReducerLiveLeaseConflict(err) {
			// A concurrent claimer already holds the live lease on this
			// conflict key; defer rather than double-claim (#4137).
			q.noteReducerLiveLeaseConflict(ctx, telemetry.LiveLeaseConflictClaimModeSingle, err)
			return reducercontract.Intent{}, false, nil
		}
		return reducercontract.Intent{}, false, fmt.Errorf("claim reducer work: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			if isReducerLiveLeaseConflict(err) {
				q.noteReducerLiveLeaseConflict(ctx, telemetry.LiveLeaseConflictClaimModeSingle, err)
				return reducercontract.Intent{}, false, nil
			}
			return reducercontract.Intent{}, false, fmt.Errorf("claim reducer work: %w", err)
		}
		return reducercontract.Intent{}, false, nil
	}

	intent, err := scanReducerIntent(rows)
	if err != nil {
		return reducercontract.Intent{}, false, fmt.Errorf("claim reducer work: %w", err)
	}
	if err := rows.Err(); err != nil {
		if isReducerLiveLeaseConflict(err) {
			q.noteReducerLiveLeaseConflict(ctx, telemetry.LiveLeaseConflictClaimModeSingle, err)
			return reducercontract.Intent{}, false, nil
		}
		return reducercontract.Intent{}, false, fmt.Errorf("claim reducer work: %w", err)
	}
	_ = rows.Close() // #11228: free the connection for the backstop-exit probe
	return q.noteBackstopClaim(ctx, intent), true, nil
}

func (q ReducerQueue) claimBatchOnce(ctx context.Context, limit int) ([]reducercontract.Intent, error) {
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
			// A concurrent claimer committed a sibling on the same conflict key
			// between our snapshot and UPDATE. The whole batch statement rolled
			// back — return empty and let the next poll re-claim (#4137).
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
	q.emitClaimBatchFunnel(ctx, funnel, funnelOK, len(intents), limit)
	// #10581: one reserved-slot outcome per non-empty batch.
	q.emitReservedSlotClaim(ctx, intents)
	// #11228: count rows claimed at the backstop with their wait row
	// still present (telemetry only; never fails the claim).
	q.recordBackstopClaims(ctx, intents)

	return intents, nil
}

// Claim-row scanning for the reducer queue: the single-claim and
// batch-claim queries share one column shape and one scanner, so a widened
// claim output stays byte-identical across both paths.

func claimedAtValue(intent reducercontract.Intent) time.Time {
	if intent.ClaimedAt == nil {
		return time.Time{}
	}
	return intent.ClaimedAt.UTC()
}

func scanReducerIntent(rows db.Rows) (reducercontract.Intent, error) {
	var intentID string
	var scopeID string
	var generationID string
	var domain string
	var attemptCount int
	var claimEpoch int64
	var enqueuedAt time.Time
	var availableAt time.Time
	var cycleStartedAt time.Time
	var claimedAt time.Time
	// #11075: the claim carries the prior verdict's failure evidence so a
	// deferred handler keeps its deferral anchor across retries. COALESCE
	// in the claim queries keeps all three non-NULL.
	var failureClass string
	var failureMessage string
	var failureDetails string
	// #11615: the last requeue reason rides the claim read-only. NULL means
	// the row was never requeued and reads as legacy_unclassified.
	var requeueReason sql.NullString
	var rawPayload []byte

	if err := rows.Scan(
		&intentID,
		&scopeID,
		&generationID,
		&domain,
		&attemptCount,
		&claimEpoch,
		&enqueuedAt,
		&availableAt,
		&cycleStartedAt,
		&claimedAt,
		&failureClass,
		&failureMessage,
		&failureDetails,
		&requeueReason,
		&rawPayload,
	); err != nil {
		return reducercontract.Intent{}, err
	}

	payload, err := payloadstore.UnmarshalPayload(rawPayload)
	if err != nil {
		return reducercontract.Intent{}, err
	}

	entityKey, _ := payload["entity_key"].(string)
	reason, _ := payload["reason"].(string)
	factID, _ := payload["fact_id"].(string)
	sourceSystem, _ := payload["source_system"].(string)
	intentPayload := make(map[string]any, len(payload))
	for key, value := range payload {
		intentPayload[key] = value
	}

	domainValue, err := reducer.ParseDomain(domain)
	if err != nil {
		return reducercontract.Intent{}, err
	}
	claimedAt = claimedAt.UTC()

	intent := reducercontract.Intent{
		// #11075: a prior verdict's failure evidence rides the claim so a
		// deferred handler keeps its deferral anchor across retries. Empty
		// means no prior verdict: the handler treats the evaluation as the
		// cycle's first deferral.
		Failure: func() *reducercontract.FailureRecord {
			if failureClass == "" {
				return nil
			}
			return &reducercontract.FailureRecord{
				FailureClass: failureClass,
				Message:      failureMessage,
				Details:      failureDetails,
			}
		}(),
		IntentID:        intentID,
		ScopeID:         scopeID,
		GenerationID:    generationID,
		SourceSystem:    sourceSystem,
		Domain:          domainValue,
		Cause:           reason,
		AttemptCount:    attemptCount,
		ClaimEpoch:      claimEpoch,
		EntityKeys:      nil,
		RelatedScopeIDs: []string{scopeID},
		Payload:         intentPayload,
		Status:          reducer.IntentStatusClaimed,
		EnqueuedAt:      enqueuedAt.UTC(),
		AvailableAt:     availableAt.UTC(),
		CycleStartedAt:  cycleStartedAt.UTC(),
		ClaimedAt:       &claimedAt,
		RequeueReason:   requeueReason.String,
	}
	if entityKey != "" {
		intent.EntityKeys = []string{entityKey}
	}
	if reason == "" {
		intent.Cause = "projector emitted shared work"
	}
	if sourceSystem == "" {
		intent.SourceSystem = "unknown"
	}
	if factID != "" && len(intent.EntityKeys) == 0 {
		intent.EntityKeys = []string{factID}
	}
	if err := intent.Validate(); err != nil {
		return reducercontract.Intent{}, err
	}

	return intent, nil
}
