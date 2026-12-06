// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossrepo

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

const (
	// CompletionWakeLockContentionFailureClass classifies a cross-repo
	// completion wake that hit lock_timeout (55P03) or deadlock (40P01) inside
	// completionWakeContentionMaxWait. Enrolled in
	// nonCountingReducerRetryFailureClasses so momentary row-lock contention
	// does not burn the resolution item's attempt budget (#11875).
	CompletionWakeLockContentionFailureClass = "completion_wake_lock_contention"

	// CompletionWakeLockContentionStaleFailureClass classifies the same
	// completion-wake lock contention after post-claim deferral has exceeded
	// completionWakeContentionMaxWait. Deliberately NOT enrolled as
	// non-counting so a genuinely wedged lock burns the item's 3-attempt
	// budget and dead-letters visibly instead of hiding forever (#11875).
	CompletionWakeLockContentionStaleFailureClass = "completion_wake_lock_contention_stale"

	// completionWakeContentionMaxWait bounds how long one repair cycle defers
	// on completion-wake lock contention before transitioning to the counting
	// stale class. Mirrors #11075's 30-minute post-claim deferral bound.
	completionWakeContentionMaxWait = 30 * time.Minute

	// completionWakeContentionDeferralMarkerPrefix heads the machine-readable
	// deferral marker carried in FailureDetails so subsequent claims keep the
	// 30-minute stale clock anchored to the cycle's first deferral (#11875).
	completionWakeContentionDeferralMarkerPrefix = "completion-wake-contention-deferral: first-deferred-at="
)

// ResolvedUpsertResult reports what one UpsertResolved call wrote and the
// repository scope it covered. Inserted counts the rows the ON CONFLICT DO
// NOTHING insert added (conflicted rows report RowsAffected 0). RepoIDs
// holds the distinct non-empty source/target repository IDs of every row in
// the upsert set, in first-seen order, inserted or not: the
// completion-driven deployable_unit_correlation wake (#8294) runs over this
// scope on every pass, including a retry that appends nothing, and its
// fingerprint-mismatch predicate — not Inserted — decides what reopens, so
// a wake lost to a crash or a failed first pass still converges on retry.
type ResolvedUpsertResult struct {
	Inserted int64
	RepoIDs  []string
}

// CompletionWakeResult reports what one completion wake transaction did:
// Reopened succeeded items returned to pending, and ReplayFlagged
// claimed/running items marked to replay once their ACK lands.
type CompletionWakeResult struct {
	Reopened      int64
	ReplayFlagged int64
}

// DeployableUnitCorrelationWaker reopens the
// deployable_unit_correlation items whose recorded input no longer holds
// after a resolution pass over the given repositories: succeeded items
// return to pending, claimed/running items with a recorded fingerprint are
// flagged to replay after their ACK. Items with no recorded fingerprint are
// skipped by both arms (#11875-D1): in-flight items are mid-first-execution
// with no recorded input to prove stale, and succeeded items without a
// fingerprint row are left to RunDeferredRelationshipMaintenance so an
// un-fingerprinted corpus backlog cannot trigger cross-repo 55P03 contention.
// The wake is fingerprint-gated, so re-running it over the same repositories
// reopens nothing further.
//
// First-execution bound (#8608): an item on its first execution records its
// fingerprint only in its about-to-succeed path, so a pass that appends rows
// after the item's read but before that record leaves it unflagged and it
// lands succeeded on stale input. The loss is delay, not truth: the next
// pass sees the recorded fingerprint mismatch and the succeeded arm reopens
// it. Only a run that never gets another pass keeps the stale success, the
// pre-#8294 one-shot bound for non-append input.
//
// Ownership: the trigger lives in this package (the resolution flow knows
// when it appended), the queue write lives in go/internal/storage/postgres
// (it owns fact_work_items and the reopen fingerprint table; postgres already
// imports this package, and this package must never import postgres). The
// RelationshipStore implements this interface; the handler holds it as an
// optional port so hermetic resolution tests need no database.
type DeployableUnitCorrelationWaker interface {
	ReopenDeployableUnitCorrelationsForRepos(ctx context.Context, repoIDs []string) (CompletionWakeResult, error)
}

// completionWakeContentionWaitError wraps a completion-wake 55P03/40P01 lock
// contention error with a 30-minute post-claim deferral bound (#11875-D2,
// mirroring #11075's winnersWatermarkWaitError). Inside the bound it defers in
// the non-counting CompletionWakeLockContentionFailureClass as an expected
// wait; past the bound it transitions to the counting
// CompletionWakeLockContentionStaleFailureClass so a genuinely wedged lock
// burns its attempt budget and dead-letters visibly.
type completionWakeContentionWaitError struct {
	cause           error
	stale           bool
	firstDeferredAt time.Time
	cycleStartedAt  time.Time
}

func (e completionWakeContentionWaitError) Error() string {
	return fmt.Sprintf("reopen deployable_unit_correlation items for appended resolved rows: %v", e.cause)
}

func (e completionWakeContentionWaitError) Unwrap() error { return e.cause }

// Retryable reports that the contention must re-enter the durable queue.
func (completionWakeContentionWaitError) Retryable() bool { return true }

// ExpectedWait marks bounded lock contention as an expected wait at WARN
// rather than an ERROR while inside completionWakeContentionMaxWait.
func (e completionWakeContentionWaitError) ExpectedWait() bool { return !e.stale }

// FailureClass returns the enrolled non-counting class inside the 30m bound
// and the counting stale class past it.
func (e completionWakeContentionWaitError) FailureClass() string {
	if e.stale {
		return CompletionWakeLockContentionStaleFailureClass
	}
	return CompletionWakeLockContentionFailureClass
}

// FailureDetails renders the durable deferral marker so the next claim reads
// back the cycle's first deferral timestamp (#11875-D2, mirroring #11075).
func (e completionWakeContentionWaitError) FailureDetails() string {
	return e.Error() + "\n" + completionWakeContentionDeferralMarkerPrefix +
		e.firstDeferredAt.UTC().Format(time.RFC3339Nano) +
		" cycle-started-at=" + e.cycleStartedAt.UTC().Format(time.RFC3339Nano)
}

// isCompletionWakeContentionError reports whether err carries the
// completion-wake lock contention classification produced by the Postgres wake
// store on 55P03/40P01.
func isCompletionWakeContentionError(err error) bool {
	var classified interface{ FailureClass() string }
	return errors.As(err, &classified) &&
		classified.FailureClass() == CompletionWakeLockContentionFailureClass
}

// parseCompletionWakeDeferralMarker extracts the persisted first-deferred-at
// timestamp when details carries a usable same-cycle marker dated at or before
// now. Any absent, unparsable, future-dated, or prior-cycle marker returns
// ok=false so the caller starts a fresh bound at now.
func parseCompletionWakeDeferralMarker(details string, cycleStartedAt, now time.Time) (time.Time, bool) {
	idx := strings.Index(details, completionWakeContentionDeferralMarkerPrefix)
	if idx < 0 {
		return time.Time{}, false
	}
	rest := strings.TrimSpace(details[idx+len(completionWakeContentionDeferralMarkerPrefix):])
	fields := strings.Fields(rest)
	if len(fields) != 2 || !strings.HasPrefix(fields[1], "cycle-started-at=") {
		return time.Time{}, false
	}
	first, err := time.Parse(time.RFC3339Nano, fields[0])
	if err != nil {
		return time.Time{}, false
	}
	cycle, err := time.Parse(time.RFC3339Nano, strings.TrimPrefix(fields[1], "cycle-started-at="))
	if err != nil {
		return time.Time{}, false
	}
	if !cycle.UTC().Equal(cycleStartedAt.UTC()) {
		return time.Time{}, false
	}
	if first.After(now) {
		return time.Time{}, false
	}
	return first.UTC(), true
}

func resolveCompletionWakeDeferralStart(
	prior *reducercontract.FailureRecord,
	cycleStartedAt time.Time,
	now time.Time,
) time.Time {
	if prior == nil {
		return now
	}
	if first, ok := parseCompletionWakeDeferralMarker(prior.Details, cycleStartedAt, now); ok {
		return first
	}
	return now
}

func (h *CrossRepoRelationshipHandler) now() time.Time {
	if h.Now != nil {
		return h.Now().UTC()
	}
	return time.Now().UTC()
}

// wakeDeployableUnitCorrelations reopens the gated correlation items
// (deployable_unit_correlation plus workload_materialization and
// service_catalog_correlation, #10877) whose recorded input no longer holds
// over this pass's repository scope (#8294). It runs on every pass that
// resolved rows, never gated on Inserted: the per-row inserts autocommit
// before the wake, so a pass whose wake failed (or that crashed between
// upsert and wake) retries with Inserted 0, and only re-running the wake lets
// that retry converge. The wake's fingerprint-mismatch predicate makes the
// repeat a no-op once the items have re-read the appended rows. It is a no-op
// without a waker or without resolved repos. Lock contention (55P03/40P01)
// defers inside a 30-minute bound before transitioning to a counting stale
// class; any other wake failure fails the pass on its ordinary budget.
func (h *CrossRepoRelationshipHandler) priorResolvedReposReader() PriorResolvedReposReader {
	if reader, ok := h.Persister.(PriorResolvedReposReader); ok && reader != nil {
		return reader
	}
	if reader, ok := h.CorrelationWake.(PriorResolvedReposReader); ok && reader != nil {
		return reader
	}
	return nil
}

func mergeWakeRepos(primary, prior []string) []string {
	if len(primary) == 0 && len(prior) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(primary)+len(prior))
	out := make([]string, 0, len(primary)+len(prior))
	appendUnique := func(ids []string) {
		for _, repoID := range ids {
			trimmed := strings.TrimSpace(repoID)
			if trimmed == "" {
				continue
			}
			if _, ok := seen[trimmed]; ok {
				continue
			}
			seen[trimmed] = struct{}{}
			out = append(out, trimmed)
		}
	}
	appendUnique(primary)
	appendUnique(prior)
	return out
}

func (h *CrossRepoRelationshipHandler) wakeActivatedResolutionCorrelations(
	ctx context.Context,
	scopeID string,
	generationID string,
	result ResolvedUpsertResult,
	claim *resolutionClaim,
) error {
	if h.CorrelationWake == nil {
		return nil
	}
	var priorRepos []string
	if reader := h.priorResolvedReposReader(); reader != nil {
		var err error
		priorRepos, err = reader.ListPriorActiveResolvedReposForScope(ctx, scopeID, generationID)
		if err != nil {
			return fmt.Errorf("list prior active resolved repos for wake: %w", err)
		}
	}
	result.RepoIDs = mergeWakeRepos(result.RepoIDs, priorRepos)
	return h.wakeDeployableUnitCorrelations(ctx, scopeID, generationID, result, claim)
}

func (h *CrossRepoRelationshipHandler) wakeDeployableUnitCorrelations(
	ctx context.Context,
	scopeID string,
	generationID string,
	result ResolvedUpsertResult,
	claim *resolutionClaim,
) error {
	if h.CorrelationWake == nil || len(result.RepoIDs) == 0 {
		return nil
	}
	wakeStart := time.Now()
	woken, err := h.CorrelationWake.ReopenDeployableUnitCorrelationsForRepos(ctx, result.RepoIDs)
	if err != nil {
		h.Instruments.RecordRelationshipIncrementalTrigger(
			ctx,
			telemetry.RelationshipIncrementalTriggerKindCompletionWake,
			telemetry.RelationshipMaintenanceOutcomeError,
			time.Since(wakeStart),
		)
		if isCompletionWakeContentionError(err) {
			now := h.now()
			var cycleStartedAt time.Time
			var prior *reducercontract.FailureRecord
			if claim != nil {
				cycleStartedAt = claim.cycleStartedAt
				prior = claim.failure
			}
			firstDeferredAt := resolveCompletionWakeDeferralStart(prior, cycleStartedAt, now)
			stale := now.Sub(firstDeferredAt) > completionWakeContentionMaxWait
			return completionWakeContentionWaitError{
				cause:           err,
				stale:           stale,
				firstDeferredAt: firstDeferredAt,
				cycleStartedAt:  cycleStartedAt,
			}
		}
		return fmt.Errorf("reopen deployable_unit_correlation items for appended resolved rows: %w", err)
	}
	h.Instruments.RecordRelationshipIncrementalTrigger(
		ctx,
		telemetry.RelationshipIncrementalTriggerKindCompletionWake,
		telemetry.RelationshipMaintenanceOutcomeSuccess,
		time.Since(wakeStart),
	)
	slog.InfoContext(
		ctx, "cross-repo completion wake reopened gated correlation items",
		log.ScopeID(scopeID),
		log.GenerationID(generationID),
		log.Domain("cross_repo_resolution"),
		slog.Int64("inserted_resolved_rows", result.Inserted),
		slog.Int64("reopened_items", woken.Reopened),
		slog.Int64("replay_flagged_items", woken.ReplayFlagged),
	)
	return nil
}
