// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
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

func (q ReducerQueue) claimBatchOnce(ctx context.Context, limit int) ([]reducercontract.Intent, error) {
	now := q.now()
	rows, err := q.database.QueryContext(
		ctx,
		ClaimReducerWorkBatchQuery,
		now,
		q.claimDomainFilters(),
		q.LeaseOwner,
		now.Add(q.LeaseDuration),
		limit,
	)
	if err != nil {
		if IsReducerLiveLeaseConflict(err) {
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
		intent, err := ScanReducerIntent(rows)
		if err != nil {
			return nil, fmt.Errorf("batch claim scan: %w", err)
		}
		intents = append(intents, intent)
	}
	if err := rows.Err(); err != nil {
		if IsReducerLiveLeaseConflict(err) {
			q.noteReducerLiveLeaseConflict(ctx, telemetry.LiveLeaseConflictClaimModeBatch, err)
			return nil, nil
		}
		return nil, fmt.Errorf("batch claim reducer work: %w", err)
	}
	// BatchClaimSize stays a service-layer emission (runBatchConcurrent
	// records it once per ClaimBatch with queue=reducer, including the
	// early-return conflict path). The batch-claim funnel census runs
	// asynchronously out-of-band via SampleClaimBatchFunnel (#12919), never
	// synchronously inside ClaimBatch.
	// #10581: one reserved-slot outcome per non-empty batch.
	q.emitReservedSlotClaim(ctx, intents)
	// #11228: count rows claimed at the backstop with their wait row
	// still present (telemetry only; never fails the claim).
	q.recordBackstopClaims(ctx, intents)

	return intents, nil
}

// Claim-row scanning for the reducer queue: the batch-claim query (which the
// single-item Claim also runs, with limit 1) has one column shape and one
// scanner.

// ClaimedAtValue returns the intent's claim timestamp in UTC for lease-fence comparisons.
func ClaimedAtValue(intent reducercontract.Intent) time.Time {
	if intent.ClaimedAt == nil {
		return time.Time{}
	}
	return intent.ClaimedAt.UTC()
}

// ScanReducerIntent scans one claimed reducer work row into an Intent.
func ScanReducerIntent(rows db.Rows) (reducercontract.Intent, error) {
	var intentID string
	var scopeID string
	var generationID string
	var domain string
	var attemptCount int
	// #11184: the claim carries the replay baseline the last replay set so
	// Fail can subtract it from the retry budget and the backoff input.
	var replayBaseline int64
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
		&replayBaseline,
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

	domainValue, err := reducercontract.ParseDomain(domain)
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
		IntentID:     intentID,
		ScopeID:      scopeID,
		GenerationID: generationID,
		SourceSystem: sourceSystem,
		Domain:       domainValue,
		Cause:        reason,
		AttemptCount: attemptCount,
		// #11184: the baseline rides the claim so the first failure after
		// a replay retries against a fresh budget instead of dead-lettering.
		ReplayAttemptBaseline: int(replayBaseline),
		ClaimEpoch:            claimEpoch,
		EntityKeys:            nil,
		RelatedScopeIDs:       []string{scopeID},
		Payload:               intentPayload,
		Status:                reducercontract.IntentStatusClaimed,
		EnqueuedAt:            enqueuedAt.UTC(),
		AvailableAt:           availableAt.UTC(),
		CycleStartedAt:        cycleStartedAt.UTC(),
		ClaimedAt:             &claimedAt,
		RequeueReason:         requeueReason.String,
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
