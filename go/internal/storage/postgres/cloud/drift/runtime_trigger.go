// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package drift

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	projectorcontract "github.com/eshu-hq/eshu/go/internal/contract/projector"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	factoverlay "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/wake"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/jackc/pgx/v5/pgconn"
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
const (
	driftIntentReason               = pgshared.DriftIntentReasonBootstrap
	driftIntentSourceSystem         = pgshared.DriftIntentSourceSystemBootstrap
	driftRuntimeTriggerSourceSystem = pgshared.DriftRuntimeTriggerSourceSystem
)

var recordDriftEnqueueCounter = pgshared.RecordDriftEnqueueCounter

// ConfigStateDriftRuntimeTrigger implements projectorqueue.ProjectorQueue's
// ConfigStateDriftTrigger by enqueueing one config_state_drift reducer
// intent through the same ReducerIntentWriter contract
// IngestionStore.EnqueueConfigStateDriftIntents uses for its Phase 3.5
// sweep. Wiring this on an ingester's projectorqueue.ProjectorQueue closes the gap where a
// terraform_state_snapshot landing outside a bootstrap-index pass was never
// drift-evaluated until the next bootstrap-index run (issue #5593).
//
// Queue is typically the same admission-aware ReducerIntentWriter the
// runtime's runtime.Runtime.IntentWriter uses (see
// cmd/ingester/local_lightweight.go's ingesterAdmissionIntentWriter,
// gate in internal/reducer/admission), so this trigger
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
	Queue       projectorcontract.ReducerIntentWriter[reducercontract.Domain]
	DB          db.ExecQueryer
	Instruments *telemetry.Instruments
	// Caller is the closed tfstate.TerraformBackendCaller* service label
	// (#10102) this trigger's TerraformDriftOverlay reports on its
	// canonical backend reads. Production wiring sets it alongside
	// Instruments; unset reports unknown at emission time.
	Caller      string
	lockTimeout time.Duration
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

	result, err := t.Queue.Enqueue(ctx, []projectorcontract.ReducerIntent[reducercontract.Domain]{{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducercontract.DomainConfigStateDrift,
		Reason:       driftRuntimeTriggerReason,
		SourceSystem: driftRuntimeTriggerSourceSystem,
	}})
	if err != nil {
		return fmt.Errorf("enqueue runtime config_state_drift intent: %w", err)
	}

	recordDriftEnqueueCounter(ctx, t.Instruments, result.Count, driftRuntimeTriggerSourceSystem)
	return nil
}

var flagConfigStateDriftInFlightReplayQuery = fmt.Sprintf(`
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
    last_requeue_reason = %s,
    updated_at = $1
FROM locked
WHERE f.work_item_id = locked.work_item_id
  AND f.stage = 'reducer'
  AND f.domain = 'config_state_drift'
  AND f.status IN ('claimed', 'running')
  AND NOT f.cross_scope_replay_required
`, telemetry.RequeueReasonCrossScopeReplay.SQLLiteral())

type repoConfigReopenPlan struct {
	summary          tfstate.RepoTerraformConfigSummary
	intents          []projectorcontract.ReducerIntent[reducercontract.Domain]
	activeTargets    int
	ambiguousSkipped int
	unownedSkipped   int
	skipOutcome      string
	superseded       bool
}

type repoConfigReopenTxResult struct {
	flagged    int64
	reopened   int64
	enqueued   int64
	superseded bool
}

// TriggerConfigStateDriftForRepository evaluates a fingerprint gate over the
// repository's surviving HCL TerraformBackend and TerraformResource facts and,
// when the fingerprint changes (or a repository removes its Terraform config or
// declared backend targets), re-opens or enqueues config_state_drift work items
// for affected active state_snapshot:* scopes inside one bounded transaction (#12217).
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
	beginner, ok := t.DB.(db.Beginner)
	if !ok {
		return fmt.Errorf("config state drift repository trigger requires a transactional database")
	}

	plan, err := t.loadRepoConfigReopenPlan(ctx, scopeID, generationID)
	if err != nil {
		telemetry.RecordConfigStateDriftRepoReopenOutcome(ctx, t.Instruments, telemetry.ConfigStateDriftRepoReopenOutcomeError)
		return err
	}
	if plan.superseded {
		telemetry.RecordConfigStateDriftRepoReopenOutcome(ctx, t.Instruments, telemetry.ConfigStateDriftRepoReopenOutcomeSuperseded)
		return nil
	}
	if plan.skipOutcome != "" {
		telemetry.RecordConfigStateDriftRepoReopenOutcome(ctx, t.Instruments, plan.skipOutcome)
		return nil
	}

	txResult, err := t.applyRepoConfigReopenWithRetry(ctx, beginner, scopeID, generationID, plan)
	if err != nil {
		telemetry.RecordConfigStateDriftRepoReopenOutcome(ctx, t.Instruments, telemetry.ConfigStateDriftRepoReopenOutcomeError)
		return err
	}
	if txResult.superseded {
		telemetry.RecordConfigStateDriftRepoReopenOutcome(ctx, t.Instruments, telemetry.ConfigStateDriftRepoReopenOutcomeSuperseded)
		return nil
	}

	if totalRequeued := txResult.reopened + txResult.flagged; totalRequeued > 0 {
		telemetry.RecordReducerRequeue(ctx, t.Instruments, telemetry.RequeueReasonCrossScopeReplay, totalRequeued)
	}
	if txResult.enqueued > 0 {
		recordDriftEnqueueCounter(ctx, t.Instruments, int(txResult.enqueued), driftRuntimeTriggerSourceSystem)
	}
	outcome := classifyRepoConfigReopenOutcome(plan, txResult)
	telemetry.RecordConfigStateDriftRepoReopenOutcome(ctx, t.Instruments, outcome)
	slog.InfoContext(ctx, "config_state_drift repo reopen evaluated",
		"scope_id", scopeID, "generation_id", generationID, "outcome", outcome,
		"has_terraform_config", plan.summary.HasTerraformConfig,
		"active_targets", plan.activeTargets, "owned_targets", len(plan.intents),
		"flagged", txResult.flagged, "reopened", txResult.reopened, "enqueued", txResult.enqueued,
		"ambiguous_skipped", plan.ambiguousSkipped, "unowned_skipped", plan.unownedSkipped)
	return nil
}

func classifyRepoConfigReopenOutcome(plan repoConfigReopenPlan, res repoConfigReopenTxResult) string {
	switch {
	case !plan.summary.HasTerraformConfig:
		return telemetry.ConfigStateDriftRepoReopenOutcomeNonTFCleared
	case len(plan.intents) > 0 || res.reopened+res.flagged+res.enqueued > 0:
		return telemetry.ConfigStateDriftRepoReopenOutcomeReopened
	case plan.activeTargets == 0:
		return telemetry.ConfigStateDriftRepoReopenOutcomeNoActiveTargets
	case plan.ambiguousSkipped > 0:
		return telemetry.ConfigStateDriftRepoReopenOutcomeAmbiguousSkipped
	default:
		return telemetry.ConfigStateDriftRepoReopenOutcomeUnownedSkipped
	}
}

func (t ConfigStateDriftRuntimeTrigger) loadRepoConfigReopenPlan(ctx context.Context, scopeID, generationID string) (repoConfigReopenPlan, error) {
	overlay := TerraformDriftOverlay{DB: t.DB, Instruments: t.Instruments, Caller: t.Caller}
	configBaseQuery, err := factoverlay.DeriveBaseQuery(tfstate.ActiveRepoTerraformConfigForOverlayQuery, 2)
	if err != nil {
		return repoConfigReopenPlan{}, fmt.Errorf("derive repo terraform config base query: %w", err)
	}
	var plan repoConfigReopenPlan
	if err := factoverlay.WithSnapshot(ctx, overlay.overlayEnv(), func(snapshot *factoverlay.Snapshot) error {
		snapDB := snapshot.Env().DB
		activeGenID, active, err := tfstate.ReadRepoActiveGeneration(ctx, snapDB, scopeID)
		if err != nil {
			return fmt.Errorf("read active generation for repository scope %q: %w", scopeID, err)
		}
		if !active || activeGenID != generationID {
			plan.superseded = true
			return nil
		}
		priorState, hasPrior, err := tfstate.ReadRepoReopenFingerprint(ctx, snapDB, scopeID)
		if err != nil {
			return fmt.Errorf("read config_state_drift repo reopen fingerprint for %q: %w", scopeID, err)
		}
		localPath, _, err := tfstate.ReadSingleStringRow(ctx, snapDB, tfstate.SelectRepoLocalPathQuery, scopeID)
		if err != nil {
			return fmt.Errorf("read repository local_path for %q: %w", scopeID, err)
		}
		mergedRows, _, _, err := overlay.overlaidRowsOnSnapshot(ctx, snapshot, overlay.sink(terraformDriftReadConfig),
			tfstate.ActiveRepoTerraformConfigForOverlayQuery, configBaseQuery, []any{scopeID}, scanRepoTerraformConfigOverlayRow)
		if err != nil {
			return fmt.Errorf("load overlaid terraform config rows for %q: %w", scopeID, err)
		}
		summaryRows := make([]tfstate.RepoTerraformConfigRow, len(mergedRows))
		for i, row := range mergedRows {
			summaryRows[i] = tfstate.RepoTerraformConfigRow{
				RepoID: row.repoID, RelativePath: row.relativePath, StableFactKey: row.stableKey, Payload: row.contextPayload,
			}
		}
		summary, err := tfstate.SummarizeRepoTerraformConfig(localPath, summaryRows)
		if err != nil {
			return fmt.Errorf("summarize terraform config for %q: %w", scopeID, err)
		}
		plan.summary = summary
		if !summary.HasTerraformConfig && !hasPrior {
			plan.skipOutcome = telemetry.ConfigStateDriftRepoReopenOutcomeNonTFSkip
			return nil
		}
		if hasPrior && summary.ConfigFingerprint == priorState.ConfigFingerprint {
			plan.skipOutcome = telemetry.ConfigStateDriftRepoReopenOutcomeUnchanged
			return nil
		}
		return t.resolveRepoReopenIntentsOnSnapshot(ctx, snapshot, overlay, scopeID, priorState.BackendTargets, &plan)
	}); err != nil {
		return repoConfigReopenPlan{}, err
	}
	return plan, nil
}

func (t ConfigStateDriftRuntimeTrigger) resolveRepoReopenIntentsOnSnapshot(
	ctx context.Context, snapshot *factoverlay.Snapshot, overlay TerraformDriftOverlay,
	repoScopeID string, priorTargets []tfstate.RepoTerraformBackendTarget, plan *repoConfigReopenPlan,
) error {
	unionTargets := tfstate.MergeRepoBackendTargets(priorTargets, plan.summary.Backends)
	if len(unionTargets) == 0 {
		return nil
	}
	activeTargets, err := tfstate.ListActiveStateSnapshotTargets(ctx, snapshot.Env().DB, tfstate.ScopeIDsForTargets(unionTargets))
	if err != nil {
		return err
	}
	plan.activeTargets = len(activeTargets)
	if len(activeTargets) == 0 {
		return nil
	}
	grouped, err := overlay.listTerraformBackendsByLocatorsOnSnapshot(ctx, snapshot, tfstate.LocatorKeysForActiveTargets(unionTargets, activeTargets))
	if err != nil {
		return fmt.Errorf("list terraform backends by locators: %w", err)
	}
	eval, err := tfstate.EvaluateRepoReopenTargets(ctx, repoScopeID, activeTargets, priorTargets, plan.summary.Backends, grouped)
	if err != nil {
		return err
	}
	plan.ambiguousSkipped, plan.unownedSkipped = eval.AmbiguousSkipped, eval.UnownedSkipped
	for _, target := range eval.Selected {
		plan.intents = append(plan.intents, projectorcontract.ReducerIntent[reducercontract.Domain]{
			ScopeID: target.ScopeID, GenerationID: target.GenerationID,
			Domain: reducercontract.DomainConfigStateDrift, Reason: driftRepoReopenTriggerReason, SourceSystem: driftRuntimeTriggerSourceSystem,
		})
	}
	return nil
}

func (t ConfigStateDriftRuntimeTrigger) applyRepoConfigReopenWithRetry(
	ctx context.Context,
	beginner db.Beginner,
	scopeID string,
	generationID string,
	plan repoConfigReopenPlan,
) (repoConfigReopenTxResult, error) {
	timeout := t.lockTimeout
	if timeout <= 0 {
		timeout = pgshared.DefaultCompletionWakeLockTimeout
	}
	for attempt := 0; ; attempt++ {
		res, err := t.applyRepoConfigReopenInTx(ctx, beginner, timeout, time.Now().UTC(), scopeID, generationID, plan)
		if err == nil {
			return res, nil
		}
		if !isTransientRepoReopenContention(err) || attempt >= pgshared.CompletionWakeMaxContentionRetries {
			return repoConfigReopenTxResult{}, err
		}
		if waitErr := pgshared.WaitCompletionWakeRetry(ctx, pgshared.CompletionWakeContentionBackoff()); waitErr != nil {
			return repoConfigReopenTxResult{}, waitErr
		}
	}
}

func (t ConfigStateDriftRuntimeTrigger) applyRepoConfigReopenInTx(
	ctx context.Context,
	beginner db.Beginner,
	timeout time.Duration,
	now time.Time,
	scopeID string,
	generationID string,
	plan repoConfigReopenPlan,
) (repoConfigReopenTxResult, error) {
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return repoConfigReopenTxResult{}, fmt.Errorf("begin config_state_drift repo reopen tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if _, err := tx.ExecContext(ctx, "SELECT set_config('lock_timeout', $1, true)", fmt.Sprintf("%dms", timeout.Milliseconds())); err != nil {
		return repoConfigReopenTxResult{}, fmt.Errorf("config_state_drift repo reopen set lock timeout: %w", err)
	}

	sortedIDs, sortedIntents := sortAndDedupeRepoReopenIntents(plan.intents)
	var res repoConfigReopenTxResult
	reopenQuery := reducerqueue.ReopenSucceededReducerWorkBatch(telemetry.RequeueReasonCrossScopeReplay)
	for start := 0; start < len(sortedIDs); start += reducerqueue.ReopenSucceededBatchSize {
		end := min(start+reducerqueue.ReopenSucceededBatchSize, len(sortedIDs))
		chunkIDs, chunkIntents := sortedIDs[start:end], sortedIntents[start:end]

		flaggedDelta, flagErr := tfstate.ExecTxRowsAffected(ctx, tx, "flag in-flight config_state_drift work items for replay", flagConfigStateDriftInFlightReplayQuery, now, array.StringArray(chunkIDs))
		if flagErr != nil {
			return repoConfigReopenTxResult{}, flagErr
		}
		res.flagged += flaggedDelta

		reopenedDelta, reopenErr := tfstate.ExecTxRowsAffected(ctx, tx, "reopen succeeded config_state_drift work items", reopenQuery, now, array.StringArray(chunkIDs))
		if reopenErr != nil {
			return repoConfigReopenTxResult{}, reopenErr
		}
		res.reopened += reopenedDelta

		enqueuedDelta, enqueueErr := reducerqueue.NewReducerQueue(tx, "", 0).EnqueueReducerBatch(ctx, chunkIntents, now)
		if enqueueErr != nil {
			return repoConfigReopenTxResult{}, fmt.Errorf("enqueue missing config_state_drift work items: %w", enqueueErr)
		}
		res.enqueued += enqueuedDelta
	}

	affected, fpErr := tfstate.PersistRepoReopenFingerprintInTx(ctx, tx, scopeID, generationID, plan.summary, now)
	if fpErr != nil {
		return repoConfigReopenTxResult{}, fpErr
	}
	if affected == 0 {
		res.superseded = true
		return res, nil
	}
	if res.reopened+res.enqueued > 0 {
		if err := wake.NotifyReducerDomains(ctx, tx, string(reducercontract.DomainConfigStateDrift)); err != nil {
			return repoConfigReopenTxResult{}, fmt.Errorf("notify config_state_drift reducer wake: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return repoConfigReopenTxResult{}, fmt.Errorf("commit config_state_drift repo reopen tx: %w", err)
	}
	committed = true
	return res, nil
}

func sortAndDedupeRepoReopenIntents(intents []projectorcontract.ReducerIntent[reducercontract.Domain]) ([]string, []projectorcontract.ReducerIntent[reducercontract.Domain]) {
	if len(intents) == 0 {
		return nil, nil
	}
	// Precompute each work item id once (#11215): deriving inside the sort
	// comparator would pay one SHA-256 per comparison (O(n log n) hashes)
	// instead of one per intent.
	type intentWithID struct {
		id     string
		intent projectorcontract.ReducerIntent[reducercontract.Domain]
	}
	sorted := make([]intentWithID, len(intents))
	for i, intent := range intents {
		sorted[i] = intentWithID{id: reducerqueue.ReducerWorkItemID(intent), intent: intent}
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].id < sorted[j].id })
	ids := make([]string, 0, len(sorted))
	deduped := make([]projectorcontract.ReducerIntent[reducercontract.Domain], 0, len(sorted))
	for _, entry := range sorted {
		if len(ids) == 0 || ids[len(ids)-1] != entry.id {
			ids = append(ids, entry.id)
			deduped = append(deduped, entry.intent)
		}
	}
	return ids, deduped
}

func isTransientRepoReopenContention(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	switch pgErr.Code {
	case "55P03", "40P01", "40001":
		return true
	default:
		return false
	}
}

func scanRepoTerraformConfigOverlayRow(rows db.Rows) (driftOverlayRow, error) {
	var row driftOverlayRow
	var tombstone bool
	err := rows.Scan(&row.factID, &row.scopeID, &row.generationID, &row.stableKey, &tombstone, &row.repoID, &row.relativePath, &row.contextPayload, &row.observedAt)
	if err != nil {
		return driftOverlayRow{}, err
	}
	return row, nil
}
