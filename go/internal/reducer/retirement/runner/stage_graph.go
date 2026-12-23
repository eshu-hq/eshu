// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/clock"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	pgretirement "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// DefaultMaxGraphStatementTimeout bounds one graph statement (or one
// bounded graph call) in the graph_retract and census stages. It is a
// ceiling, never an extension: context.WithTimeout keeps the earlier of
// this bound and the live lease deadline the runner's
// leaseDeadlineContext maintains, so no statement can outlive
// claim_until into a takeover. Slice S4's takeover safety window reuses
// this exact constant so the two bounds cannot drift apart.
const DefaultMaxGraphStatementTimeout = 30 * time.Second

// GraphStatement is one Cypher statement the wiring layer builds for a
// graph step or census arm. The runner stays a leaf (storage/cypher
// cannot be imported here without a cycle through internal/reducer), so
// the statement travels as plain data and the wiring adapter converts
// to and from the storage layer's Statement type.
type GraphStatement struct {
	Name       string
	Cypher     string
	Parameters map[string]any
	// Operation, Drain, and DrainVar mirror the storage layer's
	// Statement execution metadata (canonical-retract classification and
	// the unbounded-delete drain loop); the adapter must carry them
	// through unchanged or the executor would run a different shape
	// than the builder produced.
	Operation string
	Drain     bool
	DrainVar  string
}

// GraphStepInputs carries the tombstone capture a statement builder or
// census builder keys on.
type GraphStepInputs struct {
	RepoID       string
	RetirementID string
	RepoRoot     string
	NestedRoots  []string
	ScopeIDs     []string
}

// GraphPort is the seam the graph stages reach the graph through. The
// cmd/reducer adapter implements it over the EdgeWriter, the dedicated
// writers, the storage/cypher statement builders, and the graph reader,
// wrapping every error it returns so transient graph failures classify
// through reducercontract.IsRetryable. Every method runs under the
// caller's per-statement lease-capped context.
type GraphPort interface {
	// RetractDomain retracts one shared-projection edge domain for the
	// retired repository (scope-keyed domains key on scopeIDs).
	RetractDomain(ctx context.Context, domain, repoID string, scopeIDs []string) error
	// RetractDedicated retracts one dedicated-writer step (Step* name).
	RetractDedicated(ctx context.Context, step, repoID string, scopeIDs []string) error
	// StatementsFor builds the Cypher statements of one statements or
	// parameter step (Step* name).
	StatementsFor(step string, in GraphStepInputs) ([]GraphStatement, error)
	// Execute runs one built statement.
	Execute(ctx context.Context, stmt GraphStatement) error
	// RootReads answers the G5p root questions in one bounded call: the
	// other live repositories sharing root (or an ancestor), and the
	// repository roots nested under it.
	RootReads(ctx context.Context, repoID, root string) (sharedRepos, nestedRoots []string, err error)
	// CensusArms builds the anchored 2z residue-census arms.
	CensusArms(in GraphStepInputs, includeParameters bool) ([]GraphStatement, error)
	// QueryCount runs one census arm and returns its count.
	QueryCount(ctx context.Context, stmt GraphStatement) (int64, error)
}

// GraphStore is the narrow claim-store seam the graph stages need: the
// durable cursor advance and the phase advance, both lease-guarded.
type GraphStore interface {
	AdvanceGraphCursor(ctx context.Context, retirementID, leaseOwner string, leaseEpoch int64, expectedPhase string, nextCursor int, countKey string, countDelta int64) error
	AdvancePhase(ctx context.Context, retirementID, leaseOwner string, leaseEpoch int64, expectedPhase, nextPhase string) error
}

// statementTimeout resolves a stage's per-statement bound.
func statementTimeout(configured time.Duration) time.Duration {
	if configured <= 0 {
		return DefaultMaxGraphStatementTimeout
	}
	return configured
}

// graphUnavailable classifies err for the park decision: a lapsed or
// canceled lease context (ctx.Err() != nil) never parks
// graph_unavailable — even when the Bolt driver wrapped the context
// error in a retryable connectivity error — so the raw error path lets
// takeover own the row. Otherwise the wiring layer's retryable errors
// and per-statement timeouts park graph_unavailable at the exact cursor.
func graphUnavailable(ctx context.Context, classify func(error) bool, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	if classify != nil && classify(err) {
		return true
	}
	if classify == nil && reducercontract.IsRetryable(err) {
		return true
	}
	return errors.Is(err, context.DeadlineExceeded)
}

func graphPark(clk stageClock, backoff time.Duration, step string, err error) *ParkError {
	return &ParkError{
		Reason:        BlockedGraphUnavailable,
		NextAttemptAt: clk.now().Add(stageBackoff(backoff)),
		Detail:        fmt.Sprintf("graph step %s: %v", step, err),
	}
}

// GraphRetractStage is step 2c (#10822 S3): it executes the
// deterministic GraphRetractSteps plan against the graph under the
// runner lease, persisting graph_step_cursor after every completed
// step so a crash, restart, or takeover resumes at the next unfinished
// step. A transient graph failure parks the tombstone graph_unavailable
// at the exact cursor; a cursor outside the current plan fails closed
// (the plan hash CAS normally catches a changed plan first).
type GraphRetractStage struct {
	Store              GraphStore
	Port               GraphPort
	StatementTimeout   time.Duration
	Backoff            time.Duration
	IsGraphUnavailable func(error) bool
	Clock              clock.Clock
	Instruments        *telemetry.Instruments
	Logger             *slog.Logger
}

// Run executes the unfinished suffix of the plan at phase
// graph_retract and advances the row to census after G6. A row at any
// other phase is a no-op.
func (s *GraphRetractStage) Run(ctx context.Context, rec *pgretirement.ClaimedRetirement) error {
	if rec.Phase != "graph_retract" {
		return nil
	}
	if s.Store == nil || s.Port == nil {
		recordStage(ctx, s.Instruments, StageGraphRetract, stageOutcomeError)
		return fmt.Errorf("retirement graph retract %s: stage is not wired (store and graph port are required)", rec.RetirementID)
	}
	if len(rec.GraphScopeIDs) == 0 {
		recordStage(ctx, s.Instruments, StageGraphRetract, stageOutcomeFailed)
		return missingGraphCapture(rec)
	}
	steps := GraphRetractSteps()
	if rec.GraphStepCursor < 0 || rec.GraphStepCursor > len(steps) {
		recordStage(ctx, s.Instruments, StageGraphRetract, stageOutcomeFailed)
		return cursorOutsidePlan(rec, len(steps))
	}
	for i, step := range steps {
		idx := i + 1
		if idx <= rec.GraphStepCursor {
			continue
		}
		countKey, countDelta, err := s.runStep(ctx, rec, step)
		if err != nil {
			var failErr *FailError
			if errors.As(err, &failErr) {
				recordStage(ctx, s.Instruments, StageGraphRetract, stageOutcomeFailed)
				return err
			}
			if graphUnavailable(ctx, s.IsGraphUnavailable, err) {
				recordStage(ctx, s.Instruments, StageGraphRetract, stageOutcomeParked)
				s.logPark(ctx, rec, step.Name, err)
				return graphPark(stageClock{clock: s.Clock}, s.Backoff, step.Name, err)
			}
			recordStage(ctx, s.Instruments, StageGraphRetract, stageOutcomeError)
			return err
		}
		if err := s.Store.AdvanceGraphCursor(ctx, rec.RetirementID, rec.LeaseOwner, rec.LeaseEpoch,
			"graph_retract", idx, countKey, countDelta); err != nil {
			recordStage(ctx, s.Instruments, StageGraphRetract, stageOutcomeError)
			return fmt.Errorf("retirement graph cursor %s after step %s: %w", rec.RetirementID, step.Name, err)
		}
		rec.GraphStepCursor = idx
		if countKey != "" && countDelta != 0 {
			if rec.RowsDeleted == nil {
				rec.RowsDeleted = map[string]int64{}
			}
			rec.RowsDeleted[countKey] += countDelta
		}
	}
	if err := s.Store.AdvancePhase(ctx, rec.RetirementID, rec.LeaseOwner, rec.LeaseEpoch, "graph_retract", "census"); err != nil {
		recordStage(ctx, s.Instruments, StageGraphRetract, stageOutcomeError)
		return fmt.Errorf("retirement graph retract advance %s: %w", rec.RetirementID, err)
	}
	rec.Phase = "census"
	recordStage(ctx, s.Instruments, StageGraphRetract, stageOutcomeAdvanced)
	if s.Logger != nil {
		s.Logger.InfoContext(ctx, "repository retirement graph retracted; advanced to census",
			slog.String("retirement_id", rec.RetirementID), slog.String("repo_id", rec.RepoID),
			slog.Int("graph_steps", len(steps)),
			telemetry.PhaseAttr(telemetry.PhaseReduction))
	}
	return nil
}

// runStep executes one plan step and reports the count key/delta the
// cursor advance should record ("" for a plain advance).
func (s *GraphRetractStage) runStep(ctx context.Context, rec *pgretirement.ClaimedRetirement, step GraphStep) (string, int64, error) {
	switch step.Kind {
	case GraphStepDomain:
		err := s.withTimeout(ctx, func(c context.Context) error {
			return s.Port.RetractDomain(c, step.Domain, rec.RepoID, rec.GraphScopeIDs)
		})
		if err != nil {
			return "", 0, fmt.Errorf("retirement graph step %s for %s: %w", step.Name, rec.RetirementID, err)
		}
		return "", 0, nil
	case GraphStepDedicated:
		err := s.withTimeout(ctx, func(c context.Context) error {
			return s.Port.RetractDedicated(c, step.Name, rec.RepoID, rec.GraphScopeIDs)
		})
		if err != nil {
			return "", 0, fmt.Errorf("retirement graph step %s for %s: %w", step.Name, rec.RetirementID, err)
		}
		return "", 0, nil
	case GraphStepParameter:
		return s.runParameterStep(ctx, rec, step)
	default: // GraphStepStatements
		return s.runStatementStep(ctx, rec, step, nil)
	}
}

// runParameterStep is G5p. An empty captured root (no canonical nodes
// were ever projected under one) or a root another live repository
// shares skips the retract and records the skip durably, so the census
// excludes the parameter arm for the same reason after any resume.
func (s *GraphRetractStage) runParameterStep(ctx context.Context, rec *pgretirement.ClaimedRetirement, step GraphStep) (string, int64, error) {
	root := strings.TrimSpace(rec.GraphRepoRoot)
	if root == "" {
		s.logParameterSkip(ctx, rec, "empty_repo_root", nil)
		return pgretirement.ParameterRetractSkippedKey, 1, nil
	}
	if strings.TrimRight(root, "/") == "" {
		return "", 0, graphPlanBuildFailed(rec, step.Name, fmt.Errorf("filesystem-root repository root %q matches every path", root))
	}
	var shared, nested []string
	err := s.withTimeout(ctx, func(c context.Context) error {
		var err error
		shared, nested, err = s.Port.RootReads(c, rec.RepoID, root)
		return err
	})
	if err != nil {
		return "", 0, fmt.Errorf("retirement graph step %s root reads for %s: %w", step.Name, rec.RetirementID, err)
	}
	if len(shared) > 0 {
		s.logParameterSkip(ctx, rec, "shared_root", shared)
		return pgretirement.ParameterRetractSkippedKey, 1, nil
	}
	return s.runStatementStep(ctx, rec, step, nested)
}

func (s *GraphRetractStage) runStatementStep(ctx context.Context, rec *pgretirement.ClaimedRetirement, step GraphStep, nested []string) (string, int64, error) {
	stmts, err := s.Port.StatementsFor(step.Name, GraphStepInputs{
		RepoID: rec.RepoID, RetirementID: rec.RetirementID,
		RepoRoot: rec.GraphRepoRoot, NestedRoots: nested, ScopeIDs: rec.GraphScopeIDs,
	})
	if err != nil {
		return "", 0, graphPlanBuildFailed(rec, step.Name, err)
	}
	for _, stmt := range stmts {
		stmt := stmt
		if err := s.withTimeout(ctx, func(c context.Context) error {
			return s.Port.Execute(c, stmt)
		}); err != nil {
			return "", 0, fmt.Errorf("retirement graph step %s for %s: %w", step.Name, rec.RetirementID, err)
		}
	}
	return step.Name, int64(len(stmts)), nil
}

// withTimeout runs fn under the per-statement lease-capped deadline:
// context.WithTimeout keeps the earlier of the statement bound and the
// parent (lease) deadline.
func (s *GraphRetractStage) withTimeout(ctx context.Context, fn func(context.Context) error) error {
	c, cancel := context.WithTimeout(ctx, statementTimeout(s.StatementTimeout))
	defer cancel()
	return fn(c)
}

func (s *GraphRetractStage) logPark(ctx context.Context, rec *pgretirement.ClaimedRetirement, step string, err error) {
	if s.Logger == nil {
		return
	}
	s.Logger.InfoContext(ctx, "repository retirement graph unavailable; parking at the durable cursor",
		slog.String("retirement_id", rec.RetirementID), slog.String("repo_id", rec.RepoID),
		slog.String("step", step), slog.Int("graph_step_cursor", rec.GraphStepCursor),
		slog.String("error", err.Error()),
		telemetry.PhaseAttr(telemetry.PhaseReduction))
}

func (s *GraphRetractStage) logParameterSkip(ctx context.Context, rec *pgretirement.ClaimedRetirement, reason string, shared []string) {
	if s.Logger == nil {
		return
	}
	s.Logger.InfoContext(ctx, "repository retirement parameter retract skipped",
		slog.String("retirement_id", rec.RetirementID), slog.String("repo_id", rec.RepoID),
		slog.String("parameter_retract_skipped", reason), slog.Any("shared_repos", shared),
		telemetry.PhaseAttr(telemetry.PhaseReduction))
}

// cursorOutsidePlan fails a tombstone whose durable cursor the current
// plan cannot interpret: resuming would skip or repeat steps whose
// meaning shifted, so the row stops closed for an operator.
func cursorOutsidePlan(rec *pgretirement.ClaimedRetirement, planSteps int) *FailError {
	details, _ := json.Marshal(map[string]int{
		"graph_step_cursor": rec.GraphStepCursor,
		"plan_steps":        planSteps,
	})
	return &FailError{
		FailureClass: FailureClassCursorPlan, Details: details,
		Cause: fmt.Errorf("retirement %s graph_step_cursor %d is outside the current %d-step plan",
			rec.RetirementID, rec.GraphStepCursor, planSteps),
	}
}

// graphPlanBuildFailed fails the tombstone closed when a deterministic
// statement or census builder rejects the captured inputs (for example
// a filesystem-root "/" repository root): retrying the same row cannot
// succeed, so it stops for an operator instead of parking pending forever.
func graphPlanBuildFailed(rec *pgretirement.ClaimedRetirement, step string, err error) *FailError {
	details, _ := json.Marshal(map[string]string{
		"step":  step,
		"error": err.Error(),
	})
	return &FailError{
		FailureClass: FailureClassGraphPlanBuild, Details: details,
		Cause: fmt.Errorf("retirement graph step %s build for %s: %w", step, rec.RetirementID, err),
	}
}

var _ GraphStore = pgretirement.Store{}
