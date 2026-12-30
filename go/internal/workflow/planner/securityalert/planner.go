// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/runtime/schedule"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/component/activation"
	derivedplanner "github.com/eshu-hq/eshu/go/internal/workflow/planner"
	"github.com/eshu-hq/eshu/go/internal/workflow/planner/alert"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

const targetScopeOrg = "org"

// Planner implements derivedplanner.FamilyPlanner for org-scoped
// security_alert collector instances over workflow.v1.
type Planner struct {
	WorkPlanner alert.WorkPlanner
	Logger      *slog.Logger
}

var _ derivedplanner.FamilyPlanner = (*Planner)(nil)

// CollectorKind returns scope.CollectorSecurityAlert.
func (p *Planner) CollectorKind() scope.CollectorKind {
	return scope.CollectorSecurityAlert
}

// HasOrgTarget reports whether a validated security_alert configuration
// contains at least one target with scope == "org". Ownership of org-scoped
// security_alert instances is strictly instance-level so mixed org+repository
// instances are never split across planners.
func HasOrgTarget(raw string) (bool, error) {
	if err := vulnconfig.ValidateSecurityAlertCollectorConfiguration(raw); err != nil {
		return false, fmt.Errorf("validate security alert configuration: %w", err)
	}
	var decoded struct {
		Targets []struct {
			Scope string `json:"scope"`
		} `json:"targets"`
	}
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return false, fmt.Errorf("decode security alert configuration: %w", err)
	}
	for _, target := range decoded.Targets {
		if strings.TrimSpace(target.Scope) == targetScopeOrg {
			return true, nil
		}
	}
	return false, nil
}

// Plan plans org-scoped security_alert instances end-to-end (org-shard
// expansion, sibling repository targets in that same instance, and shard
// retirements). Component activations and repository-only security_alert
// instances return nil, nil cleanly so eshu-workflow TargetPlanner owns
// repository-only instances without overlap.
func (p *Planner) Plan(ctx context.Context, input derivedplanner.PlanInput) ([]derivedplanner.PlannedRun, error) {
	instance := input.Instance
	if activation.IsConfiguration(instance.Configuration) {
		return nil, nil
	}
	hasOrg, err := HasOrgTarget(instance.Configuration)
	if err != nil {
		return nil, fmt.Errorf("plan security alert work for %q: %w", instance.InstanceID, err)
	}
	if !hasOrg {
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

	siblings := input.SiblingInstances
	if len(siblings) == 0 {
		siblings = []workflow.CollectorInstance{instance}
	}
	allPlannedScopeIDs, failedInstances := allPlannedScopeIDsAcrossSiblings(siblings)
	skipRetirements := len(failedInstances) > 0
	if skipRetirements && p.Logger != nil {
		p.Logger.WarnContext(
			ctx,
			"skipping security-alert retirements: sibling instance configuration invalid",
			slog.Any("failed_instance_ids", failedInstances),
		)
	}

	observedAt := input.ObservedAt.UTC()
	planKey := derivedplanner.ScheduledPlanKey(instance, observedAt, interval, reconcileInterval)
	run, items, err := p.WorkPlanner.PlanSecurityAlertWork(ctx, alert.PlanRequest{
		Instance:           instance,
		ObservedAt:         observedAt,
		PlanKey:            planKey,
		AllPlannedScopeIDs: allPlannedScopeIDs,
		SkipRetirements:    skipRetirements,
	})
	if err != nil {
		return nil, fmt.Errorf("plan security alert work for %q: %w", instance.InstanceID, err)
	}
	if len(items) == 0 {
		return nil, nil
	}
	return []derivedplanner.PlannedRun{{
		Run:   run,
		Items: items,
		OnAdmitted: func(cbCtx context.Context, outcome derivedplanner.AdmissionOutcome) error {
			if p.Logger != nil && outcome.InsertedWorkItems > 0 {
				p.Logger.InfoContext(cbCtx, "derived planner admitted security_alert org run",
					"collector_instance_id", instance.InstanceID,
					"plan_key", planKey,
					"planned_work_items", len(items),
					"enqueued_work_items", outcome.InsertedWorkItems,
				)
			}
			return nil
		},
	}}, nil
}

func allPlannedScopeIDsAcrossSiblings(instances []workflow.CollectorInstance) ([]string, []string) {
	var all []string
	var failed []string
	for _, sibling := range instances {
		if sibling.CollectorKind != scope.CollectorSecurityAlert || activation.IsConfiguration(sibling.Configuration) {
			continue
		}
		planned, err := alert.PlannedScopeIDs(sibling.Configuration)
		if err != nil {
			failed = append(failed, sibling.InstanceID)
			continue
		}
		all = append(all, planned...)
	}
	slices.Sort(all)
	slices.Sort(failed)
	return slices.Compact(all), slices.Compact(failed)
}
