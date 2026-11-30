// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"errors"
	"fmt"
	"time"

	worker "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

const (
	defaultRepoDependencyProjectionLeaseTTL     = 5 * time.Minute
	defaultRepoDependencyProjectionCycleTimeout = 45 * time.Second
	defaultRepoDependencyGraphQuiescenceBudget  = 2 * time.Minute
	repoDependencyProjectionLeaseSafetyMargin   = 30 * time.Second
)

// CanonicalCodeQuiescenceChecker reports whether any active code generation
// still lacks its canonical-nodes phase.
type CanonicalCodeQuiescenceChecker interface {
	HasUncommittedCanonicalCodeScopes(ctx context.Context) (bool, error)
}

// DeployableUnitCorrelationCanonicalNodesNotReadyFailureClass classifies a
// deferral while a code repository can still be detached and re-projected.
const DeployableUnitCorrelationCanonicalNodesNotReadyFailureClass = "deployable_unit_correlation_canonical_nodes_not_ready"

// deployableUnitCorrelationCanonicalNodesNotReadyError holds an edge-producing
// intent until repository projection has committed for every active code repo.
type deployableUnitCorrelationCanonicalNodesNotReadyError struct {
	scopeID      string
	generationID string
}

func (e deployableUnitCorrelationCanonicalNodesNotReadyError) Error() string {
	return fmt.Sprintf(
		"canonical repository projection is not quiescent for scope %s generation %s; deferring deployable unit correlation before graph writes",
		e.scopeID,
		e.generationID,
	)
}

func (deployableUnitCorrelationCanonicalNodesNotReadyError) Retryable() bool { return true }

func (deployableUnitCorrelationCanonicalNodesNotReadyError) FailureClass() string {
	return DeployableUnitCorrelationCanonicalNodesNotReadyFailureClass
}

// deployableUnitCanonicalReposReady holds edge-producing work until no active
// code repository can run canonical Repository cleanup after the edge write.
func deployableUnitCanonicalReposReady(
	ctx context.Context,
	checker CanonicalCodeQuiescenceChecker,
	intent reducercontract.Intent,
	hasCandidates bool,
) error {
	if checker == nil || !hasCandidates {
		return nil
	}
	uncommitted, err := checker.HasUncommittedCanonicalCodeScopes(ctx)
	if err != nil {
		return fmt.Errorf("check canonical repository quiescence: %w", err)
	}
	if !uncommitted {
		return nil
	}
	return deployableUnitCorrelationCanonicalNodesNotReadyError{
		scopeID:      intent.ScopeID,
		generationID: intent.GenerationID,
	}
}

// RepoDependencyProjectionRunnerConfig configures the controlled repo-dependency lane.
type RepoDependencyProjectionRunnerConfig struct {
	LeaseOwner            string
	PollInterval          time.Duration
	DeadLetterCooldown    time.Duration
	LeaseTTL              time.Duration
	CycleTimeout          time.Duration
	GraphQuiescenceBudget time.Duration
	BatchLimit            int
	Workers               int
	PartitionID           int
	PartitionCount        int
}

func (c RepoDependencyProjectionRunnerConfig) pollInterval() time.Duration {
	if c.PollInterval <= 0 {
		return worker.DefaultPollInterval
	}
	return c.PollInterval
}

func (c RepoDependencyProjectionRunnerConfig) deadLetterCooldown() time.Duration {
	if c.DeadLetterCooldown > 0 {
		return c.DeadLetterCooldown
	}
	cooldown := c.pollInterval() * 10
	if cooldown > 30*time.Second {
		cooldown = 30 * time.Second
	}
	return cooldown
}

func (c RepoDependencyProjectionRunnerConfig) leaseTTL() time.Duration {
	if c.LeaseTTL <= 0 {
		return defaultRepoDependencyProjectionLeaseTTL
	}
	return c.LeaseTTL
}

func (c RepoDependencyProjectionRunnerConfig) cycleTimeout() time.Duration {
	if c.CycleTimeout <= 0 {
		return defaultRepoDependencyProjectionCycleTimeout
	}
	return c.CycleTimeout
}

func (c RepoDependencyProjectionRunnerConfig) graphQuiescenceBudget() time.Duration {
	if c.GraphQuiescenceBudget <= 0 {
		return defaultRepoDependencyGraphQuiescenceBudget
	}
	return c.GraphQuiescenceBudget
}

func (c RepoDependencyProjectionRunnerConfig) requiredLeaseSafetyBudget() time.Duration {
	return c.cycleTimeout() + c.graphQuiescenceBudget() + repoDependencyProjectionLeaseSafetyMargin
}

func (c RepoDependencyProjectionRunnerConfig) batchLimit() int {
	if c.BatchLimit <= 0 {
		return worker.DefaultBatchLimit
	}
	return c.BatchLimit
}

func (c RepoDependencyProjectionRunnerConfig) leaseOwner() string {
	if c.LeaseOwner == "" {
		return defaultRepoDependencyLeaseOwner
	}
	return c.LeaseOwner
}

func (c RepoDependencyProjectionRunnerConfig) workerCount() int {
	switch c.Workers {
	case 2, 4:
		return c.Workers
	default:
		return 1
	}
}

func (c RepoDependencyProjectionRunnerConfig) partitionID() int {
	if c.PartitionID < 0 {
		return 0
	}
	return c.PartitionID
}

func (c RepoDependencyProjectionRunnerConfig) partitionCount() int {
	if c.PartitionCount <= 0 {
		return 1
	}
	return c.PartitionCount
}

// WorkloadMaterializationReplayOutcome is the closed result of one workload
// materialization replay request.
type WorkloadMaterializationReplayOutcome string

const (
	// WorkloadMaterializationReplayScheduled means replayable work is pending,
	// claimed, running, retrying, or was just enqueued or reopened.
	WorkloadMaterializationReplayScheduled WorkloadMaterializationReplayOutcome = "scheduled"
	// WorkloadMaterializationReplaySuperseded means the stable work item is
	// terminally superseded and the queue never revives it. The repo-dependency
	// runner reaches this outcome only after its freshness check read the
	// generation as current, so an owed materialization cannot run: it
	// re-checks freshness, skips only if the generation has since retired, and
	// otherwise fails the cycle closed and counts the anomaly.
	WorkloadMaterializationReplaySuperseded WorkloadMaterializationReplayOutcome = "superseded"
	// WorkloadMaterializationReplayDeadLettered means the stable work item is
	// in status = 'dead_letter' (#11874). On the active generation the
	// repo-dependency runner defers only the affected acceptance unit without
	// quarantining the partition lease, so healthy repositories keep projecting.
	WorkloadMaterializationReplayDeadLettered WorkloadMaterializationReplayOutcome = "dead_lettered"
	// WorkloadMaterializationReplayNotScheduled means the replay could not be
	// scheduled for any other reason, such as a failed or missing stable item,
	// or a replayer without outcome reporting. The runner fails closed and
	// quarantines the partition lease.
	WorkloadMaterializationReplayNotScheduled WorkloadMaterializationReplayOutcome = "not_scheduled"
)

// WorkloadMaterializationOutcomeReplayer is the optional replayer extension
// that distinguishes superseded and dead-lettered stable work items from other
// unscheduled outcomes. A replayer without it reports only a boolean.
type WorkloadMaterializationOutcomeReplayer interface {
	ReplayWorkloadMaterializationOutcome(
		ctx context.Context,
		scopeID string,
		generationID string,
		entityKey string,
	) (WorkloadMaterializationReplayOutcome, error)
}

// WorkloadMaterializationDeadLetterChecker is the optional read-only replayer
// extension that reports whether a stable workload-materialization work item
// is already in status = 'dead_letter' without scheduling or mutating the row
// (#11874).
type WorkloadMaterializationDeadLetterChecker interface {
	IsWorkloadMaterializationDeadLettered(
		ctx context.Context,
		scopeID string,
		generationID string,
		entityKey string,
	) (bool, error)
}

// repoDependencyGenerationFreshness answers, for one acceptance-unit cycle,
// whether a scope generation is still the scope's active generation (#7670).
// The acceptance row the runner reads is written once and not rewritten when
// recover-generations retires the generation, so an accepted generation can
// name a retired one and its workload replay is then nothing to replay.
//
// It wraps [GenerationFreshnessCheck], the runtime's own guard: an unknown
// scope, or a scope with no active generation whose generation row still
// exists and is not terminal, reads as current (a missing row is retired,
// #7427), and a newer pending generation reports
// [reducercontract.GenerationNotYetActiveError], which is not retired because
// the replay is still owed once it activates. Any other lookup error is
// returned and fails the cycle closed. Answers are cached per scope generation
// for this cycle only: the value is built per cycle, so a scope that activates
// a new generation between cycles is re-checked.
type repoDependencyGenerationFreshness struct {
	check GenerationFreshnessCheck
	cache map[string]bool
	// skipped records the replay requests already counted as skipped this
	// cycle, so a RUNS_ON row's fenced and plain request for the same scope,
	// generation and entity count once.
	skipped map[string]bool
}

func (r *RepoDependencyProjectionRunner) newGenerationFreshness() *repoDependencyGenerationFreshness {
	return &repoDependencyGenerationFreshness{
		check:   r.GenerationFreshness,
		cache:   make(map[string]bool),
		skipped: make(map[string]bool),
	}
}

// firstSkip reports whether the request has not yet been counted as skipped
// this cycle, and marks it counted.
func (f *repoDependencyGenerationFreshness) firstSkip(request workloadMaterializationReplayRequest) bool {
	if f == nil {
		return true
	}
	key := request.scopeID + "\x00" + request.generationID + "\x00" + request.entityKey
	if f.skipped[key] {
		return false
	}
	f.skipped[key] = true
	return true
}

// retired reports whether the generation is no longer active, using the cycle
// cache. A nil check never reports retired, so every request stays on the
// replayer and fails closed when it cannot be scheduled.
func (f *repoDependencyGenerationFreshness) retired(
	ctx context.Context,
	scopeID, generationID string,
) (bool, error) {
	if f == nil || f.check == nil {
		return false, nil
	}
	key := scopeID + "\x00" + generationID
	if retired, ok := f.cache[key]; ok {
		return retired, nil
	}
	return f.retiredNow(ctx, scopeID, generationID)
}

// retiredNow runs the check without reading the cache and refreshes the cache
// with the answer. It re-checks a generation whose replay just reported a
// superseded or dead-lettered stable item, so a supersede that landed after
// the first check is not reported as an active-generation anomaly.
func (f *repoDependencyGenerationFreshness) retiredNow(
	ctx context.Context,
	scopeID, generationID string,
) (bool, error) {
	if f == nil || f.check == nil {
		return false, nil
	}
	key := scopeID + "\x00" + generationID
	current, err := f.check(ctx, scopeID, generationID)
	if err != nil {
		if errors.Is(err, reducercontract.ErrGenerationNotYetActive) {
			f.cache[key] = false
			return false, nil
		}
		return false, fmt.Errorf(
			"check generation freshness for scope %q generation %q for workload materialization replay: %w",
			scopeID, generationID, err,
		)
	}
	f.cache[key] = !current
	return !current, nil
}
