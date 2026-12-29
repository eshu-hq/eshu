// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/jackc/pgx/v5/pgconn"

	phasecontract "github.com/eshu-hq/eshu/go/internal/contract/phase"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

const workflowRunReconciliationMaxAttempts = 3

const listWorkflowRunsForReconciliationQuery = `
SELECT
    run_id,
    trigger_kind,
    status,
    requested_scope_set::text,
    requested_collector,
    created_at,
    updated_at,
    finished_at
FROM workflow_runs
WHERE status NOT IN ('complete', 'failed')
ORDER BY updated_at ASC, run_id ASC
`

// listWorkflowCollectorProgressQuery reads every per-collector count that
// ReconcileRunProgress validates against each other — including the #9257
// factless-completed count (see run_reconciliation_factless.go) — in one
// statement, so they all come from one READ COMMITTED snapshot. A separate
// factless probe ran after this query and counted completions that landed
// in between, breaking the factless <= completed invariant and failing the
// whole reconcile tick whenever collectors finished work concurrently.
const listWorkflowCollectorProgressQuery = `
SELECT
    item.collector_kind,
    COUNT(*) AS total_work_items,
    COUNT(*) FILTER (WHERE item.status = 'pending') AS pending_work_items,
    COUNT(*) FILTER (WHERE item.status = 'claimed') AS claimed_work_items,
    COUNT(*) FILTER (WHERE item.status = 'completed') AS completed_work_items,
    COUNT(*) FILTER (WHERE item.status = 'failed_terminal') AS failed_terminal_work_items,
    COUNT(*) FILTER (WHERE item.status = 'completed'` + factlessCompletedProbeSQL + `) AS factless_completed_items
FROM workflow_work_items AS item
WHERE item.run_id = $1
GROUP BY item.collector_kind
ORDER BY item.collector_kind ASC
`

const listWorkflowCollectorPhaseCountsQuery = `
SELECT
    item.collector_kind,
    phase.keyspace,
    phase.phase,
    COUNT(DISTINCT item.work_item_id) AS published_work_items
FROM workflow_work_items AS item
JOIN graph_projection_phase_state AS phase
  ON phase.scope_id = item.scope_id
 AND phase.acceptance_unit_id = item.acceptance_unit_id
 AND phase.source_run_id = item.source_run_id
 AND phase.generation_id = item.generation_id
WHERE item.run_id = $1
GROUP BY item.collector_kind, phase.keyspace, phase.phase
ORDER BY item.collector_kind ASC, phase.keyspace ASC, phase.phase ASC
`

// workflowReducerDeadLetterPhaseBridgeSQL lists the reducer domains that
// terminally dead-letter into a bounded, single-owner graph projection phase,
// so a fact_work_items dead-letter can be attributed to the exact required
// phase it will never publish (#4459). Keep this list in lockstep with the
// DeadLetterDomain values set in collector_contract.go: both sides name the
// same reducer domain as the sole writer of that phase. Only add a domain
// here when it owns publishing exactly one (keyspace, phase) pair, so a
// dead-letter can never be mis-attributed to a phase another domain might
// still legitimately publish.
const workflowReducerDeadLetterPhaseBridgeSQL = `
    VALUES
        ('deployment_mapping', 'service_uid', 'deployment_mapping'),
        ('workload_materialization', 'service_uid', 'workload_materialization')
`

// listWorkflowCollectorTerminalDeadLetterCountsQuery counts, per collector
// kind and bridged phase, how many same-scope-generation fact_work_items rows
// have permanently dead-lettered (status = 'dead_letter', never a retrying or
// otherwise non-terminal status) for the reducer domain that owns that
// phase's publication. This is deliberately scoped to the domains in
// workflowReducerDeadLetterPhaseBridgeSQL: a dead-letter on any other domain
// is not attributed to a required phase and leaves that phase's completeness
// at its normal "still pending" status, never a false block (#4459).
const listWorkflowCollectorTerminalDeadLetterCountsQuery = `
WITH reducer_dead_letter_phase_bridge(domain, keyspace, phase) AS (
` + workflowReducerDeadLetterPhaseBridgeSQL + `
)
SELECT
    item.collector_kind,
    bridge.keyspace,
    bridge.phase,
    COUNT(DISTINCT fact.work_item_id) AS dead_lettered_work_items
FROM workflow_work_items AS item
JOIN fact_work_items AS fact
  ON fact.scope_id = item.scope_id
 AND fact.generation_id = item.generation_id
 AND fact.stage = 'reducer'
 AND fact.status = 'dead_letter'
JOIN reducer_dead_letter_phase_bridge AS bridge
  ON bridge.domain = fact.domain
WHERE item.run_id = $1
GROUP BY item.collector_kind, bridge.keyspace, bridge.phase
ORDER BY item.collector_kind ASC, bridge.keyspace ASC, bridge.phase ASC
`

const updateWorkflowRunStatusQuery = `
UPDATE workflow_runs
SET status = $2,
    updated_at = $3::timestamptz,
    finished_at = CASE
        WHEN $4 THEN $3::timestamptz
        ELSE NULL::timestamptz
    END
WHERE run_id = $1
`

// ReconcileWorkflowRuns derives run status and completeness rows from durable
// workflow work-item progress and reducer-owned phase truth.
//
// A run whose trigger kind falls outside the closed workflow.TriggerKind set
// is skipped, never aborted on: the skip is counted on the bounded
// eshu_dp_workflow_run_unknown_trigger_skips_total counter and WARN-logged,
// the row is left open for a later repair, and the pass keeps reconciling
// healthy runs (#10369). Any other per-run error still aborts the pass with
// zero reconciled, as before.
func (s *WorkflowControlStore) ReconcileWorkflowRuns(ctx context.Context, observedAt time.Time) (int, error) {
	if s.database == nil {
		return 0, fmt.Errorf("workflow control store database is required")
	}
	rows, err := s.database.QueryContext(ctx, listWorkflowRunsForReconciliationQuery)
	if err != nil {
		return 0, fmt.Errorf("list workflow runs for reconciliation: %w", err)
	}
	defer func() { _ = rows.Close() }()

	runs := make([]workflow.Run, 0)
	for rows.Next() {
		run, err := scanWorkflowRun(rows)
		if err != nil {
			return 0, fmt.Errorf("list workflow runs for reconciliation: %w", err)
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("list workflow runs for reconciliation: %w", err)
	}
	if err := rows.Close(); err != nil {
		return 0, fmt.Errorf("list workflow runs for reconciliation: %w", err)
	}

	reconciled := 0
	for _, run := range runs {
		if err := run.TriggerKind.Validate(); err != nil {
			// #10369: one poison row with an unknown trigger kind must
			// not wedge the whole pass (or crash-loop the coordinator
			// at startup). Skip it with an operator-visible signal
			// and keep reconciling the healthy runs behind it. The
			// row stays open, so a repaired row reconciles normally
			// on a later pass with no backfill needed.
			s.recordUnknownTriggerRun(ctx, run)
			continue
		}
		if err := s.reconcileWorkflowRun(ctx, run, observedAt.UTC()); err != nil {
			return 0, err
		}
		reconciled++
	}
	return reconciled, nil
}

func (s *WorkflowControlStore) reconcileWorkflowRun(ctx context.Context, run workflow.Run, observedAt time.Time) error {
	for attempt := 1; attempt <= workflowRunReconciliationMaxAttempts; attempt++ {
		err := s.reconcileWorkflowRunOnce(ctx, run, observedAt)
		if err == nil {
			return nil
		}
		if !isRetryableWorkflowReconciliationError(err) || attempt == workflowRunReconciliationMaxAttempts {
			return err
		}
	}
	return nil
}

func (s *WorkflowControlStore) reconcileWorkflowRunOnce(ctx context.Context, run workflow.Run, observedAt time.Time) error {
	queryTarget := s.database
	execTarget := s.database
	commit := func() error { return nil }
	rollback := func() error { return nil }
	if s.beginner != nil {
		tx, err := s.beginner.Begin(ctx)
		if err != nil {
			return fmt.Errorf("reconcile workflow run %s: begin transaction: %w", run.RunID, err)
		}
		queryTarget = tx
		execTarget = tx
		commit = tx.Commit
		rollback = tx.Rollback
	}
	defer func() { _ = rollback() }()

	progress, err := s.listWorkflowCollectorProgress(ctx, queryTarget, run.RunID)
	if err != nil {
		return fmt.Errorf("reconcile workflow run %s: %w", run.RunID, err)
	}
	phaseCounts, err := s.listWorkflowCollectorPhaseCounts(ctx, queryTarget, run.RunID)
	if err != nil {
		return fmt.Errorf("reconcile workflow run %s: %w", run.RunID, err)
	}
	deadLetterCounts, err := s.listWorkflowCollectorTerminalDeadLetterCounts(ctx, queryTarget, run.RunID)
	if err != nil {
		return fmt.Errorf("reconcile workflow run %s: %w", run.RunID, err)
	}
	for i := range progress {
		progress[i].PublishedPhaseCounts = phaseCounts[string(progress[i].CollectorKind)]
		progress[i].TerminalDeadLetterCounts = deadLetterCounts[string(progress[i].CollectorKind)]
	}

	nextRun, completeness, err := workflow.ReconcileRunProgress(workflow.RunProgressSnapshot{
		Run:        run,
		Collectors: progress,
	}, observedAt)
	if err != nil {
		return fmt.Errorf("reconcile workflow run %s: %w", run.RunID, err)
	}
	if _, err := execTarget.ExecContext(
		ctx,
		updateWorkflowRunStatusQuery,
		nextRun.RunID,
		string(nextRun.Status),
		nextRun.UpdatedAt.UTC(),
		!nextRun.FinishedAt.IsZero(),
	); err != nil {
		return fmt.Errorf("reconcile workflow run %s: update run status: %w", run.RunID, err)
	}
	if err := s.upsertCompletenessStatesWithExecutor(ctx, execTarget, completeness); err != nil {
		return fmt.Errorf("reconcile workflow run %s: upsert completeness: %w", run.RunID, err)
	}
	if err := commit(); err != nil {
		return fmt.Errorf("reconcile workflow run %s: commit transaction: %w", run.RunID, err)
	}
	rollback = func() error { return nil }
	// Emit only after a successful commit: reconcileWorkflowRun retries this
	// function up to workflowRunReconciliationMaxAttempts times on a
	// deadlock/serialization conflict, and a retried attempt must not double
	// count (or count at all, if it never committed) the terminal-dead-letter
	// block signal.
	s.recordTerminalDeadLetterBlocks(ctx, nextRun, progress, completeness)
	return nil
}

func isRetryableWorkflowReconciliationError(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	switch pgErr.Code {
	case "40001", "40P01":
		return true
	default:
		return false
	}
}

func (s *WorkflowControlStore) listWorkflowCollectorProgress(ctx context.Context, queryer db.Queryer, runID string) ([]workflow.CollectorRunProgress, error) {
	rows, err := queryer.QueryContext(ctx, listWorkflowCollectorProgressQuery, runID)
	if err != nil {
		return nil, fmt.Errorf("list workflow collector progress: %w", err)
	}
	defer func() { _ = rows.Close() }()

	progress := make([]workflow.CollectorRunProgress, 0)
	for rows.Next() {
		var collectorKind string
		var row workflow.CollectorRunProgress
		if err := rows.Scan(
			&collectorKind,
			&row.TotalWorkItems,
			&row.PendingWorkItems,
			&row.ClaimedWorkItems,
			&row.CompletedWorkItems,
			&row.FailedTerminalItems,
			&row.FactlessCompletedItems,
		); err != nil {
			return nil, fmt.Errorf("list workflow collector progress: %w", err)
		}
		row.CollectorKind = scope.CollectorKind(strings.TrimSpace(collectorKind))
		row.PublishedPhaseCounts = make(map[workflow.PhasePublicationKey]int)
		progress = append(progress, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list workflow collector progress: %w", err)
	}
	return progress, nil
}

func (s *WorkflowControlStore) listWorkflowCollectorPhaseCounts(
	ctx context.Context,
	queryer db.Queryer,
	runID string,
) (map[string]map[workflow.PhasePublicationKey]int, error) {
	rows, err := queryer.QueryContext(ctx, listWorkflowCollectorPhaseCountsQuery, runID)
	if err != nil {
		return nil, fmt.Errorf("list workflow collector phase counts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	phaseCounts := make(map[string]map[workflow.PhasePublicationKey]int)
	for rows.Next() {
		var collectorKind string
		var keyspace string
		var phaseName string
		var publishedCount int
		if err := rows.Scan(&collectorKind, &keyspace, &phaseName, &publishedCount); err != nil {
			return nil, fmt.Errorf("list workflow collector phase counts: %w", err)
		}
		collectorKind = strings.TrimSpace(collectorKind)
		if _, ok := phaseCounts[collectorKind]; !ok {
			phaseCounts[collectorKind] = make(map[workflow.PhasePublicationKey]int)
		}
		phaseCounts[collectorKind][workflow.PhasePublicationKey{
			Keyspace:  phasecontract.Keyspace(strings.TrimSpace(keyspace)),
			PhaseName: phasecontract.Phase(strings.TrimSpace(phaseName)),
		}] = publishedCount
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list workflow collector phase counts: %w", err)
	}
	return phaseCounts, nil
}

// listWorkflowCollectorTerminalDeadLetterCounts loads, per collector kind,
// the terminal reducer dead-letter count for each bridged
// (keyspace, phase) pair the run's work items map to (#4459). The returned
// map only ever contains bridged phases with a confirmed dead_letter row —
// an absent entry means zero, which callers must treat as "no terminal
// dead-letter observed," never as a block.
func (s *WorkflowControlStore) listWorkflowCollectorTerminalDeadLetterCounts(
	ctx context.Context,
	queryer db.Queryer,
	runID string,
) (map[string]map[workflow.PhasePublicationKey]int, error) {
	rows, err := queryer.QueryContext(ctx, listWorkflowCollectorTerminalDeadLetterCountsQuery, runID)
	if err != nil {
		return nil, fmt.Errorf("list workflow collector terminal dead letter counts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	deadLetterCounts := make(map[string]map[workflow.PhasePublicationKey]int)
	for rows.Next() {
		var collectorKind string
		var keyspace string
		var phaseName string
		var deadLetteredCount int
		if err := rows.Scan(&collectorKind, &keyspace, &phaseName, &deadLetteredCount); err != nil {
			return nil, fmt.Errorf("list workflow collector terminal dead letter counts: %w", err)
		}
		collectorKind = strings.TrimSpace(collectorKind)
		if _, ok := deadLetterCounts[collectorKind]; !ok {
			deadLetterCounts[collectorKind] = make(map[workflow.PhasePublicationKey]int)
		}
		deadLetterCounts[collectorKind][workflow.PhasePublicationKey{
			Keyspace:  phasecontract.Keyspace(strings.TrimSpace(keyspace)),
			PhaseName: phasecontract.Phase(strings.TrimSpace(phaseName)),
		}] = deadLetteredCount
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list workflow collector terminal dead letter counts: %w", err)
	}
	return deadLetterCounts, nil
}

func scanWorkflowRun(rows db.Rows) (workflow.Run, error) {
	var run workflow.Run
	var triggerKind string
	var status string
	var requestedCollector sql.NullString
	var finishedAt sql.NullTime
	if err := rows.Scan(
		&run.RunID,
		&triggerKind,
		&status,
		&run.RequestedScopeSet,
		&requestedCollector,
		&run.CreatedAt,
		&run.UpdatedAt,
		&finishedAt,
	); err != nil {
		return workflow.Run{}, err
	}
	run.TriggerKind = workflow.TriggerKind(strings.TrimSpace(triggerKind))
	run.Status = workflow.RunStatus(strings.TrimSpace(status))
	if requestedCollector.Valid {
		run.RequestedCollector = strings.TrimSpace(requestedCollector.String)
	}
	if finishedAt.Valid {
		run.FinishedAt = finishedAt.Time.UTC()
	}
	return run, nil
}

// Folded from run_reconciliation_factless.go (Wave 1A file-count consolidation).
// Factless-convergence probe for #9257: a completed work item whose generation
// committed nothing for the reducer to project has no fact_records rows for
// the item's (scope, generation) and no fact_work_items rows for the
// generation. A completed claim whose result carries no facts (for example an
// unchanged-state merge) skips ingestion entirely, so neither table ever sees
// the generation; counting those items as vacuously published keeps the run
// from wedging in reducer_converging (#9257). Both NOT EXISTS probes hit
// (scope_id, generation_id) index prefixes
// (fact_records_scope_generation_idx, fact_work_items_scope_generation_idx),
// so one reconcile pass costs one cheap probe per completed item instead of a
// table scan. Split out to keep workflow_run_reconciliation.go under the
// 500-line cap.
//
// The probe is a fragment of listWorkflowCollectorProgressQuery, not its own
// statement: the reconciler reads under READ COMMITTED, where every statement
// sees a new snapshot, and a separate probe counted factless completions that
// landed after the progress statement ran. That broke the
// factless <= completed invariant ReconcileRunProgress validates and failed
// the reconcile tick under concurrent completion (#10091). Inside the
// progress statement's FILTER both counts share one snapshot, so the subset
// relation holds by construction.

// factlessCompletedProbeSQL is appended to the completed-status FILTER of
// listWorkflowCollectorProgressQuery; the alias `item` must name
// workflow_work_items there.
const factlessCompletedProbeSQL = `
      AND NOT EXISTS (
        SELECT 1
        FROM fact_records AS fact
        WHERE fact.scope_id = item.scope_id
          AND fact.generation_id = item.generation_id
      )
      AND NOT EXISTS (
        SELECT 1
        FROM fact_work_items AS work
        WHERE work.scope_id = item.scope_id
          AND work.generation_id = item.generation_id
      )`
