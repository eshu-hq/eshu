// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

const (
	workflowEnqueueBatchSize                = 250
	workflowColumnsPerWorkItem              = 29
	DefaultWorkflowClaimLeaseTTL            = 60 * time.Second
	DefaultWorkflowClaimHeartbeatInterval   = 20 * time.Second
	DefaultWorkflowExpiredClaimRequeueDelay = 5 * time.Second
)

// ErrWorkflowClaimRejected aliases the workflow claim-rejection sentinel at
// the storage boundary. The store is the enforcement point; the canonical
// value lives in the workflow package so collectors can match a fenced-away
// claim without importing the store implementation.
var ErrWorkflowClaimRejected = workflow.ErrClaimRejected

// ClaimSelector aliases the workflow package selector at the storage boundary.
type ClaimSelector = workflow.ClaimSelector

// ClaimMutation aliases the workflow package mutation shape at the storage boundary.
type ClaimMutation = workflow.ClaimMutation

// WorkflowControlStore persists workflow coordinator control-plane state.
type WorkflowControlStore struct {
	database                   db.ExecQueryer
	beginner                   db.Beginner
	DefaultClaimLeaseTTL       time.Duration
	DefaultHeartbeatInterval   time.Duration
	DefaultExpiredRequeueDelay time.Duration
	// ClaimMaxAttempts bounds FailClaimRetryable requeues on one workflow
	// work item (eshu-hq/eshu#10472). At or past the budget the store
	// dead-letters instead of requeueing, matching the ClaimedService and
	// ReapExpiredClaims boundary (attempt_count >= budget escalates). A
	// non-positive value selects workflow.DefaultClaimMaxAttempts.
	ClaimMaxAttempts int
	// pacingMu guards pacingDepths: CheckClaimPacing consults run on the
	// shared store across dispatcher workers, while the latch row stays
	// authoritative in shared storage.
	pacingMu     sync.Mutex
	pacingDepths *claimPacingDepthCache
	// sourceSignals caches one grouped claimable-signal observation for
	// source-backpressure publication (#10882), guarded by pacingMu like
	// the depth cache; the latch row stays authoritative and is read
	// fresh.
	sourceSignals *sourceSignalCache
	// sourceSingleSignals caches one bounded per-source observation per
	// source for the claim-hot consult path, under the same TTL; the
	// latch row stays authoritative and is read fresh.
	sourceSingleSignals map[string]sourceSignalCacheEntry
	// pacingGaugeHolds records the latch rows this process raised the
	// claim-pacing active gauge for, so a release another process wrote still
	// drops this process's gauge once it observes the row disengaged. Guarded
	// by pacingMu.
	pacingGaugeHolds map[pacingLatchKey]pacingGaugeHold
	// Instruments records the terminal-dead-letter-block signal (#4459) and
	// the unknown-trigger skip signal (#10369) during
	// ReconcileWorkflowRuns. Nil is a no-op, so binaries without a
	// wired meter provider are unaffected.
	Instruments *telemetry.Instruments
	// QuotaLookup resolves the enforced per-component generation quota
	// (#8471). Nil means quotas are not configured and every claim takes
	// the plain statement, exactly as before.
	QuotaLookup workflow.QuotaLookup
	// QuotaFloorGrantsPerHour bounds degraded-mode grants per component
	// per coordinator-hour when the quota state is unreadable. A
	// non-positive value selects DefaultQuotaFloorGrantsPerHour.
	QuotaFloorGrantsPerHour int
	// quotaFloorMu guards the degraded-mode floor budget map within one
	// coordinator. It is never held across the claim round-trip — only
	// across the budget check and consume — and the quota-gated path never
	// takes it.
	quotaFloorMu sync.Mutex
	// quotaFloorUsed counts consumed floor grants per component window,
	// reset on the coordinator-hour roll. quotaFloorMu guards both.
	quotaFloorUsed   map[quotaFloorKey]int
	quotaFloorWindow time.Time
}

// NewWorkflowControlStore constructs a Postgres-backed workflow control store.
func NewWorkflowControlStore(database db.ExecQueryer) *WorkflowControlStore {
	beginner, _ := database.(db.Beginner)
	return &WorkflowControlStore{
		database:                   database,
		beginner:                   beginner,
		DefaultClaimLeaseTTL:       DefaultWorkflowClaimLeaseTTL,
		DefaultHeartbeatInterval:   DefaultWorkflowClaimHeartbeatInterval,
		DefaultExpiredRequeueDelay: DefaultWorkflowExpiredClaimRequeueDelay,
	}
}

// WorkflowControlSchemaSQL returns the DDL for the workflow control plane.
func WorkflowControlSchemaSQL() string {
	return workflowControlSchemaSQL
}

// EnsureSchema applies the workflow control-plane schema DDL.
func (s *WorkflowControlStore) EnsureSchema(ctx context.Context) error {
	if s.database == nil {
		return fmt.Errorf("workflow control store database is required")
	}
	_, err := s.database.ExecContext(ctx, workflowControlSchemaSQL)
	if err != nil {
		return fmt.Errorf("ensure workflow control schema: %w", err)
	}
	_, err = s.database.ExecContext(ctx, workflowCoordinatorStateSchemaSQL)
	if err != nil {
		return fmt.Errorf("ensure workflow coordinator state schema: %w", err)
	}
	return nil
}

// CreateRun upserts one durable workflow run.
func (s *WorkflowControlStore) CreateRun(ctx context.Context, run workflow.Run) error {
	if s.database == nil {
		return fmt.Errorf("workflow control store database is required")
	}
	return s.createRunWithExecutor(ctx, s.database, run)
}

func (s *WorkflowControlStore) createRunWithExecutor(ctx context.Context, executor db.Executor, run workflow.Run) error {
	if err := run.Validate(); err != nil {
		return fmt.Errorf("create workflow run: %w", err)
	}
	finishedAt := nullableRFC3339(run.FinishedAt)
	_, err := executor.ExecContext(
		ctx,
		createWorkflowRunQuery,
		run.RunID,
		string(run.TriggerKind),
		string(run.Status),
		normalizeRequestedScopeSet(run.RequestedScopeSet),
		run.RequestedCollector,
		run.CreatedAt.UTC(),
		run.UpdatedAt.UTC(),
		finishedAt,
	)
	if err != nil {
		return fmt.Errorf("create workflow run: %w", err)
	}
	return nil
}

// GetRunRequestedScopeSet returns the persisted requested_scope_set JSON
// for one workflow run. The claim-time scope query transport
// (eshu-hq/eshu#9432) reads it by the work item's run ID, so the claim
// carries the tenant-filtered set the coordinator persisted at plan time.
// A missing run row is an error: the claim must fail terminal rather than
// resolve an empty transport. The missing-row error wraps
// workflow.ErrRunNotFound so claim transport can tell it apart from a
// retryable read fault. The run_id primary key serves the lookup.
func (s *WorkflowControlStore) GetRunRequestedScopeSet(ctx context.Context, runID string) (string, error) {
	if s.database == nil {
		return "", fmt.Errorf("workflow control store database is required")
	}
	if strings.TrimSpace(runID) == "" {
		return "", fmt.Errorf("workflow run id is required")
	}
	rows, err := s.database.QueryContext(ctx, getWorkflowRunScopeSetQuery, runID)
	if err != nil {
		return "", fmt.Errorf("read workflow run requested scope set: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", fmt.Errorf("read workflow run requested scope set: %w", err)
		}
		return "", fmt.Errorf("workflow run %q not found: %w", runID, workflow.ErrRunNotFound)
	}
	var scopeSet string
	if err := rows.Scan(&scopeSet); err != nil {
		return "", fmt.Errorf("read workflow run requested scope set: %w", err)
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("read workflow run requested scope set: %w", err)
	}
	return scopeSet, nil
}

// EnqueueWorkItems inserts workflow work items in batches.
func (s *WorkflowControlStore) EnqueueWorkItems(ctx context.Context, items []workflow.WorkItem) error {
	if s.database == nil {
		return fmt.Errorf("workflow control store database is required")
	}
	if len(items) == 0 {
		return nil
	}

	for _, item := range items {
		if err := item.Validate(); err != nil {
			return fmt.Errorf("enqueue workflow work items: %w", err)
		}
	}

	inserted := 0
	for i := 0; i < len(items); i += workflowEnqueueBatchSize {
		end := i + workflowEnqueueBatchSize
		if end > len(items) {
			end = len(items)
		}
		// The accepted-row count is deliberately dropped from the signature:
		// EnqueueWorkItems is the unguarded insert path and reports nothing
		// about admission. The guarded scheduler
		// (CreateRunWithWorkItemsIfNoOpenTargets) is the one that must report
		// what actually landed. The count is still summed here so the
		// post-admission statistics gate (#9871) only fires when rows landed.
		accepted, err := s.enqueueWorkItemBatch(ctx, items[i:end])
		if err != nil {
			return err
		}
		inserted += accepted
	}
	// After every batch committed: a bulk admission onto a never-analyzed
	// table leaves the fair-claim candidate on a 19 s plan until autovacuum
	// runs, and the same holds for a bulk onto a table whose statistics
	// describe a trivially small base (#9926). Non-fatal by design; the
	// helper counts and logs its outcome.
	s.maybeAnalyzeWorkflowWorkItems(ctx, telemetry.WorkflowStatsAnalyzeSiteEnqueue, inserted)

	return nil
}

// ClaimNextEligible claims the next bounded work item for one collector actor.
func (s *WorkflowControlStore) ClaimNextEligible(
	ctx context.Context,
	selector workflow.ClaimSelector,
	now time.Time,
	leaseDuration time.Duration,
) (workflow.WorkItem, workflow.Claim, bool, error) {
	if s.database == nil {
		return workflow.WorkItem{}, workflow.Claim{}, false, fmt.Errorf("workflow control store database is required")
	}
	if err := pgshared.ValidateClaimSelector(selector); err != nil {
		return workflow.WorkItem{}, workflow.Claim{}, false, err
	}
	effectiveLeaseTTL, err := s.effectiveClaimLeaseTTL(leaseDuration)
	if err != nil {
		return workflow.WorkItem{}, workflow.Claim{}, false, err
	}
	if quota, ok := s.effectiveClaimQuota(selector.CollectorKind); ok {
		return s.claimNextEligibleWithQuota(ctx, selector, now, effectiveLeaseTTL, quota)
	}

	rows, err := s.database.QueryContext(
		ctx,
		claimNextWorkflowWorkItemQuery,
		string(selector.CollectorKind),
		selector.CollectorInstanceID,
		now.UTC(),
		selector.OwnerID,
		selector.ClaimID,
		now.UTC().Add(effectiveLeaseTTL),
		selector.RotationSalt,
	)
	return finishWorkflowClaim(rows, err)
}

// finishWorkflowClaim scans one claim-statement result set. No rows means no
// eligible work, never an error; both the plain and the quota-gated claim
// statements share this shape so their results stay interchangeable.
func finishWorkflowClaim(rows db.Rows, queryErr error) (workflow.WorkItem, workflow.Claim, bool, error) {
	if queryErr != nil {
		return workflow.WorkItem{}, workflow.Claim{}, false, fmt.Errorf("claim workflow work item: %w", queryErr)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return workflow.WorkItem{}, workflow.Claim{}, false, fmt.Errorf("claim workflow work item: %w", err)
		}
		return workflow.WorkItem{}, workflow.Claim{}, false, nil
	}

	item, claim, err := scanClaimedWorkflowWorkItem(rows)
	if err != nil {
		return workflow.WorkItem{}, workflow.Claim{}, false, fmt.Errorf("claim workflow work item: %w", err)
	}
	if err := rows.Err(); err != nil {
		return workflow.WorkItem{}, workflow.Claim{}, false, fmt.Errorf("claim workflow work item: %w", err)
	}

	return item, claim, true, nil
}

// HeartbeatClaim extends the active ownership epoch.
func (s *WorkflowControlStore) HeartbeatClaim(ctx context.Context, mutation workflow.ClaimMutation) error {
	effectiveLeaseTTL, err := s.effectiveClaimLeaseTTL(mutation.LeaseDuration)
	if err != nil {
		return err
	}
	if mutation.DerivedScannerImage {
		return s.heartbeatDerivedScannerClaim(ctx, mutation, effectiveLeaseTTL)
	}
	return s.execClaimMutation(ctx, claimOpHeartbeat, mutation, heartbeatWorkflowClaimQuery, mutation.ObservedAt.UTC().Add(effectiveLeaseTTL))
}

// CompleteClaim marks the active ownership epoch and work item complete.
func (s *WorkflowControlStore) CompleteClaim(ctx context.Context, mutation workflow.ClaimMutation) error {
	return s.execCompleteClaimMutation(ctx, claimOpComplete, mutation)
}

// ReleaseClaim gives up an active claim without recording a collector failure.
func (s *WorkflowControlStore) ReleaseClaim(ctx context.Context, mutation workflow.ClaimMutation) error {
	return s.execClaimMutation(ctx, claimOpRelease, mutation, releaseWorkflowClaimQuery, time.Time{})
}

// FailClaimRetryable marks the current epoch retryable and requeues the work item.
//
// Three store-side guards (eshu-hq/eshu#10472) keep an external caller that
// omits telemetry or VisibleAt from hot-looping: a blank or whitespace-only
// FailureClass or FailureMessage falls back to a bounded non-empty value; a
// VisibleAt at or before ObservedAt yields to an attempt-driven exponential
// backoff floor (1s..1h), while a strictly future caller VisibleAt is honored
// unchanged; and an item whose AttemptCount has reached the attempt budget
// dead-letters atomically to failed_terminal with
// workflow.FailureClassAttemptBudgetExhausted and failure_terminal = true
// (preserving non-empty caller message, operation, and status code). On
// in-budget requeues, non-empty caller telemetry round-trips untouched.
func (s *WorkflowControlStore) FailClaimRetryable(ctx context.Context, mutation workflow.ClaimMutation) error {
	if mutation.VisibleAt.IsZero() {
		mutation.VisibleAt = mutation.ObservedAt
	}
	mutation.FailureClass = strings.TrimSpace(mutation.FailureClass)
	mutation.FailureMessage = strings.TrimSpace(mutation.FailureMessage)
	return s.execTerminalClaimMutation(ctx, claimOpFailRetryable, mutation, failWorkflowClaimRetryableQuery, true)
}

// FailClaimTerminal marks the current epoch terminal without requeueing.
func (s *WorkflowControlStore) FailClaimTerminal(ctx context.Context, mutation workflow.ClaimMutation) error {
	return s.execTerminalClaimMutation(ctx, claimOpFailTerminal, mutation, failWorkflowClaimTerminalQuery, false)
}

// ReapExpiredClaims expires stale active claims atomically and requeues their work.
//
// An expired lease requeues the work item while its AttemptCount is below
// workflow.DefaultExpiredLeaseMaxRequeues (eshu-hq/eshu#10113). The next
// ClaimNextEligible increments AttemptCount, so every expiry consumes the
// same budget a returned retryable failure consumes; the reap itself adds no
// second increment so one expiry costs exactly one attempt. At or past the
// cap the reaper dead-letters instead: the claim and the work item both go
// failed_terminal with workflow.FailureClassExpiredLeaseBudgetExhausted,
// so a run that never returns cannot loop forever. Normal churn of one or
// two expiries requeues to pending exactly as before.
func (s *WorkflowControlStore) ReapExpiredClaims(
	ctx context.Context,
	asOf time.Time,
	limit int,
	requeueDelay time.Duration,
) ([]workflow.Claim, error) {
	if s.database == nil {
		return nil, fmt.Errorf("workflow control store database is required")
	}
	if limit <= 0 {
		return nil, fmt.Errorf("expired claim limit must be positive")
	}
	effectiveRequeueDelay := s.effectiveExpiredRequeueDelay(requeueDelay)
	rows, err := s.database.QueryContext(
		ctx,
		reapExpiredWorkflowClaimsQuery,
		asOf.UTC(),
		limit,
		asOf.UTC().Add(effectiveRequeueDelay),
		workflow.DefaultExpiredLeaseMaxRequeues(),
		workflow.FailureClassExpiredLeaseBudgetExhausted,
	)
	if err != nil {
		return nil, fmt.Errorf("reap expired workflow claims: %w", err)
	}
	defer func() { _ = rows.Close() }()

	claims := make([]workflow.Claim, 0)
	for rows.Next() {
		claim, err := scanWorkflowClaim(rows)
		if err != nil {
			return nil, fmt.Errorf("reap expired workflow claims: %w", err)
		}
		claims = append(claims, claim)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reap expired workflow claims: %w", err)
	}
	return claims, nil
}

var _ workflow.ControlStore = (*WorkflowControlStore)(nil)

// Folded from workflow_control_release_sql.go (Wave 1A file-count consolidation).
const releaseWorkflowClaimQuery = `
WITH candidate AS (
    SELECT item.work_item_id
    FROM workflow_work_items AS item
    JOIN workflow_claims AS claim
      ON claim.claim_id = $5
     AND claim.work_item_id = item.work_item_id
    WHERE item.work_item_id = $6
      AND item.current_claim_id = $5
      AND item.current_fencing_token = $3
      AND item.current_owner_id = $4
      AND item.status = 'claimed'
      AND claim.fencing_token = $3
      AND claim.owner_id = $4
      AND claim.status = 'active'
    FOR UPDATE OF item, claim
),
updated_claim AS (
    UPDATE workflow_claims AS claim
    SET status = 'released',
        finished_at = $1,
        updated_at = $1
    FROM candidate
    WHERE claim.claim_id = $5
      AND claim.work_item_id = candidate.work_item_id
    RETURNING claim.claim_id
)
UPDATE workflow_work_items AS item
SET status = 'pending',
    current_claim_id = NULL,
    current_owner_id = NULL,
    lease_expires_at = $2,
    visible_at = $1,
    updated_at = $1,
    last_failure_class = NULL,
    last_failure_message = NULL,
    last_failure_operation = NULL,
    last_failure_status_code = NULL,
    last_failure_terminal = NULL
FROM candidate
WHERE item.work_item_id = candidate.work_item_id
  AND EXISTS (SELECT 1 FROM updated_claim)
`
