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

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	pgretirement "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// CensusStage is step 2z (#10822 S3): the anchored residue census over
// the graph the graph_retract stage just emptied. Every arm must read
// zero before the row may advance to purge; any residue fails closed
// with the per-arm counts so an operator sees exactly what survived. A
// transient graph failure parks graph_unavailable and the census
// re-runs whole on the next claim (it is read-only, so no cursor is
// needed inside it).
type CensusStage struct {
	Store              GraphStore
	Port               GraphPort
	StatementTimeout   time.Duration
	Backoff            time.Duration
	IsGraphUnavailable func(error) bool
	Clock              clock.Clock
	Instruments        *telemetry.Instruments
	Logger             *slog.Logger
}

// Run executes the census at phase census and advances a clean row to
// purge. A row at any other phase is a no-op.
func (s *CensusStage) Run(ctx context.Context, rec *pgretirement.ClaimedRetirement) error {
	if rec.Phase != "census" {
		return nil
	}
	if s.Store == nil || s.Port == nil {
		recordStage(ctx, s.Instruments, StageCensus, stageOutcomeError)
		return fmt.Errorf("retirement census %s: stage is not wired (store and graph port are required)", rec.RetirementID)
	}
	if len(rec.GraphScopeIDs) == 0 {
		recordStage(ctx, s.Instruments, StageCensus, stageOutcomeFailed)
		return missingGraphCapture(rec)
	}
	includeParameters, nested, err := s.parameterArm(ctx, rec)
	if err != nil {
		var failErr *FailError
		if errors.As(err, &failErr) {
			recordStage(ctx, s.Instruments, StageCensus, stageOutcomeFailed)
			return err
		}
		return s.classifyErr(ctx, rec, err)
	}
	arms, err := s.Port.CensusArms(GraphStepInputs{
		RepoID: rec.RepoID, RetirementID: rec.RetirementID,
		RepoRoot: rec.GraphRepoRoot, NestedRoots: nested, ScopeIDs: rec.GraphScopeIDs,
	}, includeParameters)
	if err != nil {
		recordStage(ctx, s.Instruments, StageCensus, stageOutcomeFailed)
		return graphPlanBuildFailed(rec, StepCensus, err)
	}
	residue := map[string]int64{}
	for _, arm := range arms {
		arm := arm
		var count int64
		err := s.withTimeout(ctx, func(c context.Context) error {
			var err error
			count, err = s.Port.QueryCount(c, arm)
			return err
		})
		if err != nil {
			return s.classifyErr(ctx, rec, fmt.Errorf("retirement census arm %s for %s: %w", arm.Name, rec.RetirementID, err))
		}
		if count < 0 {
			recordStage(ctx, s.Instruments, StageCensus, stageOutcomeError)
			return fmt.Errorf("retirement census arm %s for %s: negative count %d", arm.Name, rec.RetirementID, count)
		}
		if count > 0 {
			residue[arm.Name] = count
		}
	}
	if len(residue) > 0 {
		recordStage(ctx, s.Instruments, StageCensus, stageOutcomeFailed)
		return graphResidue(rec, residue)
	}
	if err := s.Store.AdvancePhase(ctx, rec.RetirementID, rec.LeaseOwner, rec.LeaseEpoch, "census", "purge"); err != nil {
		recordStage(ctx, s.Instruments, StageCensus, stageOutcomeError)
		return fmt.Errorf("retirement census advance %s: %w", rec.RetirementID, err)
	}
	rec.Phase = "purge"
	recordStage(ctx, s.Instruments, StageCensus, stageOutcomeAdvanced)
	if s.Logger != nil {
		s.Logger.InfoContext(ctx, "repository retirement residue census clean; advanced to purge",
			slog.String("retirement_id", rec.RetirementID), slog.String("repo_id", rec.RepoID),
			slog.Int("census_arms", len(arms)), slog.Bool("parameter_arm", includeParameters),
			telemetry.PhaseAttr(telemetry.PhaseReduction))
	}
	return nil
}

// parameterArm decides whether the census counts Parameters and returns
// the nested roots the arm must exclude. It mirrors the G5p decision:
// an empty captured root or a durably recorded G5p skip excludes the
// arm without a graph read; otherwise the shared-root read runs again
// (a repository could have been admitted under the root since G5p, and
// its Parameters must not fail this retirement's census).
func (s *CensusStage) parameterArm(ctx context.Context, rec *pgretirement.ClaimedRetirement) (include bool, nested []string, err error) {
	root := strings.TrimSpace(rec.GraphRepoRoot)
	if root == "" || rec.RowsDeleted[pgretirement.ParameterRetractSkippedKey] > 0 {
		return include, nil, nil
	}
	if strings.TrimRight(root, "/") == "" {
		return include, nil, graphPlanBuildFailed(rec, StepCensus, fmt.Errorf("filesystem-root repository root %q matches every path", root))
	}
	var shared []string
	err = s.withTimeout(ctx, func(c context.Context) error {
		var err error
		shared, nested, err = s.Port.RootReads(c, rec.RepoID, root)
		return err
	})
	if err != nil {
		return include, nil, fmt.Errorf("retirement census root reads for %s: %w", rec.RetirementID, err)
	}
	if len(shared) > 0 {
		return include, nil, nil
	}
	return true, nested, nil
}

// classifyErr parks a transient census failure graph_unavailable and
// surfaces anything else raw (RunOnce then parks the row pending).
func (s *CensusStage) classifyErr(ctx context.Context, rec *pgretirement.ClaimedRetirement, err error) error {
	if graphUnavailable(ctx, s.IsGraphUnavailable, err) {
		recordStage(ctx, s.Instruments, StageCensus, stageOutcomeParked)
		if s.Logger != nil {
			s.Logger.InfoContext(ctx, "repository retirement census graph unavailable; parking",
				slog.String("retirement_id", rec.RetirementID), slog.String("repo_id", rec.RepoID),
				slog.String("error", err.Error()),
				telemetry.PhaseAttr(telemetry.PhaseReduction))
		}
		return graphPark(stageClock{clock: s.Clock}, s.Backoff, StepCensus, err)
	}
	recordStage(ctx, s.Instruments, StageCensus, stageOutcomeError)
	return err
}

func (s *CensusStage) withTimeout(ctx context.Context, fn func(context.Context) error) error {
	c, cancel := context.WithTimeout(ctx, statementTimeout(s.StatementTimeout))
	defer cancel()
	return fn(c)
}

// graphResidue fails the tombstone closed naming every non-zero arm, so
// the residue is attributable instead of a bare "not empty".
func graphResidue(rec *pgretirement.ClaimedRetirement, residue map[string]int64) *FailError {
	details, _ := json.Marshal(residue)
	return &FailError{
		FailureClass: FailureClassGraphResidue, Details: details,
		Cause: fmt.Errorf("retirement %s graph residue remains after retract: %s", rec.RetirementID, details),
	}
}
