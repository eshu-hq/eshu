// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/queue"
	"github.com/eshu-hq/eshu/go/internal/telemetry"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// reducerLiveLeaseUniqueConstraint is the partial unique index (migration 005)
// that allows at most one live reducer lease per (conflict_domain, conflict_key).
const reducerLiveLeaseUniqueConstraint = "fact_work_items_reducer_live_lease_uniq"

// reducerLeaseMirrorUniqueConstraint is the phase-1 mirror of the live-lease
// fence on fact_work_item_leases (migration 322, #10879): at most one live
// mirror lease per (stage, conflict_domain, conflict key). The claim's mirror
// insert runs after the main update in the same statement, so the main index
// fires first on a genuine race; this name is matched so a mirror-only
// violation (version-skewed writers, backfilled duplicates) still defers
// instead of surfacing a raw unique violation.
const reducerLeaseMirrorUniqueConstraint = "fact_work_item_leases_live_lease_uniq"

// isReducerLiveLeaseConflict reports whether err is the unique-index violation
// that fences a second concurrent live lease on a conflict key (#4137,
// completing #3558). Under READ COMMITTED two genuinely simultaneous claimers
// can each pick a different pending sibling row before either commits; the
// database rejects the second claim with this specific constraint, and the
// claim path treats it as "no claimable work this call" — the sibling stays
// pending and the holder's lease governs the conflict key. The constraint name
// is matched explicitly so an unrelated unique violation is never swallowed.
func isReducerLiveLeaseConflict(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) &&
		pgErr.Code == "23505" &&
		(pgErr.ConstraintName == reducerLiveLeaseUniqueConstraint ||
			pgErr.ConstraintName == reducerLeaseMirrorUniqueConstraint)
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

func (q ReducerQueue) semanticEntityClaimLimit() int {
	if !q.RequireProjectorDrainBeforeClaim {
		return 0
	}
	if q.SemanticEntityClaimLimit > 0 {
		return q.SemanticEntityClaimLimit
	}
	return 0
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

func (q ReducerQueue) retryable(cause error, failureClass string, attemptCount int) bool {
	if !reducer.IsRetryable(cause) {
		return false
	}
	if isNonCountingReducerRetryFailureClass(failureClass) {
		return true
	}
	return attemptCount < q.maxAttempts()
}

func isNonCountingReducerRetryFailureClass(failureClass string) bool {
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

	// retryable() consults both the canonical Retryable() authority and the
	// non-counting readiness class. Probe with a sentinel fallback so a
	// self-classifying cause is distinguishable from one that does not classify:
	// queuestore.QueueFailureMetadata only overrides the fallback when the
	// error implements FailureClass(), so a returned value other than the
	// sentinel means the cause curated its own class.
	const unclassifiedRetrySentinel = "reducer_failed"
	probeClass, _, _ := queuestore.QueueFailureMetadata(cause, unclassifiedRetrySentinel)
	willRetry := q.retryable(cause, probeClass, intent.AttemptCount)

	if willRetry {
		// Preserve the cause's self-classified failure class on the retrying row.
		// Graph-write timeouts keep graph_write_timeout and readiness misses keep
		// their *_not_ready / *_n class, so producer write-timeout backpressure
		// (#3560) can scope its pressure signal to the graph-write class and never
		// throttle on a readiness backlog. A cause that does not self-classify
		// falls back to the generic reducer_retryable label.
		retryFailureClass := "reducer_retryable"
		if probeClass != unclassifiedRetrySentinel {
			retryFailureClass = probeClass
		}
		_, failureMessage, failureDetails := queuestore.QueueFailureMetadata(cause, retryFailureClass)
		backoff := queuestore.ComputeRetryDelay(q.retryDelay(), q.retryMaxDelay(), q.JitterFraction, intent.AttemptCount, q.jitterSource())
		delay, waitEntry, parkWait := waitingParkDelay(retryFailureClass, backoff)
		if parkWait && waitEntry.WakeSite == WaitingWakeSiteAudit {
			var nextDeferrals int
			delay, nextDeferrals = auditWaitBackoff(intent, retryFailureClass, q.JitterFraction, q.jitterSource())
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
		if isNonCountingReducerRetryFailureClass(retryFailureClass) {
			requeueReason = telemetry.RequeueReasonReadinessWait
		}
		query := retryReducerWorkQuery
		target := intent.Domain == reducer.DomainContainerImageIdentity
		if target {
			query = retryContainerImageIdentityReducerWorkQuery
			args = append(args, intent.ClaimEpoch)
		}
		args = append(args, claimedAtValue(intent), string(requeueReason))
		matched, err := queryTerminalMatchCount(ctx, q.database, "fail reducer work", query, args...)
		if err != nil {
			return err
		}
		if matched != 1 {
			return ErrReducerClaimRejected
		}
		telemetry.RecordReducerRequeue(ctx, q.Instruments, requeueReason, matched)
		if q.Instruments != nil && q.Instruments.ReducerRetrySurge != nil {
			q.Instruments.ReducerRetrySurge.Add(ctx, 1, metric.WithAttributes(
				telemetry.AttrFailureClass(retryFailureClass),
			))
		}
		if parkWait {
			// #10877/#11000: the narrowed corpus wait keys on the cause,
			// else the per-domain producer wait.
			if _, err := setAsideWaitingForCause(ctx, q.database, q.Instruments, intent, waitEntry, cause, parkDomains, now); err != nil {
				var rejected *waitingIndexRowRejectedError
				if errors.As(err, &rejected) {
					// #11297: the retry UPDATE already committed and the
					// 10-minute backstop bounds the wait, so a park the
					// btree rejects costs latency, never accuracy. Ending the
					// process would crash-loop on the same deterministic
					// key. Only SQLSTATE 54000 gets this treatment.
					q.logWaitingIndexRowRejected(ctx, intent, rejected)
					return nil
				}
				return fmt.Errorf("park waiting reducer work: %w", err)
			}
		}
		return nil
	}

	// Dead-letter path: enrich the durable failure_class with an operator-facing
	// triage class. Retryable() stays the retry-decision authority; the triage
	// metadata only labels the outcome (issue #3514). A self-classifying error
	// still wins over the triage fallback class.
	failureClass, failureMessage, failureDetails := queuestore.DeadLetterTriageMetadata(cause, "reduce_intent", reducer.IsRetryable(cause))
	args := []any{
		now,
		failureClass,
		failureMessage,
		failureDetails,
		intent.IntentID,
		q.LeaseOwner,
	}
	query := failReducerWorkQuery
	target := intent.Domain == reducer.DomainContainerImageIdentity
	if target {
		query = failContainerImageIdentityReducerWorkQuery
		args = append(args, intent.ClaimEpoch)
	}
	args = append(args, claimedAtValue(intent))
	matched, err := queryTerminalMatchCount(ctx, q.database, "fail reducer work", query, args...)
	if err != nil {
		return err
	}
	if matched != 1 {
		return ErrReducerClaimRejected
	}
	if q.Instruments != nil && q.Instruments.QueueDeadLetters != nil {
		// Counted once, after the UPDATE reported exactly one row (#7386).
		q.Instruments.QueueDeadLetters.Add(ctx, 1, metric.WithAttributes(
			attribute.String("queue", "reducer"),
			telemetry.AttrFailureClass(queuestore.BoundedFailureClassLabel(failureClass)),
		))
	}
	q.wakeAfterProducerTerminalDeadLetter(ctx, intent, failureClass, now)

	return nil
}

// reducerWorkItemID derives the durable fact_work_items primary key for a
// reducer intent (#11215, arbiter verdict C). The readable head is the
// legacy sanitized join (trimmed, ':'/'/' rewritten to '_', empty parts
// skipped) so operator grep over work_item_id keeps working. That join is
// not injective, so identity rides the appended suffix: "_" plus the first
// 16 hex chars of SHA-256 over the length-prefixed raw tuple
// (ScopeID, GenerationID, Domain, EntityKey) exactly as passed — no trim,
// no skip, length framing instead of separators, so no boundary shift or
// separator rewrite can merge two tuples. One SHA-256 per derivation, no
// extra query; the conflict domain of the row is unchanged.
//
// Transition: rows an older binary enqueued keep their legacy id. Claim,
// heartbeat, ack, and fail address rows by the stored id, so those rows
// drain untouched. Every lookup that re-derives an id (enqueue coalesce,
// replay scheduling, digest/fence replay, advisory retouch, drift reopen)
// misses a legacy twin and falls through to a fresh enqueue under the new
// id, so a still-pending legacy row and its new twin can both run once
// (lease fencing on the conflict domain keeps them from overlapping).
func reducerWorkItemID(intent runtime.ReducerIntent) string {
	parts := []string{
		intent.ScopeID,
		intent.GenerationID,
		string(intent.Domain),
		intent.EntityKey,
	}
	sanitized := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		part = strings.ReplaceAll(part, ":", "_")
		part = strings.ReplaceAll(part, "/", "_")
		sanitized = append(sanitized, part)
	}
	return "reducer_" + strings.Join(sanitized, "_") + "_" + reducerWorkItemIDHashSuffix(parts)
}

// reducerWorkItemIDHashSuffix returns the first 16 hex chars of SHA-256
// over the raw tuple parts, each framed as an 8-byte big-endian length
// followed by its exact bytes.
func reducerWorkItemIDHashSuffix(parts []string) string {
	hash := sha256.New()
	var frame [8]byte
	for _, part := range parts {
		binary.BigEndian.PutUint64(frame[:], uint64(len(part)))
		_, _ = hash.Write(frame[:])
		_, _ = hash.Write([]byte(part))
	}
	return hex.EncodeToString(hash.Sum(nil))[:16]
}

// reducerAckBatchSplit groups one ack batch by the ack statement each domain
// family needs, and records how many acks were dropped because a later claim
// of the same work item is present in the same batch.
type reducerAckBatchSplit struct {
	target    []reducercontract.Intent
	cicd      []reducercontract.Intent
	unrelated []reducercontract.Intent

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

// splitReducerAckBatchIntents routes one ack batch to the statement each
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
// ack too, and its error would not wrap reducer.ErrExecutionClaimRejected, so
// the batch acker would treat an ordinary lease race as fatal and stop the
// reducer (issue #6162).
//
// A repeat under two different domains is not a lease race. A work item id
// encodes its domain, so that pairing is an invariant violation and stays an
// error.
func splitReducerAckBatchIntents(
	intents []reducercontract.Intent,
) (reducerAckBatchSplit, error) {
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
			return reducerAckBatchSplit{}, fmt.Errorf(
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

	split := reducerAckBatchSplit{
		target:              make([]reducercontract.Intent, 0, len(kept)),
		cicd:                make([]reducercontract.Intent, 0, len(kept)),
		unrelated:           make([]reducercontract.Intent, 0, len(kept)),
		supersededClaims:    supersededClaims,
		superseded:          superseded,
		keptResultIndexByID: keptResultIndexByID,
	}
	for _, intent := range kept {
		switch intent.Domain {
		case reducer.DomainContainerImageIdentity:
			split.target = append(split.target, intent)
		case reducer.DomainCICDRunCorrelation:
			split.cicd = append(split.cicd, intent)
		default:
			split.unrelated = append(split.unrelated, intent)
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
	return claimedAtValue(candidate).After(claimedAtValue(current))
}

func sameClaimedAt(left, right *time.Time) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return left.Equal(*right)
}
