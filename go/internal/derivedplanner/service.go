// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package derivedplanner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/eshu-hq/eshu/go/internal/coordinator/schedule"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

const spanTickName = "derived_planner.tick"

// Config configures the core derived-target planner service loop.
type Config struct {
	// ReconcileInterval is the tick cadence. Non-positive defaults to
	// schedule.DefaultReconcileInterval (30s).
	ReconcileInterval time.Duration
	// OpenRunPageSize bounds each ClaimPlane.ListRuns page. Non-positive
	// defaults to 1000 (workflow.v1 server max).
	OpenRunPageSize int
	// MaxOpenRunPages caps total ClaimPlane.ListRuns pages read per tick
	// across all non-terminal statuses. Exceeding the cap fails closed with
	// ErrOpenRunPageCapExceeded. Non-positive defaults to 50.
	MaxOpenRunPages int
}

func (c Config) reconcileInterval() time.Duration {
	if c.ReconcileInterval > 0 {
		return c.ReconcileInterval
	}
	return schedule.DefaultReconcileInterval
}

// Service runs the core derived-target planning loop over workflow.v1.
type Service struct {
	ClaimPlane                 ClaimPlane
	Registry                   *Registry
	ComponentActivationPlanner ComponentActivationPlanner
	TickReconcilers            []TickReconciler
	Config                     Config
	Metrics                    *Metrics
	Logger                     *slog.Logger
	Now                        func() time.Time
}

// Run executes an immediate reconcile tick and then ticks every
// Config.ReconcileInterval until ctx is canceled. Tick errors are logged and
// counted without crashing the service loop so transient claim-plane or DB
// outages recover automatically.
func (s Service) Run(ctx context.Context) error {
	if err := s.validate(); err != nil {
		return err
	}
	interval := s.Config.reconcileInterval()
	s.runTick(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			s.runTick(ctx)
		}
	}
}

func (s Service) runTick(ctx context.Context) {
	if err := s.ReconcileOnce(ctx, s.now()); err != nil && s.Logger != nil {
		s.Logger.WarnContext(ctx, "derived planner reconcile tick failed", "error", err.Error())
	}
}

// ReconcileOnce executes one complete derived-target planning pass at
// observedAt. It fails closed before planning if durable instances or bounded
// open runs cannot be read from the claim plane. Registered families run
// independently in deterministic order so one failing family never blocks
// healthy sibling families.
func (s Service) ReconcileOnce(ctx context.Context, observedAt time.Time) error {
	if err := s.validate(); err != nil {
		return err
	}
	if observedAt.IsZero() {
		observedAt = s.now()
	}
	observedAt = observedAt.UTC()
	started := time.Now()
	ctx, span := otel.Tracer(telemetry.DefaultSignalName).Start(ctx, spanTickName)
	defer span.End()

	instances, err := s.ClaimPlane.ListCollectorInstances(ctx)
	if err != nil {
		err = fmt.Errorf("derived planner list collector instances: %w", err)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		s.Metrics.recordTick(ctx, OutcomeError, time.Since(started))
		return err
	}

	var familyErrs []error
	for _, reconciler := range s.TickReconcilers {
		if reconciler != nil {
			if err := reconciler.ReconcileTick(ctx, instances, observedAt); err != nil {
				familyErrs = append(familyErrs, fmt.Errorf("tick reconciler: %w", err))
			}
		}
	}

	byKind, activationInstances := s.selectEligibleInstances(instances)
	if len(byKind) == 0 && len(activationInstances) == 0 {
		span.SetAttributes(attribute.Int("derived_planner.eligible_instances", 0), attribute.Int("derived_planner.families_run", 0))
		if err := errors.Join(familyErrs...); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			s.Metrics.recordTick(ctx, OutcomeError, time.Since(started))
			return err
		}
		s.Metrics.recordTick(ctx, OutcomeOK, time.Since(started))
		return nil
	}

	openRuns, err := loadOpenRunIndex(ctx, s.ClaimPlane, s.Config.OpenRunPageSize, s.Config.MaxOpenRunPages)
	if err != nil {
		err = fmt.Errorf("derived planner load open runs: %w", err)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		s.Metrics.recordTick(ctx, OutcomeError, time.Since(started))
		return err
	}

	totalEligible := len(activationInstances)
	if len(activationInstances) == 0 {
		for _, list := range byKind {
			totalEligible += len(list)
		}
	}
	span.SetAttributes(
		attribute.Int("derived_planner.eligible_instances", totalEligible),
		attribute.Int("derived_planner.open_runs", openRuns.TotalRuns()),
		attribute.Int("derived_planner.families_run", len(byKind)),
	)

	if s.ComponentActivationPlanner != nil && len(activationInstances) > 0 {
		if err := s.reconcileComponentActivations(ctx, activationInstances, observedAt, &openRuns); err != nil {
			s.Metrics.recordFamilyRun(ctx, scope.CollectorKind("component_extension"), OutcomeError)
			familyErrs = append(familyErrs, fmt.Errorf("family component_extension: %w", err))
		} else {
			s.Metrics.recordFamilyRun(ctx, scope.CollectorKind("component_extension"), OutcomeOK)
		}
	}
	for _, kind := range s.Registry.Kinds() {
		familyInstances := byKind[kind]
		if len(familyInstances) == 0 {
			continue
		}
		planner, ok := s.Registry.Lookup(kind)
		if !ok {
			continue
		}
		if err := s.reconcileFamily(ctx, planner, familyInstances, instances, observedAt, &openRuns); err != nil {
			s.Metrics.recordFamilyRun(ctx, kind, OutcomeError)
			familyErrs = append(familyErrs, fmt.Errorf("family %s: %w", kind, err))
			continue
		}
		s.Metrics.recordFamilyRun(ctx, kind, OutcomeOK)
	}

	if err := errors.Join(familyErrs...); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		s.Metrics.recordTick(ctx, OutcomeError, time.Since(started))
		return err
	}
	s.Metrics.recordTick(ctx, OutcomeOK, time.Since(started))
	return nil
}

func (s Service) reconcileFamily(
	ctx context.Context,
	planner FamilyPlanner,
	instances []workflow.CollectorInstance,
	allInstances []workflow.CollectorInstance,
	observedAt time.Time,
	openRuns *OpenRunIndex,
) error {
	kind := planner.CollectorKind()
	interval := s.Config.reconcileInterval()
	var instanceErrs []error
	for _, instance := range instances {
		plans, err := planner.Plan(ctx, PlanInput{
			Instance:          instance,
			SiblingInstances:  instances,
			AllInstances:      allInstances,
			ObservedAt:        observedAt,
			ReconcileInterval: interval,
			OpenRuns:          *openRuns,
		})
		if err != nil {
			instanceErrs = append(instanceErrs, fmt.Errorf("instance %q: %w", instance.InstanceID, err))
			continue
		}
		for _, plan := range plans {
			if err := s.admitPlan(ctx, kind, instance, plan, openRuns); err != nil {
				instanceErrs = append(instanceErrs, fmt.Errorf("instance %q: %w", instance.InstanceID, err))
			}
		}
	}
	return errors.Join(instanceErrs...)
}

func (s Service) admitPlan(
	ctx context.Context,
	kind scope.CollectorKind,
	instance workflow.CollectorInstance,
	plan PlannedRun,
	openRuns *OpenRunIndex,
) error {
	if len(plan.Items) == 0 {
		if plan.OnNoWork != nil {
			return plan.OnNoWork(ctx)
		}
		return nil
	}
	if strings.TrimSpace(plan.Run.RunID) == "" {
		return fmt.Errorf("planned run for %q has blank run_id", instance.InstanceID)
	}

	// Open-run guard: drop any work item whose scope is already covered by a
	// DIFFERENT non-terminal run for this (collector_kind, instance_id).
	// Never short-circuit on a matching own RunID: if CreateRun succeeded (or
	// timed out ambiguously) and EnqueueWorkItems failed on a prior tick,
	// replaying idempotent CreateRun + EnqueueWorkItemsAdmission recovers the
	// missing work items instead of permanently dropping them.
	surviving := make([]workflow.WorkItem, 0, len(plan.Items))
	dropped := 0
	for _, item := range plan.Items {
		if openRuns.HasOpenScopeExcludingRun(item.CollectorKind, item.CollectorInstanceID, item.ScopeID, plan.Run.RunID) {
			dropped++
			continue
		}
		surviving = append(surviving, item)
	}
	if dropped > 0 {
		s.Metrics.recordOpenGuardDropped(ctx, kind, dropped)
	}
	if len(surviving) == 0 {
		if plan.OnAdmitted != nil {
			return plan.OnAdmitted(ctx, AdmissionOutcome{
				RunID:                plan.Run.RunID,
				RequestedItems:       len(plan.Items),
				AdmittedScopes:       map[string]ScopeAdmissionOutcome{},
				InsertedScopes:       map[string]struct{}{},
				AlreadyPresentScopes: map[string]struct{}{},
				SkippedByOpenGuard:   true,
			})
		}
		return nil
	}

	survivingScopes := make(map[string]struct{}, len(surviving))
	for _, item := range surviving {
		if scopeID := strings.TrimSpace(item.ScopeID); scopeID != "" {
			survivingScopes[scopeID] = struct{}{}
		}
	}

	runToCreate := plan.Run
	if dropped > 0 {
		filteredScopeSet, err := filterRequestedScopeSet(plan.Run.RequestedScopeSet, survivingScopes)
		if err != nil {
			return fmt.Errorf("filter workflow run %q requested_scope_set: %w", plan.Run.RunID, err)
		}
		runToCreate.RequestedScopeSet = filteredScopeSet
	}

	// Admit through workflow.v1 strictly before invoking OnAdmitted so a
	// claim-plane transport failure never advances cursors, watermarks, slot
	// progress, or baseline plan rows.
	if err := s.ClaimPlane.CreateRun(ctx, runToCreate); err != nil {
		return fmt.Errorf("create workflow run %q: %w", runToCreate.RunID, err)
	}

	admittedScopes, insertedScopes, alreadyPresentScopes, inserted, err := s.enqueueSurvivingItems(
		ctx, runToCreate.RunID, surviving, plan.CommitTrackedScopes, openRuns,
	)
	if err != nil {
		return fmt.Errorf("enqueue workflow work items for run %q: %w", runToCreate.RunID, err)
	}
	s.Metrics.recordWorkItemsAdmitted(ctx, kind, inserted)
	openRuns.recordAdmitted(runToCreate, surviving)

	if s.Logger != nil {
		s.Logger.InfoContext(ctx, "derived planner admitted workflow run",
			"collector_kind", kind,
			"collector_instance_id", instance.InstanceID,
			"run_id", runToCreate.RunID,
			"requested_items", len(plan.Items),
			"surviving_items", len(surviving),
			"inserted_work_items", inserted,
		)
	}

	if plan.OnAdmitted != nil {
		return plan.OnAdmitted(ctx, AdmissionOutcome{
			RunID:                runToCreate.RunID,
			RequestedItems:       len(plan.Items),
			AdmittedItems:        surviving,
			AdmittedScopes:       admittedScopes,
			InsertedScopes:       insertedScopes,
			AlreadyPresentScopes: alreadyPresentScopes,
			InsertedWorkItems:    inserted,
		})
	}
	return nil
}

func (s Service) enqueueSurvivingItems(
	ctx context.Context,
	runID string,
	surviving []workflow.WorkItem,
	commitTracked map[string]struct{},
	openRuns *OpenRunIndex,
) (
	admittedScopes map[string]ScopeAdmissionOutcome,
	insertedScopes map[string]struct{},
	alreadyPresentScopes map[string]struct{},
	totalInserted int,
	err error,
) {
	admittedScopes = make(map[string]ScopeAdmissionOutcome, len(surviving))
	insertedScopes = make(map[string]struct{})
	alreadyPresentScopes = make(map[string]struct{})

	var tracked []workflow.WorkItem
	var bulk []workflow.WorkItem
	for _, item := range surviving {
		scopeID := strings.TrimSpace(item.ScopeID)
		if _, ok := commitTracked[scopeID]; ok {
			tracked = append(tracked, item)
		} else {
			bulk = append(bulk, item)
		}
	}

	recordOutcome := func(item workflow.WorkItem, outcome ScopeAdmissionOutcome) {
		scopeID := strings.TrimSpace(item.ScopeID)
		if scopeID == "" {
			return
		}
		admittedScopes[scopeID] = outcome
		switch outcome {
		case ScopeAdmissionInserted:
			insertedScopes[scopeID] = struct{}{}
		case ScopeAdmissionAlreadyPresent:
			alreadyPresentScopes[scopeID] = struct{}{}
		case ScopeAdmissionConflictDropped, ScopeAdmissionAmbiguous:
		}
	}

	zeroInsertOutcome := func(item workflow.WorkItem) ScopeAdmissionOutcome {
		if openRuns.HasOpenScopeForRun(item.CollectorKind, item.CollectorInstanceID, item.ScopeID, runID) {
			return ScopeAdmissionAlreadyPresent
		}
		return ScopeAdmissionConflictDropped
	}

	// Enqueue commit-tracked items individually so EnqueueWorkItemsAdmission
	// returns an unambiguous 0-or-1 insert count per scope.
	for _, item := range tracked {
		n, enqueueErr := s.ClaimPlane.EnqueueWorkItemsAdmission(ctx, []workflow.WorkItem{item})
		if enqueueErr != nil {
			return nil, nil, nil, 0, fmt.Errorf("enqueue tracked work item: %w", enqueueErr)
		}
		totalInserted += n
		if n > 0 {
			recordOutcome(item, ScopeAdmissionInserted)
		} else {
			recordOutcome(item, zeroInsertOutcome(item))
		}
	}

	if len(bulk) > 0 {
		n, enqueueErr := s.ClaimPlane.EnqueueWorkItemsAdmission(ctx, bulk)
		if enqueueErr != nil {
			return nil, nil, nil, 0, fmt.Errorf("enqueue bulk work items: %w", enqueueErr)
		}
		totalInserted += n
		switch {
		case n == len(bulk):
			for _, item := range bulk {
				recordOutcome(item, ScopeAdmissionInserted)
			}
		case n == 0:
			for _, item := range bulk {
				recordOutcome(item, zeroInsertOutcome(item))
			}
		default:
			for _, item := range bulk {
				recordOutcome(item, ScopeAdmissionAmbiguous)
			}
		}
	}

	return admittedScopes, insertedScopes, alreadyPresentScopes, totalInserted, nil
}

func (s Service) reconcileComponentActivations(
	ctx context.Context,
	instances []workflow.CollectorInstance,
	observedAt time.Time,
	openRuns *OpenRunIndex,
) error {
	interval := s.Config.reconcileInterval()
	var instanceErrs []error
	for _, instance := range instances {
		plans, err := s.ComponentActivationPlanner.Plan(ctx, PlanInput{
			Instance:          instance,
			SiblingInstances:  instances,
			ObservedAt:        observedAt,
			ReconcileInterval: interval,
			OpenRuns:          *openRuns,
		})
		if err != nil {
			instanceErrs = append(instanceErrs, fmt.Errorf("instance %q: %w", instance.InstanceID, err))
			continue
		}
		for _, plan := range plans {
			if err := s.admitPlan(ctx, instance.CollectorKind, instance, plan, openRuns); err != nil {
				instanceErrs = append(instanceErrs, fmt.Errorf("instance %q: %w", instance.InstanceID, err))
			}
		}
	}
	return errors.Join(instanceErrs...)
}

func (s Service) selectEligibleInstances(
	instances []workflow.CollectorInstance,
) (map[scope.CollectorKind][]workflow.CollectorInstance, []workflow.CollectorInstance) {
	selected := make(map[scope.CollectorKind][]workflow.CollectorInstance)
	var activationEligible []workflow.CollectorInstance
	for _, instance := range instances {
		if !instance.Enabled || !instance.ClaimsEnabled || !instance.DeactivatedAt.IsZero() {
			continue
		}
		if s.ComponentActivationPlanner != nil {
			activationEligible = append(activationEligible, instance)
		}
		if _, registered := s.Registry.Lookup(instance.CollectorKind); !registered {
			continue
		}
		selected[instance.CollectorKind] = append(selected[instance.CollectorKind], instance)
	}
	for kind := range selected {
		slices.SortFunc(selected[kind], func(a, b workflow.CollectorInstance) int {
			return strings.Compare(a.InstanceID, b.InstanceID)
		})
	}
	slices.SortFunc(activationEligible, func(a, b workflow.CollectorInstance) int {
		if c := strings.Compare(string(a.CollectorKind), string(b.CollectorKind)); c != 0 {
			return c
		}
		return strings.Compare(a.InstanceID, b.InstanceID)
	})
	return selected, activationEligible
}

func (s Service) validate() error {
	if s.ClaimPlane == nil {
		return fmt.Errorf("derived planner requires ClaimPlane")
	}
	if s.Registry == nil {
		return fmt.Errorf("derived planner requires Registry")
	}
	return nil
}

func (s Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}
