// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator //nolint:dirgate // Security-alert scheduling and durable admission remain on root Service methods.

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/eshu-hq/eshu/go/internal/coordinator/security/alert"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// SecurityAlertPlanner plans provider security-alert workflow rows from
// collector instance configuration.
type SecurityAlertPlanner interface {
	PlanSecurityAlertWork(context.Context, alert.PlanRequest) (workflow.Run, []workflow.WorkItem, error)
}

func (s Service) scheduleSecurityAlertWork(
	ctx context.Context,
	observedAt time.Time,
	instances []workflow.CollectorInstance,
) error {
	if s.Config.DeploymentMode != deploymentModeActive || !s.Config.ClaimsEnabled {
		return nil
	}
	schedulable := make([]workflow.CollectorInstance, 0, len(instances))
	for _, instance := range instances {
		if shouldScheduleSecurityAlert(instance) {
			schedulable = append(schedulable, instance)
		}
	}
	if len(schedulable) == 0 {
		return nil
	}
	if s.SecurityAlertPlanner == nil {
		return fmt.Errorf("security alert planner is required for active security_alert collectors")
	}
	allPlannedScopeIDs, err := allPlannedSecurityAlertScopeIDs(schedulable)
	if err != nil {
		return err
	}
	for _, instance := range schedulable {
		interval, err := s.scanInterval(instance)
		if err != nil {
			return fmt.Errorf("read scan interval for %q: %w", instance.InstanceID, err)
		}
		run, items, err := s.SecurityAlertPlanner.PlanSecurityAlertWork(ctx, alert.PlanRequest{
			Instance:           instance,
			ObservedAt:         observedAt,
			PlanKey:            s.scheduledPlanKey(instance, observedAt, interval),
			AllPlannedScopeIDs: allPlannedScopeIDs,
		})
		if err != nil {
			return fmt.Errorf("plan security alert work for %q: %w", instance.InstanceID, err)
		}
		if len(items) == 0 {
			continue
		}
		if _, err := s.createWorkflowWorkIfNoOpenTargets(ctx, instance, run, items); err != nil {
			return fmt.Errorf("create security alert scheduled work for %q: %w", instance.InstanceID, err)
		}
	}
	return nil
}

func allPlannedSecurityAlertScopeIDs(instances []workflow.CollectorInstance) ([]string, error) {
	var all []string
	for _, instance := range instances {
		planned, err := alert.PlannedScopeIDs(instance.Configuration)
		if err != nil {
			return nil, fmt.Errorf("plan security alert work for %q: %w", instance.InstanceID, err)
		}
		all = append(all, planned...)
	}
	slices.Sort(all)
	return slices.Compact(all), nil
}

func shouldScheduleSecurityAlert(instance workflow.CollectorInstance) bool {
	return inTreeSchedulable(instance, scope.CollectorSecurityAlert)
}
