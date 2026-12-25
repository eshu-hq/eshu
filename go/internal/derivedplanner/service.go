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
	// defaults to 200.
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
	ClaimPlane ClaimPlane
	Registry   *Registry
	Config     Config
	Metrics    *Metrics
	Logger     *slog.Logger
	Now        func() time.Time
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

	byKind := s.selectEligibleInstances(instances)
	if len(byKind) == 0 {
		span.SetAttributes(
			attribute.Int("derived_planner.eligible_instances", 0),
			attribute.Int("derived_planner.families_run", 0),
		)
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

	totalEligible := 0
	for _, list := range byKind {
		totalEligible += len(list)
	}
	span.SetAttributes(
		attribute.Int("derived_planner.eligible_instances", totalEligible),
		attribute.Int("derived_planner.open_runs", openRuns.TotalRuns()),
		attribute.Int("derived_planner.families_run", len(byKind)),
	)

	var familyErrs []error
	for _, kind := range s.Registry.Kinds() {
		familyInstances := byKind[kind]
		if len(familyInstances) == 0 {
			continue
		}
		planner, ok := s.Registry.Lookup(kind)
		if !ok {
			continue
		}
		if err := s.reconcileFamily(ctx, planner, familyInstances, observedAt, &openRuns); err != nil {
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
	observedAt time.Time,
	openRuns *OpenRunIndex,
) error {
	kind := planner.CollectorKind()
	interval := s.Config.reconcileInterval()
	var instanceErrs []error
	for _, instance := range instances {
		plans, err := planner.Plan(ctx, PlanInput{
			Instance:          instance,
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

	// Open-run guard: skip admission if this exact run ID is already
	// non-terminal, or drop any work item whose scope is already covered by a
	// non-terminal run for this (collector_kind, instance_id).
	if openRuns.HasOpenRun(plan.Run.RunID) {
		s.Metrics.recordOpenGuardDropped(ctx, kind, len(plan.Items))
		if plan.OnAdmitted != nil {
			return plan.OnAdmitted(ctx, AdmissionOutcome{
				RunID:              plan.Run.RunID,
				RequestedItems:     len(plan.Items),
				AdmittedScopes:     map[string]struct{}{},
				SkippedByOpenGuard: true,
			})
		}
		return nil
	}

	surviving := make([]workflow.WorkItem, 0, len(plan.Items))
	dropped := 0
	for _, item := range plan.Items {
		if openRuns.HasOpenScope(item.CollectorKind, item.CollectorInstanceID, item.ScopeID) {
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
				RunID:              plan.Run.RunID,
				RequestedItems:     len(plan.Items),
				AdmittedScopes:     map[string]struct{}{},
				SkippedByOpenGuard: true,
			})
		}
		return nil
	}

	// Admit through workflow.v1 strictly before invoking OnAdmitted so a
	// claim-plane transport failure never advances cursors, watermarks, slot
	// progress, or baseline plan rows.
	if err := s.ClaimPlane.CreateRun(ctx, plan.Run); err != nil {
		return fmt.Errorf("create workflow run %q: %w", plan.Run.RunID, err)
	}
	inserted, err := s.ClaimPlane.EnqueueWorkItemsAdmission(ctx, surviving)
	if err != nil {
		return fmt.Errorf("enqueue workflow work items for run %q: %w", plan.Run.RunID, err)
	}
	s.Metrics.recordWorkItemsAdmitted(ctx, kind, inserted)
	openRuns.recordAdmitted(plan.Run, surviving)

	if s.Logger != nil {
		s.Logger.InfoContext(ctx, "derived planner admitted workflow run",
			"collector_kind", kind,
			"collector_instance_id", instance.InstanceID,
			"run_id", plan.Run.RunID,
			"requested_items", len(plan.Items),
			"surviving_items", len(surviving),
			"inserted_work_items", inserted,
		)
	}

	if plan.OnAdmitted != nil {
		admittedScopes := make(map[string]struct{}, len(surviving))
		for _, item := range surviving {
			if scopeID := strings.TrimSpace(item.ScopeID); scopeID != "" {
				admittedScopes[scopeID] = struct{}{}
			}
		}
		return plan.OnAdmitted(ctx, AdmissionOutcome{
			RunID:             plan.Run.RunID,
			RequestedItems:    len(plan.Items),
			AdmittedItems:     surviving,
			AdmittedScopes:    admittedScopes,
			InsertedWorkItems: inserted,
		})
	}
	return nil
}

func (s Service) selectEligibleInstances(instances []workflow.CollectorInstance) map[scope.CollectorKind][]workflow.CollectorInstance {
	selected := make(map[scope.CollectorKind][]workflow.CollectorInstance)
	for _, instance := range instances {
		if !instance.Enabled || !instance.ClaimsEnabled || !instance.DeactivatedAt.IsZero() {
			continue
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
	return selected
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
