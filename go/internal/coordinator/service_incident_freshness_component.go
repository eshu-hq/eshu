// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/coordinator/component/activation"
	"github.com/eshu-hq/eshu/go/internal/coordinator/egress"
	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/component/extension"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/webhook"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

const (
	// incidentFreshnessFailureEgressDenied classifies a trigger whose
	// component activation the hosted extension egress policy denied.
	incidentFreshnessFailureEgressDenied = "egress_denied"
)

// incidentFreshnessComponentRoute is one PagerDuty/Jira satellite collector
// activation that may receive component-routed incident freshness triggers.
// Unlike the AWS route (#12470), PagerDuty/Jira activations carry no
// target_scopes block (activationCarriesComponentConfig), so the host claim's
// scope id alone authorizes the trigger scope.
type incidentFreshnessComponentRoute struct {
	instance    workflow.CollectorInstance
	config      activation.Config
	kind        scope.CollectorKind
	hostScopeID string
}

// incidentFreshnessComponentRoutes builds the candidate table once per handoff
// batch: enabled, claim-enabled PagerDuty/Jira activations whose host claim
// names the instance's own collector kind and a non-blank scope id. A route
// whose host claim names another source system is misconfigured and never
// matches, so a PagerDuty trigger can never wake a Jira activation.
func incidentFreshnessComponentRoutes(instances []workflow.CollectorInstance) []incidentFreshnessComponentRoute {
	routes := make([]incidentFreshnessComponentRoute, 0)
	for _, instance := range instances {
		kind := instance.CollectorKind
		if kind != scope.CollectorPagerDuty && kind != scope.CollectorJira {
			continue
		}
		if !shouldScheduleComponentExtension(instance) {
			continue
		}
		config, ok, err := activation.ParseConfig(instance.Configuration)
		if err != nil || !ok || config.Host == nil {
			continue
		}
		host := config.Host.Normalized()
		if host.SourceSystem != string(kind) {
			continue
		}
		hostScopeID := strings.TrimSpace(host.Scope.ID)
		if hostScopeID == "" {
			continue
		}
		routes = append(routes, incidentFreshnessComponentRoute{
			instance:    instance,
			config:      config,
			kind:        kind,
			hostScopeID: hostScopeID,
		})
	}
	return routes
}

// incidentFreshnessProviderKind maps a webhook provider to the collector kind
// that serves it. Unknown providers map to no kind and never match a route.
func incidentFreshnessProviderKind(provider webhook.Provider) (scope.CollectorKind, bool) {
	switch provider {
	case webhook.ProviderPagerDuty:
		return scope.CollectorPagerDuty, true
	case webhook.ProviderJira:
		return scope.CollectorJira, true
	default:
		return "", false
	}
}

// selectIncidentFreshnessComponentRoute picks the one activation a trigger
// runs: the activation of the trigger's collector kind whose host claim scope
// id equals the trigger scope. More than one candidate is logged and the
// smallest instance id wins, mirroring the AWS route's deterministic pick.
func (s Service) selectIncidentFreshnessComponentRoute(
	trigger webhook.StoredIncidentFreshnessTrigger,
	routes []incidentFreshnessComponentRoute,
) (*incidentFreshnessComponentRoute, bool) {
	kind, ok := incidentFreshnessProviderKind(trigger.Provider)
	if !ok {
		return nil, false
	}
	scopeID := strings.TrimSpace(trigger.ScopeID)
	if scopeID == "" {
		return nil, false
	}
	var best *incidentFreshnessComponentRoute
	candidates := make([]string, 0, 1)
	for i := range routes {
		route := &routes[i]
		if route.kind != kind || route.hostScopeID != scopeID {
			continue
		}
		candidates = append(candidates, route.instance.InstanceID)
		if best == nil || route.instance.InstanceID < best.instance.InstanceID {
			best = route
		}
	}
	if len(candidates) > 1 && s.Logger != nil {
		slices.Sort(candidates)
		s.Logger.Warn("incident freshness trigger matched more than one component activation",
			"freshness_key", trigger.FreshnessKey,
			"candidates", strings.Join(candidates, ","),
			"selected_instance_id", best.instance.InstanceID)
	}
	return best, best != nil
}

// handoffIncidentFreshnessComponentAssignment plans one webhook-triggered run
// of the whole activation for every trigger routed to it in this batch,
// through the generic component extension planner. It mirrors the AWS
// component route's egress gate (#12470) and the in-tree incident route's
// completion: a planned run marks its triggers handed off, so an open-target
// admission skip still completes the triggers instead of stranding them.
func (s Service) handoffIncidentFreshnessComponentAssignment(
	ctx context.Context,
	observedAt time.Time,
	assignment incidentFreshnessAssignment,
) error {
	route := assignment.component
	instance := route.instance
	decision := s.Config.ExtensionEgressPolicy.Decide(egress.ExtensionRequest{
		ComponentID:   route.config.ComponentID,
		InstanceID:    instance.InstanceID,
		CollectorKind: instance.CollectorKind,
	})
	if decision.Action == egress.ExtensionActionDeny {
		auditErr := s.recordExtensionEgressAudit(ctx, observedAt, instance, route.config, decision)
		s.markIncidentFreshnessFailed(ctx, assignment.triggers, observedAt, incidentFreshnessFailureEgressDenied,
			"hosted extension egress policy denied the component activation: "+decision.Reason)
		if s.Logger != nil {
			s.Logger.Info("incident freshness component route denied by egress policy",
				"instance_id", instance.InstanceID,
				"component_id", route.config.ComponentID,
				"reason", decision.Reason,
				"trigger_count", len(assignment.triggers))
		}
		if auditErr != nil {
			return fmt.Errorf("record incident freshness component egress audit for %q: %w", instance.InstanceID, auditErr)
		}
		return nil
	}
	if s.ComponentExtensionPlanner == nil {
		s.markIncidentFreshnessFailed(ctx, assignment.triggers, observedAt, "plan_failed", "component extension planner is not configured")
		return fmt.Errorf("component extension planner is required for incident freshness component routing")
	}
	run, items, err := s.ComponentExtensionPlanner.PlanComponentExtensionWork(ctx, extension.PlanRequest{
		Instance:    instance,
		ObservedAt:  observedAt,
		PlanKey:     s.incidentFreshnessPlanKey(observedAt),
		TriggerKind: workflow.TriggerKindWebhook,
	})
	if err != nil {
		s.markIncidentFreshnessFailed(ctx, assignment.triggers, observedAt, "plan_failed", err.Error())
		return fmt.Errorf("plan incident freshness component work for %q: %w", instance.InstanceID, err)
	}
	return s.finishIncidentFreshnessHandoff(ctx, observedAt, assignment, run, items)
}
