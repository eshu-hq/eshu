// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	"github.com/eshu-hq/eshu/go/internal/contract/vulnsource"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/gomodules"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/ownedpackage"
	supplyadvisory "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/advisory"
	supplyimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/impact"
	vulnerabilitystore "github.com/eshu-hq/eshu/go/internal/storage/postgres/vulnerability"
	workflowcontrol "github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	derivedreach "github.com/eshu-hq/eshu/go/internal/workflow/planner/reachability"
	derivedvuln "github.com/eshu-hq/eshu/go/internal/workflow/planner/vulnerability"
	coordvuln "github.com/eshu-hq/eshu/go/internal/workflow/planner/vulnerabilityintel"
)

func buildReachabilityAdapters(
	sqlDB *sql.DB,
	planner *derivedreach.Planner,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
) {
	var queryer db.Queryer = postgres.SQLDB{DB: sqlDB}
	if tracer != nil || instruments != nil {
		queryer = &postgres.InstrumentedDB{
			Inner:       postgres.SQLDB{DB: sqlDB},
			Tracer:      tracer,
			Instruments: instruments,
			StoreName:   "go_module_repositories",
		}
	}
	planner.GoModuleRepositoryReader = coreOnlyGoModuleRepositoryReader{
		store: gomodules.NewStore(queryer),
	}
}

// coreOnlyGoModuleRepositoryReader enforces ADR-0001 at the adapter boundary:
// RunID is unconditionally cleared so gomodules.Store.ListGoModuleRepositories
// never executes plannedRunQuery against workflow_runs.
type coreOnlyGoModuleRepositoryReader struct {
	store gomodules.Store
}

func (r coreOnlyGoModuleRepositoryReader) ListGoModuleRepositories(
	ctx context.Context,
	filter scannercomponent.GoModuleRepositoryFilter,
) (scannercomponent.GoModuleRepositoryPage, error) {
	filter.RunID = ""
	return r.store.ListGoModuleRepositories(ctx, filter)
}

func buildVulnerabilityAdapters(sqlDB *sql.DB, planner *derivedvuln.Planner) {
	pgDB := postgres.SQLDB{DB: sqlDB}
	advisoryStore := supplyadvisory.NewStore(pgDB)
	winnersReader := supplyimpact.NewWinnersReader(pgDB)
	ownedStore := ownedpackage.NewStore(pgDB)
	slotStore := workflowcontrol.NewWorkflowControlStore(pgDB)

	planner.OwnedPackageTargetReader = ownedStore
	planner.SlotProgressAdvancer = slotStore
	planner.OSPackageAdvisoryTargetReader = advisoryStore
	planner.SBOMComponentAdvisoryTargetReader = advisoryStore
	planner.FindingCVEIDReader = winnersReader
	planner.NVDWindowCursorReader = nvdWindowCursorReader{database: pgDB}
	planner.GHSAWindowCursorReader = ghsaWindowCursorReader{database: pgDB}
	planner.TargetRefreshProgressStore = targetRefreshProgressStore{database: pgDB}

	planner.OSVDeltaChangedNameReader = osvDeltaChangedNameReader{store: advisoryStore}
	planner.OSVDeltaStoredNameReader = osvDeltaStoredNameReader{store: advisoryStore}
	planner.OSVDeltaOwnedNameResolver = osvDeltaOwnedNameResolver{store: ownedStore}
	planner.OSVDeltaReplanStore = osvDeltaReplanStore{database: pgDB, beginner: pgDB}

	planner.NVDBaselineCheckpointReader = nvdBaselineCheckpointReader{database: pgDB}
	planner.NVDBaselinePlanStore = nvdBaselinePlanStore{database: pgDB}
	planner.NVDBaselineControlReader = nvdBaselineControlReader{database: pgDB}
	planner.NVDBaselineTripLatchStore = nvdBaselineLatchStore{database: pgDB}
	planner.NVDBaselineTripSampler = nvdBaselineTripSampler{database: pgDB}
	planner.NVDBaselineDrainStore = nvdBaselineDrainStore{beginner: pgDB}
	planner.NVDBaselineTickMemory = derivedvuln.NewNVDBaselineTickMemory()
}

type nvdWindowCursorReader struct {
	database db.ExecQueryer
}

func (r nvdWindowCursorReader) ReadNVDWindowCursor(ctx context.Context, collectorInstanceID string) (coordvuln.NVDWindowCursor, error) {
	state, err := vulnerabilitystore.NewNVDWindowCursorStore(r.database).ReadNVDWindowCursor(ctx, collectorInstanceID)
	if err != nil {
		return coordvuln.NVDWindowCursor{}, err
	}
	return coordvuln.NVDWindowCursor{
		CursorUnixMicro: state.CursorUnixMicro,
		Set:             state.Set,
		HeadUnixMicro:   state.HeadUnixMicro,
		UpdatedAt:       state.UpdatedAt,
	}, nil
}

type ghsaWindowCursorReader struct {
	database db.ExecQueryer
}

func (r ghsaWindowCursorReader) ReadGHSAWindowCursors(ctx context.Context, collectorInstanceID string) (map[string]coordvuln.GHSAWindowCursor, error) {
	store := vulnerabilitystore.NewGHSAWindowCursorStore(r.database)
	cursors := make(map[string]coordvuln.GHSAWindowCursor, 2)
	for _, advisoryType := range []string{vulnsource.GHSAAdvisoryTypeReviewed, vulnsource.GHSAAdvisoryTypeMalware} {
		cursor, set, err := store.ReadGHSAWindowCursor(ctx, collectorInstanceID, advisoryType)
		if err != nil {
			return nil, err
		}
		cursors[advisoryType] = coordvuln.GHSAWindowCursor{UnixMicro: cursor, Set: set}
	}
	return cursors, nil
}

type targetRefreshProgressStore struct {
	database db.ExecQueryer
}

func (s targetRefreshProgressStore) ReadTargetRefreshProgress(ctx context.Context, collectorInstanceID string) (map[string]time.Time, error) {
	return vulnerabilitystore.NewTargetRefreshProgressStore(s.database).ReadTargetRefreshProgress(ctx, collectorInstanceID)
}

func (s targetRefreshProgressStore) RecordTargetsRefreshPlanned(ctx context.Context, collectorInstanceID string, scopeIDs []string, plannedAt time.Time) error {
	return vulnerabilitystore.NewTargetRefreshProgressStore(s.database).RecordTargetsRefreshPlanned(ctx, collectorInstanceID, scopeIDs, plannedAt)
}

type osvDeltaChangedNameReader struct {
	store supplyadvisory.Store
}

func (r osvDeltaChangedNameReader) ListVulnerabilityChangedNames(ctx context.Context) ([]coordvuln.OSVDeltaChangedRecord, error) {
	rows, err := r.store.ListVulnerabilityChangedNames(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]coordvuln.OSVDeltaChangedRecord, 0, len(rows))
	for _, row := range rows {
		out = append(out, coordvuln.OSVDeltaChangedRecord{
			AdvisoryID:    row.AdvisoryID,
			Ecosystem:     row.Ecosystem,
			PackageName:   row.PackageName,
			Withdrawn:     row.Withdrawn,
			FeedTimestamp: row.FeedTimestamp,
		})
	}
	return out, nil
}

type osvDeltaStoredNameReader struct {
	store supplyadvisory.Store
}

func (r osvDeltaStoredNameReader) ListStoredAdvisoryPackageNames(ctx context.Context, advisoryIDs []string) (map[string][]coordvuln.OSVDeltaStoredPackage, error) {
	rows, err := r.store.ListStoredAdvisoryPackageNames(ctx, advisoryIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]coordvuln.OSVDeltaStoredPackage, len(rows))
	for advisoryID, list := range rows {
		converted := make([]coordvuln.OSVDeltaStoredPackage, 0, len(list))
		for _, pkg := range list {
			converted = append(converted, coordvuln.OSVDeltaStoredPackage{
				Ecosystem:   pkg.Ecosystem,
				PackageName: pkg.PackageName,
				PackageID:   pkg.PackageID,
			})
		}
		out[advisoryID] = converted
	}
	return out, nil
}

type osvDeltaOwnedNameResolver struct {
	store ownedpackage.Store
}

func (r osvDeltaOwnedNameResolver) ResolveOwnedPackageNames(ctx context.Context, lookups []coordvuln.OSVDeltaLookup) ([]coordvuln.OSVDeltaResolvedTarget, error) {
	pgLookups := make([]ownedpackage.NameLookup, 0, len(lookups))
	for _, lookup := range lookups {
		pgLookups = append(pgLookups, ownedpackage.NameLookup{
			Ecosystem: lookup.Ecosystem,
			Name:      lookup.Name,
		})
	}
	resolution, err := r.store.ResolveOwnedPackageNames(ctx, pgLookups)
	if err != nil {
		return nil, err
	}
	out := make([]coordvuln.OSVDeltaResolvedTarget, 0, len(resolution.Targets))
	for _, target := range resolution.Targets {
		out = append(out, coordvuln.OSVDeltaResolvedTarget{
			Lookup: coordvuln.OSVDeltaLookup{
				Ecosystem: target.Lookup.Ecosystem,
				Name:      target.Lookup.Name,
			},
			Version:      target.Version,
			KeyHashLow24: target.KeyHashLow24,
			VirtualSlot:  target.VirtualSlot,
		})
	}
	return out, nil
}

type osvDeltaReplanStore struct {
	database db.ExecQueryer
	beginner db.Beginner
}

func (s osvDeltaReplanStore) AdmitChangedTargets(ctx context.Context, collectorInstanceID string, changes []coordvuln.OSVDeltaValidatedChange) (int, int, error) {
	records := make([]vulnerabilitystore.OwnedTargetReplanRecord, 0, len(changes))
	for _, change := range changes {
		records = append(records, vulnerabilitystore.OwnedTargetReplanRecord{
			AdvisoryID:    change.AdvisoryID,
			Ecosystem:     change.Ecosystem,
			PackageName:   change.PackageName,
			Withdrawn:     change.Withdrawn,
			FeedTimestamp: change.FeedTimestamp,
		})
	}
	return vulnerabilitystore.NewOwnedTargetReplanStore(s.database).AdmitChangedTargets(ctx, collectorInstanceID, records)
}

func (s osvDeltaReplanStore) ReadPendingReplan(ctx context.Context, collectorInstanceID string) ([]coordvuln.OSVDeltaQueuedRow, error) {
	rows, err := vulnerabilitystore.NewOwnedTargetReplanStore(s.database).ReadPendingReplan(ctx, collectorInstanceID)
	if err != nil {
		return nil, err
	}
	out := make([]coordvuln.OSVDeltaQueuedRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, coordvuln.OSVDeltaQueuedRow{
			RowID:         row.ID,
			AdvisoryID:    row.AdvisoryID,
			Ecosystem:     row.Ecosystem,
			PackageName:   row.PackageName,
			Withdrawn:     row.Withdrawn,
			FeedTimestamp: row.FeedTimestamp,
		})
	}
	return out, nil
}

func (s osvDeltaReplanStore) CommitReplanDrain(ctx context.Context, collectorInstanceID string, ids []int64, watermark time.Time, observedAt time.Time) (int64, error) {
	tx, err := s.beginner.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin osv delta replan commit: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	moved, err := vulnerabilitystore.NewOwnedTargetReplanStore(s.database).CommitReplanDrain(ctx, tx, collectorInstanceID, ids, watermark, observedAt)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit osv delta replan drain tx: %w", err)
	}
	return moved, nil
}

func (s osvDeltaReplanStore) ReadCommitWatermark(ctx context.Context, collectorInstanceID string) (coordvuln.OSVDeltaWatermark, error) {
	committed, committedSet, lastPoll, lastPollSet, err := vulnerabilitystore.NewOwnedTargetReplanStore(s.database).ReadCommitWatermark(ctx, collectorInstanceID)
	if err != nil {
		return coordvuln.OSVDeltaWatermark{}, err
	}
	return coordvuln.OSVDeltaWatermark{
		Committed:    committed,
		CommittedSet: committedSet,
		LastPoll:     lastPoll,
		LastPollSet:  lastPollSet,
	}, nil
}

func (s osvDeltaReplanStore) RecordPollSucceeded(ctx context.Context, collectorInstanceID string, observedAt time.Time) error {
	return vulnerabilitystore.NewOwnedTargetReplanStore(s.database).RecordPollSucceeded(ctx, collectorInstanceID, observedAt)
}

type nvdBaselineCheckpointReader struct {
	database db.ExecQueryer
}

func (r nvdBaselineCheckpointReader) ReadNVDBaselineCheckpoints(ctx context.Context, baselineRunID string) (map[int]derivedvuln.NVDBaselineStoredCheckpoint, error) {
	store := vulnerabilitystore.NewNVDBaselineCheckpointStore(r.database)
	rows, err := store.ReadNVDBaselineCheckpoints(ctx, baselineRunID)
	if err != nil {
		return nil, err
	}
	undrained, err := store.ReadNVDBaselineUndrainedGenerations(ctx, baselineRunID)
	if err != nil {
		return nil, err
	}
	checkpoints := make(map[int]derivedvuln.NVDBaselineStoredCheckpoint, len(rows))
	for year, row := range rows {
		keys := make([]coordvuln.NVDBaselineDrainKey, 0, len(undrained[year]))
		for _, window := range undrained[year] {
			keys = append(keys, coordvuln.NVDBaselineDrainKey{
				ScopeID:      window.ScopeID,
				GenerationID: window.GenerationID,
			})
		}
		checkpoints[year] = derivedvuln.NVDBaselineStoredCheckpoint{
			Checkpoint: coordvuln.NVDBaselineCheckpoint{
				ResumeUnixMicro: row.ResumeUnixMicro,
				ResumeCVEID:     row.ResumeCVEID,
				Complete:        row.Complete,
				RecordsDone:     row.RecordsDone,
				RecordsTotal:    row.RecordsTotal,
			},
			LastScopeID:          row.LastScopeID,
			LastGenerationID:     row.LastGenerationID,
			UndrainedGenerations: keys,
		}
	}
	return checkpoints, nil
}

type nvdBaselinePlanStore struct {
	database db.ExecQueryer
}

func (s nvdBaselinePlanStore) ReadNVDBaselinePlans(ctx context.Context, baselineRunID string) (map[int]derivedvuln.NVDBaselineStoredPlan, error) {
	rows, err := vulnerabilitystore.NewNVDBaselinePlanStore(s.database).ReadNVDBaselinePlanRows(ctx, baselineRunID)
	if err != nil {
		return nil, err
	}
	plans := make(map[int]derivedvuln.NVDBaselineStoredPlan, len(rows))
	for year, row := range rows {
		plans[year] = derivedvuln.NVDBaselineStoredPlan{
			LastPlannedScopeID: row.LastPlannedScopeID,
			LastPlannedAt:      row.LastPlannedAt,
		}
	}
	return plans, nil
}

func (s nvdBaselinePlanStore) RecordNVDBaselinePlans(ctx context.Context, plans []workflow.NVDBaselinePlan) (int, error) {
	pgPlans := make([]vulnerabilitystore.NVDBaselinePlan, 0, len(plans))
	for _, plan := range plans {
		pgPlans = append(pgPlans, vulnerabilitystore.NVDBaselinePlan{
			BaselineRunID: plan.BaselineRunID,
			Year:          plan.Year,
			ScopeID:       plan.ScopeID,
		})
	}
	return vulnerabilitystore.RecordNVDBaselinePlans(ctx, s.database, pgPlans)
}

type nvdBaselineControlReader struct {
	database db.ExecQueryer
}

func (r nvdBaselineControlReader) ReadNVDBaselineControl(ctx context.Context, baselineRunID string) (derivedvuln.NVDBaselineControlState, bool, error) {
	row, found, err := vulnerabilitystore.NewNVDBaselineControlStore(r.database).ReadNVDBaselineControl(ctx, baselineRunID)
	if err != nil || !found {
		return derivedvuln.NVDBaselineControlState{}, found, err
	}
	return derivedvuln.NVDBaselineControlState{Paused: row.Paused}, true, nil
}

type nvdBaselineLatchStore struct {
	database db.ExecQueryer
}

func (s nvdBaselineLatchStore) ReadNVDBaselineTripLatch(ctx context.Context, baselineRunID string) (coordvuln.NVDBaselineTripLatch, bool, error) {
	row, found, err := vulnerabilitystore.NewNVDBaselineTripLatchStore(s.database).ReadNVDBaselineTripLatch(ctx, baselineRunID)
	if err != nil || !found {
		return coordvuln.NVDBaselineTripLatch{}, found, err
	}
	return coordvuln.NVDBaselineTripLatch{
		State: coordvuln.NVDBaselineTripState{
			Open:             row.Open,
			ConsecutiveHigh:  row.ConsecutiveHigh,
			Page:             row.Page,
			ReEnableSamples:  row.ReEnableSamples,
			ReEnableEligible: row.ReEnableEligible,
			SoftQuietStreak:  row.SoftQuietStreak,
		},
		SampledAt: row.SampledAt,
		Revision:  row.Revision,
	}, true, nil
}

func (s nvdBaselineLatchStore) WriteNVDBaselineTripLatch(ctx context.Context, baselineRunID string, next coordvuln.NVDBaselineTripLatch, expectedRevision int64) (bool, error) {
	return vulnerabilitystore.NewNVDBaselineTripLatchStore(s.database).WriteNVDBaselineTripLatch(ctx, baselineRunID, vulnerabilitystore.NVDBaselineTripLatchRow{
		Open:             next.State.Open,
		ConsecutiveHigh:  next.State.ConsecutiveHigh,
		Page:             next.State.Page,
		ReEnableSamples:  next.State.ReEnableSamples,
		ReEnableEligible: next.State.ReEnableEligible,
		SoftQuietStreak:  next.State.SoftQuietStreak,
		SampledAt:        next.SampledAt,
	}, expectedRevision)
}

type nvdBaselineDrainStore struct {
	beginner db.Beginner
}

func (s nvdBaselineDrainStore) ReadNVDBaselineDrain(ctx context.Context, key coordvuln.NVDBaselineDrainKey) (coordvuln.NVDBaselineDrainState, error) {
	row, err := vulnerabilitystore.NewNVDBaselineDrainProbe(s.beginner).ProbeCoreOnly(ctx, key.ScopeID, key.GenerationID)
	if err != nil {
		if errors.Is(err, vulnerabilitystore.ErrNVDBaselineDrainTimeout) {
			return coordvuln.NVDBaselineDrainState{}, &coordvuln.NVDBaselineDrainTimeoutError{Err: err}
		}
		return coordvuln.NVDBaselineDrainState{}, err
	}
	return coordvuln.NVDBaselineDrainState{
		Phase:        coordvuln.NVDBaselineDrainPhase(row.Phase),
		NotDoneSince: row.NotDoneSince,
		DrainedAt:    row.DrainedAt,
	}, nil
}

type nvdBaselineTripSampler struct {
	database db.ExecQueryer
}

func (s nvdBaselineTripSampler) SampleNVDBaselineTrip(ctx context.Context, now time.Time) (derivedvuln.NVDBaselineTripSample, error) {
	sample, err := vulnerabilitystore.NewNVDBaselineTripSampler(s.database).SampleNVDBaselineTrip(ctx, now)
	if err != nil {
		return derivedvuln.NVDBaselineTripSample{}, err
	}
	return derivedvuln.NVDBaselineTripSample{
		At:                    sample.At,
		DirtyProxyRowsPerHour: sample.DirtyProxyRowsPerHour,
		NVDScopeRowsPerHour:   sample.NVDScopeRowsPerHour,
		GHSAProxyRowsPerHour:  sample.GHSAProxyRowsPerHour,
		OldestDirtyAge:        sample.OldestDirtyAge,
	}, nil
}
