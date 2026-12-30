// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	scannercomponent "github.com/eshu-hq/eshu/go/internal/contract/scanner"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/contract/failure"
	"github.com/eshu-hq/eshu/go/internal/contract/projector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/coordination"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	queuestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/wake"
	"github.com/eshu-hq/eshu/go/internal/telemetry"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// GoEvidenceFencer retracts active go-reachability generations and reopens
// their supply-chain impact holders in one transaction (#10055, #11357).
// gomodules.Store implements this interface via FenceStaleGoEvidence. It is
// declared here, at the consumer, so the projector queue does not import
// the root retirements surface that also consumes it (Wave 1A-L3, #13538);
// the two declarations are structurally identical by design.
type GoEvidenceFencer interface {
	FenceStaleGoEvidence(
		ctx context.Context,
		fences []scannercomponent.StaleEvidenceFence,
		observedAt time.Time,
	) (scannercomponent.StaleEvidenceFenceResult, error)
}

// ProjectorQueue provides projector-stage queue claim and ack behavior.
type ProjectorQueue struct {
	database      db.ExecQueryer
	LeaseOwner    string
	LeaseDuration time.Duration
	RetryDelay    time.Duration
	MaxAttempts   int
	// AdmissionMaxAttempts bounds how many backpressure admission-timeout
	// waits one projector work item may consume before it dead-letters
	// (#10671). Admission waits (reducer queue above the admission marks)
	// retry against this budget instead of the shared projection attempt
	// budget, so a chunk stuck behind a full queue for hours retries
	// instead of dead-lettering after 3x5min waits, while the budget stays
	// finite per #10485. Zero/unset falls back to
	// defaultProjectorAdmissionMaxAttempts; there is no disable mode.
	// Only the ingester wires this from
	// ESHU_REDUCER_ADMISSION_MAX_ATTEMPTS: cmd/projector and
	// bootstrap-index never produce admission-timeout failures, so they
	// keep the default.
	AdmissionMaxAttempts int
	ClaimSourceSystem    string
	Now                  func() time.Time

	// MaxRetryDelay caps the exponential-backoff retry term computed by
	// Fail. Zero/unset falls back to a 1-hour cap (see EffectiveRetryMaxDelay).
	MaxRetryDelay time.Duration
	// JitterFraction scales the random jitter added on top of the
	// exponential backoff term, relative to RetryDelay: jitter is drawn
	// uniformly from [0, RetryDelay*JitterFraction). Zero means no jitter
	// (legacy fixed-delay behavior). Callers wired through
	// runtime.LoadRetryPolicyConfig get 0.1 by default (#4450); a caller
	// that constructs ProjectorQueue directly and leaves this at its Go
	// zero value keeps the pre-#4450 fixed-delay retry schedule.
	JitterFraction float64
	// JitterSource draws jitter in [0, 1); nil defaults to
	// queuestore.DefaultJitterSource (math/rand/v2). Tests inject a seeded or
	// fixed source for deterministic, non-flaky assertions.
	JitterSource func() float64
	// Instruments records operator-facing retry telemetry. Nil is safe
	// (no-op) so existing callers that do not wire it keep working.
	Instruments *telemetry.Instruments
	// CrossplaneRedrive re-drives cross-scope Claim SATISFIED_BY correlations
	// after Ack activates a generation carrying an active CrossplaneXRD
	// (issue #5476). Nil is safe (no-op): existing callers that do not wire a
	// sweeper keep today's behavior exactly. See runCrossplaneRedriveHook's
	// doc comment for why this runs AFTER Ack's own transaction commits, not
	// inside it.
	CrossplaneRedrive CrossplaneRedriveSweeper
	// ConfigStateDriftTrigger enqueues one config_state_drift reducer intent
	// after Ack activates a state_snapshot:* scope generation (issue #5593),
	// so drift evaluation follows the data instead of waiting for the next
	// bootstrap-index Phase 3.5 sweep. Nil is safe (no-op). MUST NOT be wired
	// on bootstrap-index's ProjectorQueue -- see
	// RunConfigStateDriftTriggerHook's doc comment for why.
	ConfigStateDriftTrigger ConfigStateDriftTrigger
	// GoEvidenceFencer retracts active go-reachability generations and reopens
	// cross-scope supply-chain impact holders before terminal Fail nulls
	// active_generation_id (#11357).
	GoEvidenceFencer GoEvidenceFencer
	// GoStaleEvidenceFencer evaluates commit-skew stale go-reachability evidence
	// after Ack commits a git repository generation (#13294). Nil is safe.
	GoStaleEvidenceFencer GoStaleEvidenceFencer
	// AckScopeLockTimeout bounds how long Ack waits for a row lock, mainly the
	// scope row an ingestion commit holds while streaming facts. It must stay
	// below the caller's Ack budget. Zero uses DefaultProjectorAckLockTimeout.
	AckScopeLockTimeout time.Duration
	// ClaimConflictBackoff is the base delay between Claim attempts after a
	// deadlock or serialization failure; each retry waits attempt*base plus
	// up to one base of jitter. Zero uses defaultProjectorClaimConflictBackoff.
	ClaimConflictBackoff time.Duration
	// ChangedSinceJournalEnabled makes Ack journal the activation it commits
	// into changed_since_activations (#7127 PR-3b, source 'ack'), in the same
	// transaction, while it holds the shared side of the journal pass's
	// advisory key; see ActivateAndJournalProjectorGenerationQuery. False,
	// the default, keeps Ack's statements exactly as before, with no ledger
	// SQL. The ingester and bootstrap-index set it from
	// ESHU_CHANGED_SINCE_LINK_ENABLED.
	ChangedSinceJournalEnabled bool
	// AckJournalActivateQuery replaces ActivateAndJournalProjectorGenerationQuery
	// when set. Only tests set it, to run a variant derived from the shipped
	// statement (the ungated RED of the inversion proof).
	AckJournalActivateQuery string
	// ackSkipLog samples the Ack's gate-skip log line. Nil uses
	// processAckSkipLog, shared by every queue in the process; only tests set
	// it, to own the clock.
	ackSkipLog            *logSampler
	goStaleFenceErrorLog  *logSampler
	SkipAckPostCommitWake bool // tests only: skip the #11228 re-wake, as a crash after the commit would
}

// DefaultProjectorAckLockTimeout leaves room inside the projector service's
// 5 s Ack budget for the transaction's other statements, and
// MaxProjectorAckLockTimeout caps a configured value below that budget.
const (
	DefaultProjectorAckLockTimeout = 2 * time.Second
	MaxProjectorAckLockTimeout     = 4 * time.Second
)

// ErrProjectorClaimRejected means the projector work item's owner, attempt,
// or claimable status changed, so heartbeat, Ack, or Fail must stop. It wraps
// failure.ErrWorkClaimLost so the projector service drops the stale attempt
// instead of stopping its other workers.
var ErrProjectorClaimRejected = fmt.Errorf("projector work claim rejected: %w", failure.ErrWorkClaimLost)

// NewProjectorQueue constructs a Postgres-backed projector work queue.
func NewProjectorQueue(
	database db.ExecQueryer,
	leaseOwner string,
	leaseDuration time.Duration,
) ProjectorQueue {
	return ProjectorQueue{
		database:      database,
		LeaseOwner:    leaseOwner,
		LeaseDuration: leaseDuration,
	}
}

// WithDatabase returns a copy of the queue bound to database, for callers
// that swap the handle onto a transaction after construction (Wave 1A-L3,
// #13538).
func (q ProjectorQueue) WithDatabase(database db.ExecQueryer) ProjectorQueue {
	q.database = database
	return q
}

// WithClaimSourceSystem scopes Claim to projector work owned by one source
// system while leaving enqueue, ack, heartbeat, and failure behavior unchanged.
func (q ProjectorQueue) WithClaimSourceSystem(sourceSystem string) ProjectorQueue {
	q.ClaimSourceSystem = strings.TrimSpace(sourceSystem)
	return q
}

// Enqueue inserts one durable source-local projection work item and emits a
// coalesced transactional pg_notify wake on commit when a row is inserted.
func (q ProjectorQueue) Enqueue(ctx context.Context, scopeID, generationID string) error {
	if q.database == nil {
		return errors.New("projector queue database is required")
	}
	if scopeID == "" {
		return errors.New("projector queue scope_id is required")
	}
	if generationID == "" {
		return errors.New("projector queue generation_id is required")
	}
	res, err := q.database.ExecContext(ctx, enqueueProjectorWorkQuery,
		ProjectorWorkItemID(scopeID, generationID), scopeID, generationID, "source_local", q.now())
	if err != nil {
		return fmt.Errorf("enqueue projector work: %w", err)
	}
	if inserted, rowsErr := res.RowsAffected(); rowsErr == nil && inserted > 0 {
		if err := wake.NotifyProjector(ctx, q.database); err != nil {
			return fmt.Errorf("notify projector work: %w", err)
		}
	}
	return nil
}

// Claim implements projector.ProjectorWorkSource over fact_work_items.
//
// The claim statement takes every row lock with SKIP LOCKED, so it should not
// deadlock (#7108). A 40P01 or 40001 from Postgres is still retried a bounded
// number of times with jittered backoff as defense in depth; each retry
// increments eshu_dp_queue_claim_conflict_retries_total. When every attempt
// conflicts, the returned error wraps failure.ErrWorkClaimConflict so the
// projector service keeps its workers running.
func (q ProjectorQueue) Claim(ctx context.Context) (projector.ScopeGenerationWork, bool, error) {
	if err := q.validate(); err != nil {
		return projector.ScopeGenerationWork{}, false, err
	}
	for attempt := 1; ; attempt++ {
		work, ok, err := q.claimOnce(ctx)
		class := claimConflictClass(err)
		if class == "" {
			return work, ok, err
		}
		if attempt >= projectorClaimConflictAttempts {
			return projector.ScopeGenerationWork{}, false, fmt.Errorf("%w after %d attempts: %w",
				failure.ErrWorkClaimConflict, attempt, err)
		}
		q.recordClaimConflictRetry(ctx, class, attempt, err)
		if waitErr := sleepContext(ctx, q.claimConflictDelay(attempt)); waitErr != nil {
			return projector.ScopeGenerationWork{}, false, fmt.Errorf("claim projector work: %w", waitErr)
		}
	}
}

// claimConflictClass is the pgshared claim-conflict classifier under its
// historical root name (Wave 1A-L3, #13538).
var claimConflictClass = pgshared.ClaimConflictClass

// claimConflictDelay returns attempt*base plus jitter in [0, base).
func (q ProjectorQueue) claimConflictDelay(attempt int) time.Duration {
	base := q.ClaimConflictBackoff
	if base <= 0 {
		base = defaultProjectorClaimConflictBackoff
	}
	jitter := time.Duration(q.jitterSource()() * float64(base))
	return time.Duration(attempt)*base + jitter
}

// recordClaimConflictRetry emits the retry counter and a warning log that an
// operator can join to the Postgres deadlock report by failure_class.
func (q ProjectorQueue) recordClaimConflictRetry(ctx context.Context, class string, attempt int, err error) {
	if q.Instruments != nil && q.Instruments.QueueClaimConflictRetries != nil {
		q.Instruments.QueueClaimConflictRetries.Add(ctx, 1, metric.WithAttributes(
			attribute.String("queue", "projector"),
			attribute.String(telemetry.MetricDimensionFailureClass, class),
		))
	}
	slog.WarnContext(ctx, "projector claim conflict; retrying claim",
		slog.String("queue", "projector"),
		slog.String(telemetry.LogKeyFailureClass, class),
		slog.Int("attempt", attempt),
		slog.Int("max_attempts", projectorClaimConflictAttempts),
		slog.String("lease_owner", q.LeaseOwner),
		slog.String("error", err.Error()),
	)
}

// Heartbeat renews one claimed projector work item so long-running projection
// work keeps exclusive ownership until Ack or Fail completes.
func (q ProjectorQueue) Heartbeat(ctx context.Context, work projector.ScopeGenerationWork) error {
	if err := q.validateClaim(work); err != nil {
		return err
	}

	now := q.now()
	if err := q.SupersedeRunningWork(ctx, work, now); err != nil {
		return err
	}

	result, err := q.database.ExecContext(
		ctx,
		heartbeatProjectorWorkQuery,
		now.Add(q.LeaseDuration),
		now,
		work.Scope.ScopeID,
		work.Generation.GenerationID,
		q.LeaseOwner,
		work.AttemptCount,
		work.WorkItemID,
	)
	if err != nil {
		return fmt.Errorf("heartbeat projector work: %w", err)
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("heartbeat projector work: rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return ErrProjectorClaimRejected
	}
	return nil
}

// Fail marks one claimed projector work item as failed.
func (q ProjectorQueue) Fail(
	ctx context.Context,
	work projector.ScopeGenerationWork,
	cause error,
) error {
	if err := q.validateClaim(work); err != nil {
		return err
	}
	if cause == nil {
		return errors.New("projector failure cause is required")
	}

	retryable := failure.IsRetryable(cause)
	willRetry, kind := q.retryDecision(work, cause)

	if willRetry {
		// Retry path: keep the existing Retryable class and preserve any
		// detailed failure context the error carries for diagnosis.
		_, failureMessage, failureDetails := queuestore.QueueFailureMetadata(cause, "projection_retryable")
		now := q.now()
		// Admission waits back off on the admission counter, not the raw
		// claim count: the 5-minute waits already pace the retries, and
		// the projection budget refund below keeps one shared exponential
		// from punishing backpressured items twice. The formula is
		// unchanged; only the attempt input differs by cause. A projection
		// retry backs off on the claims since the last operator replay (#11182)
		// less the source-paced refunds, so the first failure after a replay
		// waits as a new row's first failure does.
		backoffAttempt := work.AttemptCount - work.ReplayAttemptBaseline - work.SourcePacedWaits
		switch kind {
		case retryKindProjection: // the claim count since the last replay
		case retryKindAdmission:
			backoffAttempt = work.AdmissionWaitAttempts
		case retryKindSourcePaced: // backs off on paced waits, capped at the resume bound
			backoffAttempt = work.SourcePacedWaits
		}
		delay := q.retryBackoff(kind, backoffAttempt, cause)
		args := []any{
			now,
			"projection_retryable",
			failureMessage,
			failureDetails,
			now.Add(delay),
			work.Scope.ScopeID,
			work.Generation.GenerationID,
			q.LeaseOwner,
			work.AttemptCount,
			work.WorkItemID,
		}
		retryQuery := retryProjectorWorkQuery
		switch kind {
		case retryKindProjection: // the shared retry UPDATE
		case retryKindAdmission:
			retryQuery = retryProjectorWorkWithAdmissionWaitQuery
		case retryKindSourcePaced:
			retryQuery = retryProjectorWorkWithSourcePacedWaitQuery
		}
		result, err := q.database.ExecContext(ctx, retryQuery, args...)
		if err != nil {
			return fmt.Errorf("fail projector work: %w", err)
		}
		rowsAffected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("fail projector work: rows affected: %w", err)
		}
		if rowsAffected != 1 {
			return ErrProjectorClaimRejected
		}
		if q.Instruments != nil {
			if kind == retryKindSourcePaced {
				if q.Instruments.ProjectorSourcePacedRetries != nil {
					q.Instruments.ProjectorSourcePacedRetries.Add(ctx, 1)
				}
			} else if kind == retryKindAdmission {
				if q.Instruments.ProjectorAdmissionWaitRetries != nil {
					q.Instruments.ProjectorAdmissionWaitRetries.Add(ctx, 1)
				}
			} else if q.Instruments.ProjectorRetrySurge != nil {
				q.Instruments.ProjectorRetrySurge.Add(ctx, 1, metric.WithAttributes(
					telemetry.AttrFailureClass("projection_retryable"),
				))
			}
		}
		return nil
	}

	// Dead-letter path: enrich the durable failure_class with an operator-facing
	// triage class so an operator can tell why the item died (transient that
	// exhausted retries, terminal invalid input, or a poison projection bug) and
	// whether replaying it unchanged is safe. The retry decision stays with
	// IsRetryable; the triage metadata only labels the outcome (issue #3514).
	failureClass, failureMessage, failureDetails := queuestore.DeadLetterTriageMetadata(cause, "project_work_item", retryable)
	now := q.now()
	result, err := q.execTerminalFail(ctx, work, now, failureClass, failureMessage, failureDetails)
	if err != nil {
		return fmt.Errorf("fail projector work: %w", err)
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("fail projector work: rows affected: %w", err)
	}
	if rowsAffected != 1 {
		return ErrProjectorClaimRejected
	}
	if q.Instruments != nil && q.Instruments.QueueDeadLetters != nil {
		// Counted once, after the UPDATE reported exactly one row (#7386).
		q.Instruments.QueueDeadLetters.Add(ctx, 1, metric.WithAttributes(
			attribute.String("queue", "projector"),
			telemetry.AttrFailureClass(queuestore.BoundedFailureClassLabel(failureClass)),
		))
	}

	// #11015: the terminal Fail is a providing save for parked
	// generation_active waits on this scope generation: it will never
	// activate, so the waiter must observe the terminal truth instead of
	// sitting out the 10-minute backstop. A waiter that parks after this
	// Fail is covered by the set-aside re-check, and a missed wake by the
	// audit and the backstop. The retry path above keeps the generation
	// pending and wakes nothing.
	// #11016: the dead-letter above committed, so the post-commit wake is
	// best-effort: a failure is logged and metered, never returned.
	reducerqueue.WakeGenerationActiveWaitsBestEffort(ctx, q.database, q.Instruments,
		"fail", work.Scope.ScopeID, work.Generation.GenerationID, q.now())

	return nil
}

// ackLockTimeoutSetting returns the transaction-local lock_timeout Ack and the
// write-start marker use: AckScopeLockTimeout capped at
// MaxProjectorAckLockTimeout, or DefaultProjectorAckLockTimeout when unset.
func (q ProjectorQueue) ackLockTimeoutSetting() string {
	lockTimeout := min(q.AckScopeLockTimeout, MaxProjectorAckLockTimeout)
	if lockTimeout < time.Millisecond { // "0ms" would disable lock_timeout
		lockTimeout = DefaultProjectorAckLockTimeout
	}
	// PostgreSQL accepts "2000ms" but not Go's "1m30s" duration syntax.
	return fmt.Sprintf("%dms", lockTimeout.Milliseconds())
}

func (q ProjectorQueue) validate() error {
	if q.database == nil {
		return errors.New("projector queue database is required")
	}
	if q.LeaseOwner == "" {
		return errors.New("projector queue lease owner is required")
	}
	if q.LeaseDuration <= 0 {
		return errors.New("projector queue lease duration must be positive")
	}

	return nil
}

func (q ProjectorQueue) now() time.Time {
	if q.Now != nil {
		return q.Now().UTC()
	}

	return time.Now().UTC()
}

// EffectiveRetryMaxDelay caps the exponential backoff term computed by Fail. Zero/
// unset falls back to queuestore.DefaultRetryMaxDelayFallback (1 hour),
// matching runtime.RetryPolicyConfig's default.
func (q ProjectorQueue) EffectiveRetryMaxDelay() time.Duration {
	if q.MaxRetryDelay > 0 {
		return q.MaxRetryDelay
	}

	return queuestore.DefaultRetryMaxDelayFallback
}

// jitterSource returns the configured JitterSource, defaulting to
// queuestore.DefaultJitterSource (math/rand/v2's global source) in
// production.
func (q ProjectorQueue) jitterSource() func() float64 {
	if q.JitterSource != nil {
		return q.JitterSource
	}

	return queuestore.DefaultJitterSource
}

func (q ProjectorQueue) maxAttempts() int {
	if q.MaxAttempts > 0 {
		return q.MaxAttempts
	}

	return 3
}

// IsPostgresLockNotAvailable reports SQLSTATE 55P03, raised when lock_timeout
// expires while a statement waits for a lock.
func IsPostgresLockNotAvailable(err error) bool {
	return coordination.IsLockNotAvailable(err)
}
