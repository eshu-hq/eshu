// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const driftRepoReopenTriggerReason = "runtime_repo_terraform_config_change_reopen"

// driftRuntimeTriggerReason is the audit string stamped onto every drift
// intent ConfigStateDriftRuntimeTrigger enqueues. It identifies the producer
// for operator log review, mirroring driftIntentReason for the bootstrap
// Phase 3.5 path.
const driftRuntimeTriggerReason = "runtime_state_snapshot_activation_trigger"

// driftRuntimeTriggerSourceSystem labels ConfigStateDriftRuntimeTrigger's
// enqueues for telemetry purposes (issue #5593) — distinguishes them from
// driftIntentSourceSystem (bootstrap Phase 3.5) on the shared
// CorrelationDriftIntentsEnqueued counter.
const driftRuntimeTriggerSourceSystem = "ingester_runtime_trigger"

// ConfigStateDriftRuntimeTrigger implements ProjectorQueue's
// ConfigStateDriftTrigger by enqueueing one config_state_drift reducer
// intent through the same ReducerIntentWriter contract
// IngestionStore.EnqueueConfigStateDriftIntents uses for its Phase 3.5
// sweep. Wiring this on an ingester's ProjectorQueue closes the gap where a
// terraform_state_snapshot landing outside a bootstrap-index pass was never
// drift-evaluated until the next bootstrap-index run (issue #5593).
//
// Queue is typically the same admission-aware ReducerIntentWriter the
// runtime's runtime.Runtime.IntentWriter uses (see
// cmd/ingester/local_lightweight.go's ingesterAdmissionIntentWriter,
// gate in internal/reduceradmission), so this trigger
// observes the same graph-write-pressure backpressure as every other
// reducer intent instead of bypassing it with a raw queue handle.
//
// This type has no redrive/retry mechanism for a "no config repo owns this
// backend" rejection, and deliberately so — history matters here. A bounded
// redrive for that exact rejection was built, reviewed, and removed across
// three rounds in issue #5593: first it fired unconditionally on every
// activation (re-evaluating generations that never needed it); narrowing it
// to fire only on the observed rejection (moving scheduling into
// tfconfigstate.TerraformConfigStateDriftHandler) fixed that but exposed that
// Handle() re-running on every replay, combined with the ledger row being
// deleted on exhaustion, made EnsureScheduled's ON CONFLICT DO NOTHING
// insert a FRESH row every cycle — an unbounded ~20-minute retry loop for
// every genuinely operator-owned backend, which
// tfstatebackend.Resolver.ResolveConfigCommitForBackend's own doc comment
// names as the dominant real-world cause of this rejection ("the state may
// be operator owned outside Eshu's repo set"). Each fix traded one failure
// mode for another without shrinking the underlying complexity, which is
// the sign the mechanism was solving the problem at the wrong layer.
//
// Issue #5593's acceptance is an OR of two criteria. This trigger satisfies
// criterion 1 on its own terms: a state_snapshot activation always results
// in a drift evaluation attempt, full stop, no further work needed here.
// Criterion 2 ("the read model reports an explicit not-yet-evaluated
// state, covered by a test") is OUT OF SCOPE for this branch — it is being
// addressed in sibling branch 5594-local-backend-default-path, which adds
// an "unresolved" outcome to the config-state drift read surface. Do not
// attempt to satisfy criterion 2 here by re-adding a redrive or a
// terminal/non-terminal distinction on this rejection; that is what the
// three-round history above already tried and removed.
//
// The runtime trigger here does not need a redrive to close criterion 1
// (evaluate on activation, which it now always does). The race a redrive
// would recover — this generation evaluates before its owning config repo
// has synced — self-heals for free on the next real terraform apply: a new
// apply produces a new state_snapshot generation with a new work_item_id
// (proven by TestConfigStateDriftRuntimeTriggerDistinctGenerationsProduceDistinctWorkItemIDs:
// two intents sharing scope+domain but carrying different GenerationID
// values -- exactly what a new apply's bumped serial produces, per
// go/internal/scope/tfstate.go's GenerationID format -- hash to different
// work_item_id values, so the new generation is never blocked by the old
// one's ON CONFLICT DO NOTHING row), evaluated independently by this same
// trigger. A state that never changes again after racing once is the one
// case that does not recover automatically; re-running bootstrap-index
// (which re-scans every active state_snapshot:* scope regardless of age)
// or criterion 2's read-model outcome (sibling branch
// 5594-local-backend-default-path) are the accepted paths for that
// narrower residual gap.
//
// projector.ConfigStateDriftCatchUpSweeper (issue #5593,
// cmd/reducer/config_state_drift_catchup_sweeper.go) does NOT change this: it
// re-enqueues against the same (domain, scope_id, generation_id)
// work_item_id, and a rejected generation already has that row (status
// succeeded), so ON CONFLICT DO NOTHING correctly skips it every sweep. The
// sweeper's actual job is the DIFFERENT, narrower gap of TriggerConfigStateDrift's
// own Enqueue call failing outright (network/timeout/transient Postgres
// error) BEFORE any row was ever written for that generation -- see
// runConfigStateDriftTriggerHook's doc comment in
// projector_queue_config_state_drift_trigger_hook.go for that path's bound.
type ConfigStateDriftRuntimeTrigger struct {
	Queue       runtime.ReducerIntentWriter
	DB          db.ExecQueryer
	Instruments *telemetry.Instruments
}

// TriggerConfigStateDrift enqueues one config_state_drift reducer intent for
// (scopeID, generationID). The reducer queue dedupes work items by
// (domain, scope_id, generation_id) via ON CONFLICT DO NOTHING, so calling
// this for a generation the bootstrap Phase 3.5 sweep already enqueued (or
// vice versa) is a safe no-op, not a duplicate evaluation.
func (t ConfigStateDriftRuntimeTrigger) TriggerConfigStateDrift(
	ctx context.Context,
	scopeID string,
	generationID string,
) error {
	if t.Queue == nil {
		return fmt.Errorf("config state drift runtime trigger requires a reducer intent writer")
	}

	result, err := t.Queue.Enqueue(ctx, []runtime.ReducerIntent{{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducer.DomainConfigStateDrift,
		Reason:       driftRuntimeTriggerReason,
		SourceSystem: driftRuntimeTriggerSourceSystem,
	}})
	if err != nil {
		return fmt.Errorf("enqueue runtime config_state_drift intent: %w", err)
	}

	recordDriftEnqueueCounter(ctx, t.Instruments, result.Count, driftRuntimeTriggerSourceSystem)
	return nil
}

const flagConfigStateDriftInFlightReplayQuery = `
WITH locked AS (
    SELECT work_item_id
    FROM fact_work_items
    WHERE work_item_id = ANY($2::text[])
      AND stage = 'reducer'
      AND domain = 'config_state_drift'
      AND status IN ('claimed', 'running')
      AND NOT cross_scope_replay_required
    ORDER BY work_item_id COLLATE "C" ASC
    FOR NO KEY UPDATE
)
UPDATE fact_work_items AS f
SET cross_scope_replay_required = TRUE,
    last_requeue_reason = 'cross_scope_replay',
    updated_at = $1
FROM locked
WHERE f.work_item_id = locked.work_item_id
  AND f.stage = 'reducer'
  AND f.domain = 'config_state_drift'
  AND f.status IN ('claimed', 'running')
  AND NOT f.cross_scope_replay_required
`

// TriggerConfigStateDriftForRepository evaluates a fingerprint gate over the
// repository's surviving HCL TerraformBackend and TerraformResource facts and,
// when the fingerprint changes (or first appears), re-opens or enqueues
// config_state_drift work items for active state_snapshot:* scopes uniquely
// owned by this repository (#12217).
func (t ConfigStateDriftRuntimeTrigger) TriggerConfigStateDriftForRepository(
	ctx context.Context,
	scopeID string,
	generationID string,
) error {
	scopeID = strings.TrimSpace(scopeID)
	generationID = strings.TrimSpace(generationID)
	if scopeID == "" || generationID == "" {
		return fmt.Errorf("repository scope_id and generation_id are required")
	}
	if t.Queue == nil {
		return fmt.Errorf("config state drift runtime trigger requires a reducer intent writer")
	}
	if t.DB == nil {
		return fmt.Errorf("config state drift repository trigger requires a database queryer")
	}

	store := NewFactStore(t.DB).WithInstruments(t.Instruments)
	overlay := TerraformDriftOverlay{Store: store}
	configBaseQuery, err := deriveDeltaOverlayBaseQuery(tfstate.ActiveRepoTerraformConfigForOverlayQuery, 2)
	if err != nil {
		return fmt.Errorf("derive repo terraform config base query: %w", err)
	}

	var (
		isActiveGeneration bool
		priorFingerprint   string
		hasPrior           bool
		repoLocalPath      string
		mergedRows         []driftOverlayRow
	)
	if err := store.withDeltaOverlaySnapshot(ctx, func(snapshot *deltaOverlaySnapshot) error {
		activeGenID, active, activeErr := tfstate.ReadRepoActiveGeneration(ctx, snapshot.store.database, scopeID)
		if activeErr != nil {
			return fmt.Errorf("read active generation for repository scope %q: %w", scopeID, activeErr)
		}
		if !active || activeGenID != generationID {
			return nil
		}
		isActiveGeneration = true

		priorFingerprint, hasPrior, activeErr = tfstate.ReadSingleStringRow(ctx, snapshot.store.database, tfstate.SelectRepoReopenFingerprintQuery, scopeID)
		if activeErr != nil {
			return fmt.Errorf("read config_state_drift repo reopen fingerprint for %q: %w", scopeID, activeErr)
		}

		localPath, _, localErr := tfstate.ReadSingleStringRow(ctx, snapshot.store.database, tfstate.SelectRepoLocalPathQuery, scopeID)
		if localErr != nil {
			return fmt.Errorf("read repository local_path for %q: %w", scopeID, localErr)
		}
		repoLocalPath = localPath

		rows, _, _, overlayErr := overlay.overlaidRowsOnSnapshot(
			ctx,
			snapshot,
			overlay.sink(terraformDriftReadConfig),
			tfstate.ActiveRepoTerraformConfigForOverlayQuery,
			configBaseQuery,
			[]any{scopeID},
			scanRepoTerraformConfigOverlayRow,
		)
		if overlayErr != nil {
			return fmt.Errorf("load overlaid terraform config rows for %q: %w", scopeID, overlayErr)
		}
		mergedRows = rows
		return nil
	}); err != nil {
		return err
	}
	if !isActiveGeneration {
		return nil
	}

	summaryRows := make([]tfstate.RepoTerraformConfigRow, 0, len(mergedRows))
	for _, row := range mergedRows {
		summaryRows = append(summaryRows, tfstate.RepoTerraformConfigRow{
			RepoID:        row.repoID,
			RelativePath:  row.relativePath,
			StableFactKey: row.stableKey,
			Payload:       row.contextPayload,
		})
	}
	summary, err := tfstate.SummarizeRepoTerraformConfig(repoLocalPath, summaryRows)
	if err != nil {
		return fmt.Errorf("summarize terraform config for %q: %w", scopeID, err)
	}

	if !summary.HasTerraformConfig && !hasPrior {
		return nil
	}
	if hasPrior && summary.ConfigFingerprint == priorFingerprint {
		return nil
	}
	now := time.Now().UTC()
	if !summary.HasTerraformConfig {
		if _, err := t.DB.ExecContext(ctx, tfstate.DeleteRepoReopenFingerprintQuery, scopeID, generationID); err != nil {
			return fmt.Errorf("clear config_state_drift repo reopen fingerprint for %q: %w", scopeID, err)
		}
		return nil
	}

	if err := t.reopenOwnedActiveStateSnapshots(ctx, scopeID, summary, now); err != nil {
		return err
	}

	if _, err := t.DB.ExecContext(ctx, tfstate.UpsertRepoReopenFingerprintQuery, scopeID, generationID, summary.ConfigFingerprint, now); err != nil {
		return fmt.Errorf("upsert config_state_drift repo reopen fingerprint for %q: %w", scopeID, err)
	}
	return nil
}

func (t ConfigStateDriftRuntimeTrigger) reopenOwnedActiveStateSnapshots(
	ctx context.Context,
	repoScopeID string,
	summary tfstate.RepoTerraformConfigSummary,
	now time.Time,
) error {
	candidateScopeIDs := summary.ScopeIDs()
	if len(candidateScopeIDs) == 0 {
		return nil
	}
	activeTargets, err := tfstate.ListActiveStateSnapshotTargets(ctx, t.DB, candidateScopeIDs)
	if err != nil {
		return err
	}
	if len(activeTargets) == 0 {
		return nil
	}

	backendsByScope := make(map[string]tfstate.RepoTerraformBackendTarget, len(summary.Backends))
	for _, target := range summary.Backends {
		backendsByScope[target.ScopeID] = target
	}

	store := NewFactStore(t.DB).WithInstruments(t.Instruments)
	resolver := tfstatebackend.NewResolver(TerraformDriftOverlay{Store: store})

	var ownedIntents []runtime.ReducerIntent
	for _, target := range activeTargets {
		backend, ok := backendsByScope[target.ScopeID]
		if !ok {
			continue
		}
		anchor, resolveErr := resolver.ResolveConfigCommitForBackend(ctx, backend.BackendKind, backend.LocatorHash)
		if errors.Is(resolveErr, tfstatebackend.ErrNoConfigRepoOwnsBackend) ||
			errors.Is(resolveErr, tfstatebackend.ErrAmbiguousBackendOwner) {
			continue
		}
		if resolveErr != nil {
			return fmt.Errorf("resolve unique ownership for state snapshot %q: %w", target.ScopeID, resolveErr)
		}
		if strings.TrimSpace(anchor.ScopeID) != repoScopeID {
			continue
		}
		ownedIntents = append(ownedIntents, runtime.ReducerIntent{
			ScopeID:      target.ScopeID,
			GenerationID: target.GenerationID,
			Domain:       reducer.DomainConfigStateDrift,
			Reason:       driftRepoReopenTriggerReason,
			SourceSystem: driftRuntimeTriggerSourceSystem,
		})
	}
	if len(ownedIntents) == 0 {
		return nil
	}

	workItemIDs := make([]string, len(ownedIntents))
	intentByWorkItem := make(map[string]runtime.ReducerIntent, len(ownedIntents))
	for i, intent := range ownedIntents {
		workItemID := reducerWorkItemID(intent)
		workItemIDs[i] = workItemID
		intentByWorkItem[workItemID] = intent
	}
	sort.Strings(workItemIDs)

	existing, err := tfstate.LoadConfigStateDriftWorkItems(ctx, t.DB, workItemIDs)
	if err != nil {
		return err
	}

	var reopenIDs []string
	var flagIDs []string
	var missingIntents []runtime.ReducerIntent
	for _, id := range workItemIDs {
		state, exists := existing[id]
		if !exists {
			missingIntents = append(missingIntents, intentByWorkItem[id])
			continue
		}
		switch state.Status {
		case "succeeded":
			reopenIDs = append(reopenIDs, id)
		case "claimed", "running":
			if !state.CrossScopeReplayRequired {
				flagIDs = append(flagIDs, id)
			}
		}
	}

	if len(reopenIDs) > 0 {
		reopened, reopenErr := (ReducerQueue{database: t.DB}).ReopenSucceededBatch(
			ctx, reopenIDs, telemetry.RequeueReasonCrossScopeReplay,
		)
		if reopenErr != nil {
			return fmt.Errorf("reopen succeeded config_state_drift work items: %w", reopenErr)
		}
		telemetry.RecordReducerRequeue(ctx, t.Instruments, telemetry.RequeueReasonCrossScopeReplay, reopened)
	}
	if len(flagIDs) > 0 {
		res, flagErr := t.DB.ExecContext(ctx, flagConfigStateDriftInFlightReplayQuery, now, array.StringArray(flagIDs))
		if flagErr != nil {
			return fmt.Errorf("flag in-flight config_state_drift work items for replay: %w", flagErr)
		}
		if flagged, err := res.RowsAffected(); err == nil {
			telemetry.RecordReducerRequeue(ctx, t.Instruments, telemetry.RequeueReasonCrossScopeReplay, flagged)
		}
	}
	if len(missingIntents) > 0 {
		result, enqueueErr := t.Queue.Enqueue(ctx, missingIntents)
		if enqueueErr != nil {
			return fmt.Errorf("enqueue missing config_state_drift work items: %w", enqueueErr)
		}
		recordDriftEnqueueCounter(ctx, t.Instruments, result.Count, driftRuntimeTriggerSourceSystem)
	}
	return nil
}

func scanRepoTerraformConfigOverlayRow(rows db.Rows) (driftOverlayRow, error) {
	var row driftOverlayRow
	var tombstone bool
	if err := rows.Scan(
		&row.factID,
		&row.scopeID,
		&row.generationID,
		&row.stableKey,
		&tombstone,
		&row.repoID,
		&row.relativePath,
		&row.contextPayload,
		&row.observedAt,
	); err != nil {
		return driftOverlayRow{}, err
	}
	return row, nil
}
