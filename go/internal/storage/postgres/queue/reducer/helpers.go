// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/recovery"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	queuestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue"
	"github.com/eshu-hq/eshu/go/internal/telemetry"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// ReducerLiveLeaseUniqueConstraint is the partial unique index (migration 005)
// that allows at most one live reducer lease per (conflict_domain, conflict_key).
const ReducerLiveLeaseUniqueConstraint = "fact_work_items_reducer_live_lease_uniq"

// IsReducerLiveLeaseConflict reports whether err is the unique-index violation
// that fences a second concurrent live lease on a conflict key (#4137,
// completing #3558). Under READ COMMITTED two genuinely simultaneous claimers
// can each pick a different pending sibling row before either commits; the
// database rejects the second claim with this specific constraint, and the
// claim path treats it as "no claimable work this call" — the sibling stays
// pending and the holder's lease governs the conflict key. The constraint name
// is matched explicitly so an unrelated unique violation is never swallowed.
func IsReducerLiveLeaseConflict(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) &&
		pgErr.Code == "23505" &&
		pgErr.ConstraintName == ReducerLiveLeaseUniqueConstraint
}

func (q ReducerQueue) claimDomainFilters() []string {
	domains := q.effectiveClaimDomains()
	if len(domains) == 0 {
		return nil
	}
	values := make([]string, 0, len(domains))
	for _, domain := range domains {
		values = append(values, string(domain))
	}
	return values
}

func (q ReducerQueue) effectiveClaimDomains() []reducercontract.Domain {
	if len(q.ClaimDomains) > 0 {
		return q.ClaimDomains
	}
	if q.ClaimDomain != "" {
		return []reducercontract.Domain{q.ClaimDomain}
	}
	return nil
}

func (q ReducerQueue) now() time.Time {
	if q.Now != nil {
		return q.Now().UTC()
	}

	return time.Now().UTC()
}

func (q ReducerQueue) retryDelay() time.Duration {
	if q.RetryDelay > 0 {
		return q.RetryDelay
	}

	return 30 * time.Second
}

// retryMaxDelay caps the exponential backoff term computed by failIntent.
// Zero/unset falls back to queuestore.DefaultRetryMaxDelayFallback (1 hour),
// matching runtime.RetryPolicyConfig's default.
func (q ReducerQueue) retryMaxDelay() time.Duration {
	if q.MaxRetryDelay > 0 {
		return q.MaxRetryDelay
	}

	return queuestore.DefaultRetryMaxDelayFallback
}

// jitterSource returns the configured JitterSource, defaulting to
// queuestore.DefaultJitterSource (math/rand/v2's global source) in
// production.
func (q ReducerQueue) jitterSource() func() float64 {
	if q.JitterSource != nil {
		return q.JitterSource
	}

	return queuestore.DefaultJitterSource
}

func (q ReducerQueue) maxAttempts() int {
	if q.MaxAttempts > 0 {
		return q.MaxAttempts
	}

	return 3
}

// effectiveRetryAttempts is the number of claims since the last replay that
// spent the retry budget: AttemptCount minus ReplayAttemptBaseline, clamped
// at 0 (#11184, the projector #11182 rule). A replayed row gets a new row's
// retries while AttemptCount stays the monotonic claim fence. A row never
// replayed has baseline 0, which is the pre-#11184 rule unchanged.
func effectiveRetryAttempts(intent reducercontract.Intent) int {
	effective := intent.AttemptCount - intent.ReplayAttemptBaseline
	if effective < 0 {
		return 0
	}
	return effective
}

// Retryable reports whether a failed intent still has attempt budget for another claim.
func (q ReducerQueue) Retryable(cause error, failureClass string, intent reducercontract.Intent) bool {
	if !reducercontract.IsRetryable(cause) {
		return false
	}
	if IsNonCountingReducerRetryFailureClass(failureClass) {
		return true
	}
	return effectiveRetryAttempts(intent) < q.maxAttempts()
}

// IsNonCountingReducerRetryFailureClass reports whether a failure class retries without consuming attempt budget.
func IsNonCountingReducerRetryFailureClass(failureClass string) bool {
	for _, class := range nonCountingReducerRetryFailureClasses {
		if failureClass == class {
			return true
		}
	}
	return false
}

func (q ReducerQueue) failIntent(
	ctx context.Context,
	intent reducercontract.Intent,
	cause error,
) error {
	now := q.now()

	// Retryable() consults both the canonical Retryable() authority and the
	// non-counting readiness class. Probe with a sentinel fallback so a
	// self-classifying cause is distinguishable from one that does not classify:
	// queuestore.QueueFailureMetadata only overrides the fallback when the
	// error implements FailureClass(), so a returned value other than the
	// sentinel means the cause curated its own class.
	probeClass, _, _ := queuestore.QueueFailureMetadata(cause, unclassifiedRetrySentinel)
	// #11109: resolve the shutdown-release triage (bounded cap flip, sticky
	// cap, bound-removed stickiness) before the retry decision, so a flipped
	// counting release runs the normal budget from the frozen attempt count.
	retryClass := resolveShutdownReleaseClass(intent, probeClass)
	willRetry := q.Retryable(cause, retryClass, intent)

	if willRetry {
		retryFailureClass, failureMessage, failureDetails, backoff := q.retryFailureParams(intent, cause, retryClass)
		delay, waitEntry, parkWait := waitingParkDelay(retryFailureClass, backoff)
		if parkWait && waitEntry.WakeSite == WaitingWakeSiteAudit {
			var nextDeferrals int
			delay, nextDeferrals = AuditWaitBackoff(intent, retryFailureClass, q.JitterFraction, q.jitterSource())
			failureDetails = appendAuditWaitDeferralMarker(failureDetails, nextDeferrals, intent.CycleStartedAt)
		}
		// #11000: the cross-scope producer class parks per producer
		// domain, else keeps the timer path; see crossScopeParkGate.
		parkDomains, parkWait, delay := crossScopeParkGate(retryFailureClass, cause, intent.Domain, parkWait, backoff, delay)
		args := []any{
			now,
			retryFailureClass,
			failureMessage,
			failureDetails,
			now.Add(delay),
			intent.IntentID,
			q.LeaseOwner,
		}
		// #11615: a counting retry consumes one attempt-budget retry
		// (retry_backoff); a non-counting readiness class parks without
		// consuming budget (readiness_wait). The detail stays in
		// failure_class; the reason answers which path re-pended the row.
		requeueReason := telemetry.RequeueReasonRetryBackoff
		if IsNonCountingReducerRetryFailureClass(retryFailureClass) {
			requeueReason = telemetry.RequeueReasonReadinessWait
		}
		query := RetryReducerWorkQuery
		target := intent.Domain == reducercontract.DomainContainerImageIdentity
		if target {
			query = RetryContainerImageIdentityReducerWorkQuery
			args = append(args, intent.ClaimEpoch)
		}
		args = append(args, ClaimedAtValue(intent), string(requeueReason))
		var parkPlan WaitingParkPlan
		if parkWait {
			parkPlan = PlanWaitingPark(intent, waitEntry, cause, parkDomains)
		}
		if len(parkPlan.Keys) > 0 {
			return q.RetryWithAtomicPark(ctx, intent, waitEntry, parkPlan, query, args, requeueReason, retryFailureClass, now)
		}
		matched, err := QueryTerminalMatchCount(ctx, q.database, "fail reducer work", query, args...)
		if err != nil {
			return err
		}
		if matched != 1 {
			return ErrReducerClaimRejected
		}
		q.recordRetryOutcome(ctx, requeueReason, retryFailureClass, matched)
		if parkPlan.Unrepresentable {
			recordWaitingKeyBounded(ctx, q.Instruments, waitingKeyBoundedReasonUnrepresentable)
		}
		return nil
	}

	// Dead-letter path: enrich the durable failure_class with an operator-facing
	// triage class. Retryable() stays the retry-decision authority; the triage
	// metadata only labels the outcome (issue #3514). A self-classifying error
	// still wins over the triage fallback class. The UPDATE also carries the
	// unsafe-replay set as its trailing array bind, so a flagged row that
	// failed safe reopens at fail time instead of dead-lettering (#11159).
	failureClass, failureMessage, failureDetails := queuestore.DeadLetterTriageMetadata(cause, "reduce_intent", reducercontract.IsRetryable(cause))
	// #11109: terminal rows always carry the original shutdown class, never bounded.
	failureClass = resolveDeadLetterShutdownClass(failureClass)
	args := []any{
		now,
		failureClass,
		failureMessage,
		failureDetails,
		intent.IntentID,
		q.LeaseOwner,
	}
	query := FailReducerWorkQuery
	target := intent.Domain == reducercontract.DomainContainerImageIdentity
	if target {
		query = FailContainerImageIdentityReducerWorkQuery
		args = append(args, intent.ClaimEpoch)
	}
	args = append(args, ClaimedAtValue(intent), recovery.UnsafeReplayFailureClasses())
	outcome, err := QueryFailOutcome(ctx, q.database, "fail reducer work", query, args...)
	if err != nil {
		return err
	}
	if outcome.Matched != 1 {
		return ErrReducerClaimRejected
	}
	if outcome.PostStatus == "pending" {
		// The flagged row failed safe and reopened at fail time: the rerun
		// is a cross-scope replay, never a dead letter.
		telemetry.RecordReducerRequeue(ctx, q.Instruments, telemetry.RequeueReasonCrossScopeReplay, 1)
		logger := q.Logger
		if logger == nil {
			logger = slog.Default()
		}
		logger.InfoContext(ctx, "flagged reducer work item reopened on safe terminal fail",
			slog.String("work_item_id", intent.IntentID),
			slog.String("domain", string(intent.Domain)),
			slog.String("failure_class", failureClass),
			slog.String("requeue_reason", string(telemetry.RequeueReasonCrossScopeReplay)),
		)
		return nil
	}
	if q.Instruments != nil && q.Instruments.QueueDeadLetters != nil {
		// Counted once, after the UPDATE reported exactly one row (#7386).
		q.Instruments.QueueDeadLetters.Add(ctx, 1, metric.WithAttributes(
			attribute.String("queue", "reducer"),
			telemetry.AttrFailureClass(queuestore.BoundedFailureClassLabel(failureClass)),
		))
	}
	if outcome.PostFlag {
		// The flagged row failed unsafe: it stays dead-lettered with its
		// replay debt preserved for a later force-replay.
		logger := q.Logger
		if logger == nil {
			logger = slog.Default()
		}
		logger.WarnContext(ctx, "flagged reducer work item dead-lettered with replay debt preserved",
			slog.String("work_item_id", intent.IntentID),
			slog.String("domain", string(intent.Domain)),
			slog.String("failure_class", failureClass),
			slog.Bool("cross_scope_replay_preserved", true),
		)
	}
	q.wakeAfterProducerTerminalDeadLetter(ctx, intent, failureClass, now)

	return nil
}

func (q ReducerQueue) recordRetryOutcome(
	ctx context.Context,
	requeueReason telemetry.RequeueReason,
	retryFailureClass string,
	matched int64,
) {
	telemetry.RecordReducerRequeue(ctx, q.Instruments, requeueReason, matched)
	if q.Instruments != nil && q.Instruments.ReducerRetrySurge != nil {
		q.Instruments.ReducerRetrySurge.Add(ctx, 1, metric.WithAttributes(
			telemetry.AttrFailureClass(retryFailureClass),
		))
	}
}

// ReducerWorkItemID derives the durable fact_work_items primary key for a
// reducer intent (#11215, arbiter verdict C). The single implementation lives
// in pgshared.ReducerWorkItemID so root, queue, and supply leaves cannot diverge.
var ReducerWorkItemID = pgshared.ReducerWorkItemID

// ReducerAckBatchSplit groups one ack batch by the ack statement each domain
// family needs, and records how many acks were dropped because a later claim
// of the same work item is present in the same batch.
type ReducerAckBatchSplit struct {
	Target    []reducercontract.Intent
	CICD      []reducercontract.Intent
	Unrelated []reducercontract.Intent

	// supersededClaims counts acks dropped in favour of a newer claim of the
	// same work item. A dropped ack carries a result that was never applied,
	// so AckBatch reports the batch as claim-rejected rather than succeeded.
	supersededClaims int

	// superseded holds the dropped claims, oldest first within each work
	// item. No UPDATE ever ran for them, so the Service can report each one
	// as ack_claim_rejected while logging the committed survivors as
	// succeeded (#8007).
	superseded []reducercontract.Intent

	// keptResultIndexByID maps each retained work item to the position its
	// surviving intent held in the input batch, so the caller can pair it with
	// the result that intent's handler produced. A batch carrying two claims of
	// one work item also carries two results, and the value-flow refresh emit
	// gate (#6785) must read the surviving claim's.
	keptResultIndexByID map[string]int
}

// SplitReducerAckBatchIntents routes one ack batch to the statement each
// domain family needs, collapsing repeats of a work item to a single ack.
//
// A batch can legitimately carry the same work item twice under two claim
// identities: a lease that expires while its handler is still running is
// re-claimed by this same process, both handlers finish, and both hand the
// acker a result. Only the newest claim still owns the row — the ack statements
// fence on last_attempt_at, the container-image epoch, and a live claim_until —
// so the older ack would match zero rows. This keeps the newest claim, drops
// the superseded one, and counts it, which makes AckBatch report the batch as
// claim-rejected. Failing the whole batch instead would discard the surviving
// ack too, and its error would not wrap reducercontract.ErrExecutionClaimRejected, so
// the batch acker would treat an ordinary lease race as fatal and stop the
// reducer (issue #6162).
//
// A repeat under two different domains is not a lease race. A work item id
// encodes its domain, so that pairing is an invariant violation and stays an
// error.
func SplitReducerAckBatchIntents(
	intents []reducercontract.Intent,
) (ReducerAckBatchSplit, error) {
	indexByID := make(map[string]int, len(intents))
	keptResultIndexByID := make(map[string]int, len(intents))
	kept := make([]reducercontract.Intent, 0, len(intents))
	supersededClaims := 0
	var superseded []reducercontract.Intent
	for position, intent := range intents {
		index, ok := indexByID[intent.IntentID]
		if !ok {
			indexByID[intent.IntentID] = len(kept)
			keptResultIndexByID[intent.IntentID] = position
			kept = append(kept, intent)
			continue
		}
		prior := kept[index]
		if prior.Domain != intent.Domain {
			return ReducerAckBatchSplit{}, fmt.Errorf(
				"batch ack reducer work item %q has conflicting domains %q and %q",
				intent.IntentID,
				prior.Domain,
				intent.Domain,
			)
		}
		if prior.ClaimEpoch == intent.ClaimEpoch &&
			sameClaimedAt(prior.ClaimedAt, intent.ClaimedAt) {
			continue
		}
		supersededClaims++
		if newerReducerClaim(intent, prior) {
			superseded = append(superseded, prior)
			kept[index] = intent
			keptResultIndexByID[intent.IntentID] = position
		} else {
			superseded = append(superseded, intent)
		}
	}

	split := ReducerAckBatchSplit{
		Target:              make([]reducercontract.Intent, 0, len(kept)),
		CICD:                make([]reducercontract.Intent, 0, len(kept)),
		Unrelated:           make([]reducercontract.Intent, 0, len(kept)),
		supersededClaims:    supersededClaims,
		superseded:          superseded,
		keptResultIndexByID: keptResultIndexByID,
	}
	for _, intent := range kept {
		switch intent.Domain {
		case reducercontract.DomainContainerImageIdentity:
			split.Target = append(split.Target, intent)
		case reducercontract.DomainCICDRunCorrelation:
			split.CICD = append(split.CICD, intent)
		default:
			split.Unrelated = append(split.Unrelated, intent)
		}
	}
	return split, nil
}

// newerReducerClaim reports whether candidate holds a later claim of the same
// work item than current. Claim epoch leads because it is the monotonic fence
// for the domains that opt into it; claim timestamp settles the domains whose
// epoch stays zero, and matches what the ack statements compare against
// last_attempt_at.
func newerReducerClaim(candidate, current reducercontract.Intent) bool {
	if candidate.ClaimEpoch != current.ClaimEpoch {
		return candidate.ClaimEpoch > current.ClaimEpoch
	}
	return ClaimedAtValue(candidate).After(ClaimedAtValue(current))
}

func sameClaimedAt(left, right *time.Time) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return left.Equal(*right)
}
