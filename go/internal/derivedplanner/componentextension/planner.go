// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package componentextension

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	"github.com/eshu-hq/eshu/go/internal/coordinator/component/activation"
	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/component/extension"
	"github.com/eshu-hq/eshu/go/internal/coordinator/schedule"
	"github.com/eshu-hq/eshu/go/internal/derivedplanner"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// Planner implements derivedplanner.ComponentActivationPlanner for generic
// component-extension activations across all collector kinds over workflow.v1.
type Planner struct {
	WorkPlanner extension.WorkPlanner
	Logger      *slog.Logger
}

var _ derivedplanner.ComponentActivationPlanner = (*Planner)(nil)

// Plan produces one activation-scoped run and work item for any claim-enabled
// component-extension activation instance, skipping non-activation instances
// and derived-only activations (Go reachability).
func (p *Planner) Plan(ctx context.Context, input derivedplanner.PlanInput) ([]derivedplanner.PlannedRun, error) {
	instance := input.Instance
	if !activation.IsConfiguration(instance.Configuration) {
		return nil, nil
	}
	config, ok, err := activation.ParseConfig(instance.Configuration)
	if err != nil {
		return nil, fmt.Errorf("plan component extension work for %q: %w", instance.InstanceID, err)
	}
	if !ok {
		return nil, nil
	}
	// Go reachability activations have no standalone host-scope collection;
	// derivedplanner/reachability owns their per-repository derived scopes.
	if isDerivedOnlyActivation(instance.CollectorKind, config) {
		return nil, nil
	}

	reconcileInterval := input.ReconcileInterval
	if reconcileInterval <= 0 {
		reconcileInterval = schedule.DefaultReconcileInterval
	}
	interval, err := derivedplanner.ResolveScanInterval(instance.Configuration, reconcileInterval)
	if err != nil {
		return nil, fmt.Errorf("read scan interval for %q: %w", instance.InstanceID, err)
	}
	observedAt := input.ObservedAt.UTC()
	planKey := derivedplanner.ScheduledPlanKey(instance, observedAt, interval, reconcileInterval)
	run, items, err := p.WorkPlanner.PlanComponentExtensionWork(ctx, extension.PlanRequest{
		Instance:   instance,
		ObservedAt: observedAt,
		PlanKey:    planKey,
	})
	if err != nil {
		return nil, fmt.Errorf("plan component extension work for %q: %w", instance.InstanceID, err)
	}
	if len(items) == 0 {
		return nil, nil
	}
	return []derivedplanner.PlannedRun{{
		Run:   run,
		Items: items,
		OnAdmitted: func(cbCtx context.Context, outcome derivedplanner.AdmissionOutcome) error {
			if p.Logger != nil && outcome.InsertedWorkItems > 0 {
				p.Logger.InfoContext(cbCtx, "derived planner admitted component extension activation run",
					"collector_kind", instance.CollectorKind,
					"collector_instance_id", instance.InstanceID,
					"component_id", config.ComponentID,
					"plan_key", planKey,
					"enqueued_work_items", outcome.InsertedWorkItems,
				)
			}
			return nil
		},
	}}, nil
}

func isDerivedOnlyActivation(kind scope.CollectorKind, config activation.Config) bool {
	return kind == scope.CollectorScannerWorker &&
		strings.TrimSpace(config.ComponentID) == scannercomponent.IDGoReachability
}
