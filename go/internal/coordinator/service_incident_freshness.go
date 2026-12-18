// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/jira"
	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/pagerduty"
	"github.com/eshu-hq/eshu/go/internal/coordinator/schedule"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/webhook"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

const (
	incidentFreshnessClaimOwner        = "workflow-coordinator"
	defaultIncidentFreshnessClaimLimit = 100
	// defaultIncidentFreshnessClaimLeaseDuration bounds how long a claimed
	// incident freshness trigger can sit unresolved before
	// runReapExpiredIncidentFreshnessClaims reclaims it back to 'queued'.
	// It mirrors defaultAWSFreshnessClaimLeaseDuration's order of
	// magnitude: long enough to cover one plan+handoff round trip, short
	// enough that a stranded trigger (mid-batch abort or coordinator
	// crash, #9379) is not silently lost for long.
	defaultIncidentFreshnessClaimLeaseDuration = 5 * time.Minute
)

// IncidentFreshnessTriggerStore is the durable trigger queue surface for
// PagerDuty and Jira webhook-driven collector wake-ups.
type IncidentFreshnessTriggerStore interface {
	// ClaimQueuedTriggers atomically flips up to limit 'queued' rows to
	// 'claimed', stamping a claim_expires_at lease (claimedAt+leaseDuration)
	// and bumping each row's claim_fencing_token, which the caller must
	// present back to MarkTriggersHandedOff/MarkTriggersFailed.
	ClaimQueuedTriggers(ctx context.Context, owner string, claimedAt time.Time, limit int, leaseDuration time.Duration) ([]webhook.StoredIncidentFreshnessTrigger, error)
	// ReapExpiredTriggerClaims reclaims 'claimed' rows whose lease expired
	// back to 'queued' so a later handoff tick retries them.
	ReapExpiredTriggerClaims(ctx context.Context, asOf time.Time, limit int) ([]webhook.StoredIncidentFreshnessTrigger, error)
	// MarkTriggersHandedOff completes claimed triggers, fenced by each
	// trigger's ClaimFencingToken from ClaimQueuedTriggers, so a stale
	// claimant whose lease expired and was reaped by
	// ReapExpiredTriggerClaims — and whose trigger a different owner then
	// re-claimed — cannot complete a claim it no longer holds.
	MarkTriggersHandedOff(ctx context.Context, triggers []webhook.StoredIncidentFreshnessTrigger, handedOffAt time.Time) error
	// MarkTriggersFailed is MarkTriggersHandedOff's failure-path counterpart;
	// see that method's doc comment for the claim_fencing_token fencing
	// rationale.
	MarkTriggersFailed(ctx context.Context, triggers []webhook.StoredIncidentFreshnessTrigger, failedAt time.Time, failureClass string, failureMessage string) error
}

// incidentFreshnessClaimLeaseDuration returns the configured incident
// freshness claim lease duration, falling back to
// defaultIncidentFreshnessClaimLeaseDuration when unset.
func (s Service) incidentFreshnessClaimLeaseDuration() time.Duration {
	if s.Config.IncidentFreshnessClaimLeaseDuration > 0 {
		return s.Config.IncidentFreshnessClaimLeaseDuration
	}
	return defaultIncidentFreshnessClaimLeaseDuration
}

type incidentFreshnessAssignment struct {
	instance workflow.CollectorInstance
	triggers []webhook.StoredIncidentFreshnessTrigger
	// component is nil for the in-tree route and names the activation for
	// the component route (#12977).
	component *incidentFreshnessComponentRoute
}

func (s Service) runIncidentFreshnessHandoff(ctx context.Context) error {
	if s.Config.DeploymentMode != deploymentModeActive || !s.Config.ClaimsEnabled || s.IncidentFreshnessTriggers == nil {
		return nil
	}
	observedAt := s.now().UTC()
	instances, err := s.Store.ListCollectorInstances(ctx)
	if err != nil {
		return fmt.Errorf("list durable collector instances for incident freshness handoff: %w", err)
	}
	filtered, err := s.filterCollectorInstancesByEgress(ctx, observedAt, instances)
	if err != nil {
		return err
	}
	return s.scheduleIncidentFreshnessWork(ctx, observedAt, filtered)
}

func (s Service) scheduleIncidentFreshnessWork(
	ctx context.Context,
	observedAt time.Time,
	instances []workflow.CollectorInstance,
) error {
	if s.Config.DeploymentMode != deploymentModeActive || !s.Config.ClaimsEnabled || s.IncidentFreshnessTriggers == nil {
		return nil
	}
	triggers, err := s.IncidentFreshnessTriggers.ClaimQueuedTriggers(
		ctx,
		incidentFreshnessClaimOwner,
		observedAt.UTC(),
		defaultIncidentFreshnessClaimLimit,
		s.incidentFreshnessClaimLeaseDuration(),
	)
	if err != nil {
		return fmt.Errorf("claim incident freshness triggers: %w", err)
	}
	if len(triggers) == 0 {
		return nil
	}
	assignments := s.assignIncidentFreshnessTriggers(ctx, observedAt.UTC(), triggers, instances)
	for _, assignment := range assignments {
		if len(assignment.triggers) == 0 {
			continue
		}
		if err := s.handoffIncidentFreshnessAssignment(ctx, observedAt.UTC(), assignment); err != nil {
			return err
		}
	}
	return nil
}

func (s Service) assignIncidentFreshnessTriggers(
	ctx context.Context,
	observedAt time.Time,
	triggers []webhook.StoredIncidentFreshnessTrigger,
	instances []workflow.CollectorInstance,
) []incidentFreshnessAssignment {
	assignments := map[string]incidentFreshnessAssignment{}
	var routes []incidentFreshnessComponentRoute
	routesBuilt := false
	for _, trigger := range triggers {
		// The in-tree route stays first and unchanged; a component activation
		// is considered only when no in-tree instance authorizes the target.
		instance, ok := findIncidentFreshnessInstance(trigger, instances)
		var component *incidentFreshnessComponentRoute
		if !ok {
			if !routesBuilt {
				routes, routesBuilt = incidentFreshnessComponentRoutes(instances), true
			}
			component, ok = s.selectIncidentFreshnessComponentRoute(trigger, routes)
			if ok {
				instance = component.instance
			}
		}
		if !ok {
			s.markIncidentFreshnessFailed(ctx, []webhook.StoredIncidentFreshnessTrigger{trigger}, observedAt, "unauthorized_target", "no collector instance authorizes the incident freshness target")
			continue
		}
		assignment := assignments[instance.InstanceID]
		assignment.instance = instance
		assignment.component = component
		assignment.triggers = append(assignment.triggers, trigger)
		assignments[instance.InstanceID] = assignment
	}
	output := make([]incidentFreshnessAssignment, 0, len(assignments))
	for _, assignment := range assignments {
		output = append(output, assignment)
	}
	sort.Slice(output, func(i, j int) bool {
		return output[i].instance.InstanceID < output[j].instance.InstanceID
	})
	return output
}

func findIncidentFreshnessInstance(
	trigger webhook.StoredIncidentFreshnessTrigger,
	instances []workflow.CollectorInstance,
) (workflow.CollectorInstance, bool) {
	for _, instance := range instances {
		if !shouldScheduleIncidentFreshness(instance, trigger.Provider) {
			continue
		}
		if incidentFreshnessScopeAuthorized(trigger, instance) {
			return instance, true
		}
	}
	return workflow.CollectorInstance{}, false
}

func shouldScheduleIncidentFreshness(instance workflow.CollectorInstance, provider webhook.Provider) bool {
	switch provider {
	case webhook.ProviderPagerDuty:
		return inTreeSchedulable(instance, scope.CollectorPagerDuty)
	case webhook.ProviderJira:
		return inTreeSchedulable(instance, scope.CollectorJira)
	default:
		return false
	}
}

func incidentFreshnessScopeAuthorized(
	trigger webhook.StoredIncidentFreshnessTrigger,
	instance workflow.CollectorInstance,
) bool {
	switch trigger.Provider {
	case webhook.ProviderPagerDuty:
		return pagerduty.HasConfiguredScope(instance.Configuration, trigger.ScopeID)
	case webhook.ProviderJira:
		return jira.HasConfiguredScope(instance.Configuration, trigger.ScopeID)
	default:
		return false
	}
}

func (s Service) handoffIncidentFreshnessAssignment(
	ctx context.Context,
	observedAt time.Time,
	assignment incidentFreshnessAssignment,
) error {
	if assignment.component != nil {
		return s.handoffIncidentFreshnessComponentAssignment(ctx, observedAt, assignment)
	}
	switch assignment.instance.CollectorKind {
	case scope.CollectorPagerDuty:
		return s.handoffPagerDutyFreshnessAssignment(ctx, observedAt, assignment)
	case scope.CollectorJira:
		return s.handoffJiraFreshnessAssignment(ctx, observedAt, assignment)
	default:
		s.markIncidentFreshnessFailed(ctx, assignment.triggers, observedAt, "unsupported_provider", "incident freshness provider is not supported")
		return nil
	}
}

func (s Service) handoffPagerDutyFreshnessAssignment(
	ctx context.Context,
	observedAt time.Time,
	assignment incidentFreshnessAssignment,
) error {
	if s.PagerDutyPlanner == nil {
		return fmt.Errorf("pagerduty planner is required before claiming incident freshness triggers")
	}
	run, items, err := s.PagerDutyPlanner.PlanPagerDutyWork(ctx, pagerduty.PlanRequest{
		Instance:    assignment.instance,
		ObservedAt:  observedAt,
		PlanKey:     s.incidentFreshnessPlanKey(observedAt),
		TriggerKind: workflow.TriggerKindWebhook,
		ScopeIDs:    incidentFreshnessScopeIDs(assignment.triggers),
	})
	if err != nil {
		s.markIncidentFreshnessFailed(ctx, assignment.triggers, observedAt, "plan_failed", err.Error())
		return fmt.Errorf("plan pagerduty freshness work for %q: %w", assignment.instance.InstanceID, err)
	}
	return s.finishIncidentFreshnessHandoff(ctx, observedAt, assignment, run, items)
}

func (s Service) handoffJiraFreshnessAssignment(
	ctx context.Context,
	observedAt time.Time,
	assignment incidentFreshnessAssignment,
) error {
	if s.JiraPlanner == nil {
		return fmt.Errorf("jira planner is required before claiming incident freshness triggers")
	}
	run, items, err := s.JiraPlanner.PlanJiraWork(ctx, jira.PlanRequest{
		Instance:    assignment.instance,
		ObservedAt:  observedAt,
		PlanKey:     s.incidentFreshnessPlanKey(observedAt),
		TriggerKind: workflow.TriggerKindWebhook,
		ScopeIDs:    incidentFreshnessScopeIDs(assignment.triggers),
	})
	if err != nil {
		s.markIncidentFreshnessFailed(ctx, assignment.triggers, observedAt, "plan_failed", err.Error())
		return fmt.Errorf("plan jira freshness work for %q: %w", assignment.instance.InstanceID, err)
	}
	return s.finishIncidentFreshnessHandoff(ctx, observedAt, assignment, run, items)
}

func (s Service) finishIncidentFreshnessHandoff(
	ctx context.Context,
	observedAt time.Time,
	assignment incidentFreshnessAssignment,
	run workflow.Run,
	items []workflow.WorkItem,
) error {
	if _, err := s.createWorkflowWorkIfNoOpenTargets(ctx, assignment.instance, run, items); err != nil {
		s.markIncidentFreshnessFailed(ctx, assignment.triggers, observedAt, "workflow_handoff_failed", err.Error())
		return fmt.Errorf("create incident freshness workflow run for %q: %w", assignment.instance.InstanceID, err)
	}
	if err := s.IncidentFreshnessTriggers.MarkTriggersHandedOff(ctx, sortedIncidentFreshnessTriggers(assignment.triggers), observedAt); err != nil {
		return fmt.Errorf("mark incident freshness triggers handed off: %w", err)
	}
	return nil
}

// sortedIncidentFreshnessTriggers returns the triggers ordered by trigger
// ID. Completion order carries no lifecycle meaning (the fenced UPDATE
// matches by trigger ID), but a deterministic order keeps the completion
// batch stable across ticks for logs, tests, and operator replays.
func sortedIncidentFreshnessTriggers(triggers []webhook.StoredIncidentFreshnessTrigger) []webhook.StoredIncidentFreshnessTrigger {
	ordered := append([]webhook.StoredIncidentFreshnessTrigger(nil), triggers...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].TriggerID < ordered[j].TriggerID })
	return ordered
}

func (s Service) incidentFreshnessPlanKey(observedAt time.Time) string {
	interval := s.Config.ReconcileInterval
	if interval <= 0 {
		interval = schedule.DefaultReconcileInterval
	}
	return "freshness-" + observedAt.UTC().Truncate(interval).Format("20060102T150405Z")
}

func (s Service) markIncidentFreshnessFailed(
	ctx context.Context,
	triggers []webhook.StoredIncidentFreshnessTrigger,
	observedAt time.Time,
	failureClass string,
	failureMessage string,
) {
	if len(triggers) == 0 {
		return
	}
	// Best-effort: we are already on the failure path (the primary handoff
	// could not be planned), so a failed failure-marking write must not abort
	// reconciliation. It is logged rather than swallowed so an operator can
	// see that the triggers were not durably marked failed (#3793).
	if err := s.IncidentFreshnessTriggers.MarkTriggersFailed(ctx, sortedIncidentFreshnessTriggers(triggers), observedAt, failureClass, failureMessage); err != nil && s.Logger != nil {
		s.Logger.Warn(
			"incident-freshness trigger failure marking did not persist",
			"error", err,
			"trigger_count", len(triggers),
			"failure_class", failureClass,
		)
	}
}

func incidentFreshnessScopeIDs(triggers []webhook.StoredIncidentFreshnessTrigger) []string {
	seen := make(map[string]struct{}, len(triggers))
	scopeIDs := make([]string, 0, len(triggers))
	for _, trigger := range triggers {
		scopeID := strings.TrimSpace(trigger.ScopeID)
		if scopeID == "" {
			continue
		}
		if _, ok := seen[scopeID]; ok {
			continue
		}
		seen[scopeID] = struct{}{}
		scopeIDs = append(scopeIDs, scopeID)
	}
	sort.Strings(scopeIDs)
	return scopeIDs
}
