// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	// claimAssetDirtyTriggersSQL claims up to $1 unleased or expired-lease rows
	// oldest-first without blocking other workers or concurrent Enqueue upserts
	// (FOR UPDATE SKIP LOCKED). Re-checking the lease predicate on the outer
	// UPDATE provides defense-in-depth alongside Read Committed EvalPlanQual.
	claimAssetDirtyTriggersSQL = `
WITH picked AS (
    SELECT asset_scope_id
    FROM supply_chain_impact_asset_dirty_triggers
    WHERE claim_until IS NULL OR claim_until <= $2
    ORDER BY updated_at ASC, asset_scope_id ASC
    FOR UPDATE SKIP LOCKED
    LIMIT $1
)
UPDATE supply_chain_impact_asset_dirty_triggers AS t
SET claim_owner = $3, claim_until = $4
FROM picked
WHERE t.asset_scope_id = picked.asset_scope_id
  AND (t.claim_until IS NULL OR t.claim_until <= $2)
RETURNING t.asset_scope_id, t.dirty_version, t.trigger_reason, t.source_scope_id, t.enqueued_at, t.updated_at, t.coalesced_count`

	// releaseAssetDirtyTriggerClaimSQL clears a worker's lease when a concurrent
	// enqueue bumped dirty_version before CAS completion, fenced on claim_owner
	// so an expired worker never clobbers another worker's takeover lease.
	releaseAssetDirtyTriggerClaimSQL = `
UPDATE supply_chain_impact_asset_dirty_triggers
SET claim_owner = NULL, claim_until = NULL
WHERE asset_scope_id = $1
  AND claim_owner = $2`

	// backoffAssetDirtyTriggerClaimSQL defers a row after a transient dispatch
	// error so healthy rows behind it claim immediately, fenced on claim_owner.
	backoffAssetDirtyTriggerClaimSQL = `
UPDATE supply_chain_impact_asset_dirty_triggers
SET claim_owner = NULL, claim_until = $3
WHERE asset_scope_id = $1
  AND claim_owner = $2`

	// assetDirtyTriggerManifestMarkerOnlySQL checks whether an asset scope's
	// active generation holds only a manifest_dependency marker work item so
	// Stage 2A does not spin-reopen manifest markers before Stage 2B.
	assetDirtyTriggerManifestMarkerOnlySQL = `
SELECT
    COUNT(*) FILTER (WHERE COALESCE(work.payload->>'trigger', '') = '` + supplychaincore.TriggerManifestDependency + `'),
    COUNT(*) FILTER (WHERE COALESCE(work.payload->>'trigger', '') <> '` + supplychaincore.TriggerManifestDependency + `')
FROM fact_work_items AS work
JOIN ingestion_scopes AS scope
  ON scope.scope_id = work.scope_id
 AND scope.active_generation_id = work.generation_id
WHERE work.scope_id = $1
  AND work.stage = 'reducer'
  AND work.domain = 'supply_chain_impact'
  AND work.status IN ` + reopenSupplyChainImpactMatchedStatuses

	defaultAssetDirtyTriggerConsumerWorkers   = 2
	defaultAssetDirtyTriggerConsumerBatchSize = 32
	defaultAssetDirtyTriggerConsumerLease     = 60 * time.Second
	defaultAssetDirtyTriggerConsumerPoll      = 2 * time.Second
	defaultAssetDirtyTriggerConsumerBackoff   = 30 * time.Second
)

// ClaimAssetDirtyTriggers claims up to limit eligible rows on
// supply_chain_impact_asset_dirty_triggers under claimOwner until now+leaseDuration.
func (s SupplyChainImpactAssetDirtyTriggerStore) ClaimAssetDirtyTriggers(ctx context.Context, claimOwner string, now time.Time, leaseDuration time.Duration, limit int) ([]supplychaincore.AssetDirtyTriggerRow, error) {
	return ClaimAssetDirtyTriggers(ctx, s.DB, claimOwner, now, leaseDuration, limit)
}

// ReleaseAssetDirtyTriggerClaim releases a claim fenced on claimOwner so a row
// whose dirty_version bumped concurrently is immediately claimable.
func (s SupplyChainImpactAssetDirtyTriggerStore) ReleaseAssetDirtyTriggerClaim(ctx context.Context, assetScopeID, claimOwner string) (bool, error) {
	return ReleaseAssetDirtyTriggerClaim(ctx, s.DB, assetScopeID, claimOwner)
}

// BackoffAssetDirtyTriggerClaim releases claimOwner and defers claimability
// until until after a transient dispatch error.
func (s SupplyChainImpactAssetDirtyTriggerStore) BackoffAssetDirtyTriggerClaim(ctx context.Context, assetScopeID, claimOwner string, until time.Time) (bool, error) {
	return BackoffAssetDirtyTriggerClaim(ctx, s.DB, assetScopeID, claimOwner, until)
}

// ClaimAssetDirtyTriggers claims up to limit eligible rows using
// FOR UPDATE SKIP LOCKED ordered oldest-first by (updated_at ASC, asset_scope_id ASC).
func ClaimAssetDirtyTriggers(ctx context.Context, database db.Queryer, claimOwner string, now time.Time, leaseDuration time.Duration, limit int) ([]supplychaincore.AssetDirtyTriggerRow, error) {
	if database == nil {
		return nil, errors.New("asset dirty trigger database is required")
	}
	owner := strings.TrimSpace(claimOwner)
	if owner == "" {
		return nil, errors.New("claim_owner is required")
	}
	if leaseDuration <= 0 {
		return nil, fmt.Errorf("leaseDuration must be positive, got %v", leaseDuration)
	}
	if limit <= 0 {
		return nil, nil
	}
	nowUTC := now.UTC()
	rows, err := database.QueryContext(ctx, claimAssetDirtyTriggersSQL, limit, nowUTC, owner, nowUTC.Add(leaseDuration))
	if err != nil {
		return nil, fmt.Errorf("claim supply chain impact asset dirty triggers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []supplychaincore.AssetDirtyTriggerRow
	for rows.Next() {
		var row supplychaincore.AssetDirtyTriggerRow
		if err := rows.Scan(&row.AssetScopeID, &row.DirtyVersion, &row.TriggerReason, &row.SourceScopeID, &row.EnqueuedAt, &row.UpdatedAt, &row.CoalescedCount); err != nil {
			return nil, fmt.Errorf("scan claimed supply chain impact asset dirty trigger: %w", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("claim supply chain impact asset dirty triggers: %w", err)
	}
	return out, nil
}

func execAssetDirtyTriggerClaimFence(ctx context.Context, database db.Queryer, query, op, assetScopeID, claimOwner string, extra ...any) (bool, error) {
	if database == nil {
		return false, errors.New("asset dirty trigger database is required")
	}
	scope := strings.TrimSpace(assetScopeID)
	owner := strings.TrimSpace(claimOwner)
	if scope == "" || owner == "" {
		return false, errors.New("asset_scope_id and claim_owner are required")
	}
	execer, ok := database.(db.Executor)
	if !ok {
		return false, errors.New("asset dirty trigger database does not support ExecContext")
	}
	args := append([]any{scope, owner}, extra...)
	res, err := execer.ExecContext(ctx, query, args...)
	if err != nil {
		return false, fmt.Errorf("%s supply chain impact asset dirty trigger claim: %w", op, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("count %s supply chain impact asset dirty trigger claim: %w", op, err)
	}
	return affected > 0, nil
}

// ReleaseAssetDirtyTriggerClaim clears claim_owner and claim_until for
// assetScopeID only when claim_owner matches claimOwner.
func ReleaseAssetDirtyTriggerClaim(ctx context.Context, database db.Queryer, assetScopeID, claimOwner string) (bool, error) {
	return execAssetDirtyTriggerClaimFence(ctx, database, releaseAssetDirtyTriggerClaimSQL, "release", assetScopeID, claimOwner)
}

// BackoffAssetDirtyTriggerClaim clears claim_owner and sets claim_until = until
// for assetScopeID only when claim_owner matches claimOwner.
func BackoffAssetDirtyTriggerClaim(ctx context.Context, database db.Queryer, assetScopeID, claimOwner string, until time.Time) (bool, error) {
	return execAssetDirtyTriggerClaimFence(ctx, database, backoffAssetDirtyTriggerClaimSQL, "backoff", assetScopeID, claimOwner, until.UTC())
}

// HasOnlyManifestDependencyMarker reports whether assetScopeID's active
// generation holds only a manifest_dependency marker supply_chain_impact work
// item (and no non-marker supply_chain_impact work item).
func (s SupplyChainImpactFanOutStore) HasOnlyManifestDependencyMarker(ctx context.Context, assetScopeID string) (bool, error) {
	if s.DB == nil {
		return false, errors.New("supply chain impact fan-out database is required")
	}
	rows, err := s.DB.QueryContext(ctx, assetDirtyTriggerManifestMarkerOnlySQL, strings.TrimSpace(assetScopeID))
	if err != nil {
		return false, fmt.Errorf("check supply chain impact manifest marker: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var markerCount, nonMarkerCount int64
	if rows.Next() {
		if err := rows.Scan(&markerCount, &nonMarkerCount); err != nil {
			return false, fmt.Errorf("scan supply chain impact manifest marker check: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("check supply chain impact manifest marker: %w", err)
	}
	return markerCount > 0 && nonMarkerCount == 0, nil
}

// AssetDirtyTriggerQueue is the queue storage port used by
// SupplyChainImpactAssetDirtyTriggerConsumer.
type AssetDirtyTriggerQueue interface {
	ClaimAssetDirtyTriggers(ctx context.Context, claimOwner string, now time.Time, leaseDuration time.Duration, limit int) ([]supplychaincore.AssetDirtyTriggerRow, error)
	CompleteClaimedAssetDirtyTrigger(ctx context.Context, assetScopeID, claimOwner string, observedVersion int64) (bool, error)
	ReleaseAssetDirtyTriggerClaim(ctx context.Context, assetScopeID, claimOwner string) (bool, error)
	BackoffAssetDirtyTriggerClaim(ctx context.Context, assetScopeID, claimOwner string, until time.Time) (bool, error)
	ObserveAssetDirtyTriggerBacklogDepth(ctx context.Context) (int64, error)
}

// AssetDirtyTriggerReopener is the durable queue handoff port used by
// SupplyChainImpactAssetDirtyTriggerConsumer.
type AssetDirtyTriggerReopener interface {
	HasOnlyManifestDependencyMarker(ctx context.Context, assetScopeID string) (bool, error)
	ReopenHolderDetailed(ctx context.Context, holderScopeID string, origin supplychaincore.FanOutOrigin) (supplychaincore.FanOutReopen, error)
}

var (
	_ AssetDirtyTriggerQueue    = SupplyChainImpactAssetDirtyTriggerStore{}
	_ AssetDirtyTriggerReopener = SupplyChainImpactFanOutStore{}
)

// AssetDirtyTriggerConsumerBatchReport summarizes one claimed batch.
type AssetDirtyTriggerConsumerBatchReport struct {
	Claimed                int
	Completed              int
	Requeued               int
	LeaseLost              int
	NonAssetCleared        int
	ManifestMarkerDeferred int
	NoActiveGeneration     int
	DeadLetterSkipped      int
	BackedOff              int
}

// SupplyChainImpactAssetDirtyTriggerConsumer drains
// supply_chain_impact_asset_dirty_triggers concurrently across workers using
// FOR UPDATE SKIP LOCKED leases, durable fact_work_items reopen/enqueue handoff
// (never inline evaluation, never a single-leader advisory lock), and
// post-commit CAS dirty_version completion (#11943 Stage 2A).
type SupplyChainImpactAssetDirtyTriggerConsumer struct {
	Queue                       AssetDirtyTriggerQueue
	Reopener                    AssetDirtyTriggerReopener
	Instruments                 *telemetry.Instruments
	ClaimOwnerPrefix            string
	Workers                     int
	BatchSize                   int
	LeaseDuration               time.Duration
	PollInterval                time.Duration
	BackoffDuration             time.Duration
	Logger                      *slog.Logger
	Now                         func() time.Time
	AssetOwnedEvaluationEnabled bool
}

func (c SupplyChainImpactAssetDirtyTriggerConsumer) instruments() *telemetry.Instruments {
	if c.Instruments != nil {
		return c.Instruments
	}
	if store, ok := c.Queue.(SupplyChainImpactAssetDirtyTriggerStore); ok {
		return store.Instruments
	}
	if store, ok := c.Queue.(*SupplyChainImpactAssetDirtyTriggerStore); ok && store != nil {
		return store.Instruments
	}
	return nil
}

func (c SupplyChainImpactAssetDirtyTriggerConsumer) defaults() (workers, batchSize int, lease, poll, backoff time.Duration, prefix string) {
	workers, batchSize = c.Workers, c.BatchSize
	if workers <= 0 {
		workers = defaultAssetDirtyTriggerConsumerWorkers
	}
	if batchSize <= 0 {
		batchSize = defaultAssetDirtyTriggerConsumerBatchSize
	}
	lease, poll, backoff = c.LeaseDuration, c.PollInterval, c.BackoffDuration
	if lease <= 0 {
		lease = defaultAssetDirtyTriggerConsumerLease
	}
	if poll <= 0 {
		poll = defaultAssetDirtyTriggerConsumerPoll
	}
	if backoff <= 0 {
		backoff = defaultAssetDirtyTriggerConsumerBackoff
	}
	prefix = strings.TrimSpace(c.ClaimOwnerPrefix)
	if prefix == "" {
		prefix = "asset-dirty-trigger-consumer"
	}
	return workers, batchSize, lease, poll, backoff, prefix
}

func (c SupplyChainImpactAssetDirtyTriggerConsumer) clock() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

// ProcessBatch claims up to BatchSize rows under claimOwner and hands each row
// off to fact_work_items before CAS-completing its dirty_version.
func (c SupplyChainImpactAssetDirtyTriggerConsumer) ProcessBatch(ctx context.Context, claimOwner string) (AssetDirtyTriggerConsumerBatchReport, error) {
	var report AssetDirtyTriggerConsumerBatchReport
	if c.Queue == nil || c.Reopener == nil {
		return report, errors.New("asset dirty trigger consumer requires Queue and Reopener")
	}
	_, batchSize, lease, _, backoff, _ := c.defaults()
	claimed, err := c.Queue.ClaimAssetDirtyTriggers(ctx, claimOwner, c.clock(), lease, batchSize)
	if err != nil {
		return report, err
	}
	report.Claimed = len(claimed)
	for _, row := range claimed {
		c.processRow(ctx, claimOwner, backoff, row, &report)
	}
	return report, nil
}

func (c SupplyChainImpactAssetDirtyTriggerConsumer) processRow(ctx context.Context, claimOwner string, backoff time.Duration, row supplychaincore.AssetDirtyTriggerRow, report *AssetDirtyTriggerConsumerBatchReport) {
	allowedScope := supplychaincore.IsAssetDirtyTriggerScope(row.AssetScopeID) ||
		(row.TriggerReason == supplychaincore.TriggerReasonSuppression && supplychaincore.IsSuppressionInvalidationScope(row.AssetScopeID))
	if !allowedScope {
		if c.Logger != nil {
			c.Logger.WarnContext(ctx, "supply chain impact asset dirty trigger cleared non-asset scope",
				"asset_scope_id", row.AssetScopeID, "dirty_version", row.DirtyVersion, "source_scope_id", row.SourceScopeID)
		}
		report.NonAssetCleared++
		c.completeOrRelease(ctx, claimOwner, backoff, row, report)
		return
	}
	if !c.AssetOwnedEvaluationEnabled {
		markerOnly, err := c.Reopener.HasOnlyManifestDependencyMarker(ctx, row.AssetScopeID)
		if err != nil {
			c.backoffRow(ctx, claimOwner, backoff, row, "manifest_marker_check_failed", err, report)
			return
		}
		if markerOnly {
			if c.Logger != nil {
				c.Logger.InfoContext(ctx, "supply chain impact asset dirty trigger deferred for manifest marker",
					"reason", "manifest_marker_deferred_stage2b", "asset_scope_id", row.AssetScopeID,
					"dirty_version", row.DirtyVersion, "source_scope_id", row.SourceScopeID)
			}
			report.ManifestMarkerDeferred++
			c.completeOrRelease(ctx, claimOwner, backoff, row, report)
			return
		}
	}
	reopen, err := c.Reopener.ReopenHolderDetailed(ctx, row.AssetScopeID, supplychaincore.FanOutOrigin{
		SourceScopeID:    row.SourceScopeID,
		CVEIDs:           nil,
		Stage2B1Backfill: c.AssetOwnedEvaluationEnabled && row.TriggerReason == supplychaincore.TriggerReasonStage2B1Backfill,
	})
	if err != nil {
		c.backoffRow(ctx, claimOwner, backoff, row, "reopen_failed", err, report)
		return
	}
	switch reopen.Outcome {
	case supplychaincore.FanOutNoActiveGeneration:
		report.NoActiveGeneration++
		if c.Logger != nil {
			c.Logger.WarnContext(ctx, "supply chain impact asset dirty trigger cleared with no active generation",
				"asset_scope_id", row.AssetScopeID, "dirty_version", row.DirtyVersion, "outcome", string(reopen.Outcome))
		}
	case supplychaincore.FanOutDeadLetterSkipped:
		report.DeadLetterSkipped++
		if c.Logger != nil {
			c.Logger.WarnContext(ctx, "supply chain impact asset dirty trigger cleared for unsafe dead-letter scope",
				"asset_scope_id", row.AssetScopeID, "dirty_version", row.DirtyVersion,
				"outcome", string(reopen.Outcome), "prior_failure_class", reopen.PriorFailureClass)
		}
	case supplychaincore.FanOutReopened,
		supplychaincore.FanOutReplayFlagged,
		supplychaincore.FanOutPendingNoop,
		supplychaincore.FanOutEnqueued,
		supplychaincore.FanOutStampWidened,
		supplychaincore.FanOutShadowWouldSkip,
		supplychaincore.FanOutDeadLetterReopened:
	}
	c.completeOrRelease(ctx, claimOwner, backoff, row, report)
}

func (c SupplyChainImpactAssetDirtyTriggerConsumer) completeOrRelease(ctx context.Context, claimOwner string, backoff time.Duration, row supplychaincore.AssetDirtyTriggerRow, report *AssetDirtyTriggerConsumerBatchReport) {
	deleted, err := c.Queue.CompleteClaimedAssetDirtyTrigger(ctx, row.AssetScopeID, claimOwner, row.DirtyVersion)
	if err != nil {
		c.backoffRow(ctx, claimOwner, backoff, row, "complete_failed", err, report)
		return
	}
	if deleted {
		report.Completed++
		return
	}
	released, relErr := c.Queue.ReleaseAssetDirtyTriggerClaim(ctx, row.AssetScopeID, claimOwner)
	if relErr != nil {
		c.instruments().RecordSupplyChainImpactAssetDirtyTriggersCompleted(
			ctx, telemetry.SupplyChainImpactAssetDirtyTriggerCompleteOutcomeError, 1,
		)
		if c.Logger != nil {
			c.Logger.WarnContext(ctx, "supply chain impact asset dirty trigger release after cas miss failed",
				"asset_scope_id", row.AssetScopeID, "dirty_version", row.DirtyVersion, "claim_owner", claimOwner, "error", relErr)
		}
		return
	}
	if released {
		report.Requeued++
		c.instruments().RecordSupplyChainImpactAssetDirtyTriggersCompleted(
			ctx, telemetry.SupplyChainImpactAssetDirtyTriggerCompleteOutcomeRequeued, 1,
		)
		return
	}
	report.LeaseLost++
	c.instruments().RecordSupplyChainImpactAssetDirtyTriggersCompleted(
		ctx, telemetry.SupplyChainImpactAssetDirtyTriggerCompleteOutcomeLeaseLost, 1,
	)
	if c.Logger != nil {
		c.Logger.WarnContext(ctx, "supply chain impact asset dirty trigger lease lost before completion",
			"asset_scope_id", row.AssetScopeID, "dirty_version", row.DirtyVersion, "claim_owner", claimOwner)
	}
}

func (c SupplyChainImpactAssetDirtyTriggerConsumer) backoffRow(ctx context.Context, claimOwner string, backoff time.Duration, row supplychaincore.AssetDirtyTriggerRow, reason string, cause error, report *AssetDirtyTriggerConsumerBatchReport) {
	report.BackedOff++
	until := c.clock().Add(backoff)
	if _, err := c.Queue.BackoffAssetDirtyTriggerClaim(ctx, row.AssetScopeID, claimOwner, until); err != nil && c.Logger != nil {
		c.Logger.WarnContext(ctx, "supply chain impact asset dirty trigger backoff update failed",
			"asset_scope_id", row.AssetScopeID, "claim_owner", claimOwner, "reason", reason, "error", err)
	}
	if c.Logger != nil {
		c.Logger.WarnContext(ctx, "supply chain impact asset dirty trigger dispatch deferred",
			"asset_scope_id", row.AssetScopeID, "dirty_version", row.DirtyVersion,
			"reason", reason, "backoff_until", until, "error", cause)
	}
}

// Run launches Workers concurrent claim/handoff goroutines plus periodic
// backlog-depth observation until ctx is cancelled.
func (c SupplyChainImpactAssetDirtyTriggerConsumer) Run(ctx context.Context) error {
	if c.Queue == nil || c.Reopener == nil {
		return errors.New("asset dirty trigger consumer requires Queue and Reopener")
	}
	workerCount, batchSize, _, poll, _, prefix := c.defaults()
	var wg sync.WaitGroup
	wg.Add(workerCount + 1)
	go func() {
		defer wg.Done()
		c.observeLoop(ctx, poll)
	}()
	for i := range workerCount {
		claimOwner := fmt.Sprintf("%s:w%d", prefix, i)
		go func() {
			defer wg.Done()
			c.workerLoop(ctx, claimOwner, batchSize, poll)
		}()
	}
	wg.Wait()
	return ctx.Err()
}

func (c SupplyChainImpactAssetDirtyTriggerConsumer) observeLoop(ctx context.Context, poll time.Duration) {
	observe := func() {
		if _, err := c.Queue.ObserveAssetDirtyTriggerBacklogDepth(ctx); err != nil && ctx.Err() == nil && c.Logger != nil {
			c.Logger.WarnContext(ctx, "observe supply chain impact asset dirty triggers backlog depth failed", "error", err)
		}
	}
	observe()
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			observe()
		}
	}
}

func (c SupplyChainImpactAssetDirtyTriggerConsumer) workerLoop(ctx context.Context, claimOwner string, batchSize int, poll time.Duration) {
	for {
		if ctx.Err() != nil {
			return
		}
		report, err := c.ProcessBatch(ctx, claimOwner)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if c.Logger != nil {
				c.Logger.WarnContext(ctx, "supply chain impact asset dirty trigger batch failed", "claim_owner", claimOwner, "error", err)
			}
		} else if report.Claimed >= batchSize {
			continue
		}
		timer := time.NewTimer(poll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
