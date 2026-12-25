// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intake

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	cicdrun "github.com/eshu-hq/eshu/go/internal/coordinator/cicd/run"
	"github.com/eshu-hq/eshu/go/internal/coordinator/component/activation"
	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/component/extension"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/webhook"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

type pagerDutyConfigDoc struct {
	Targets []struct {
		Provider  string `json:"provider"`
		ScopeID   string `json:"scope_id"`
		AccountID string `json:"account_id"`
	} `json:"targets"`
}

type jiraConfigDoc struct {
	Targets []struct {
		Provider string `json:"provider"`
		ScopeID  string `json:"scope_id"`
		SiteID   string `json:"site_id"`
	} `json:"targets"`
}

func incidentCollectorKind(provider webhook.Provider) (scope.CollectorKind, bool) {
	switch provider {
	case webhook.ProviderPagerDuty:
		return scope.CollectorPagerDuty, true
	case webhook.ProviderJira:
		return scope.CollectorJira, true
	default:
		return "", false
	}
}

func planIncidentWebhook(
	ctx context.Context,
	stored webhook.StoredIncidentFreshnessTrigger,
	instances []workflow.CollectorInstance,
	observedAt time.Time,
	planKey string,
) (plannedWebhookRun, bool, error) {
	kind, ok := incidentCollectorKind(stored.Provider)
	if !ok {
		return plannedWebhookRun{}, false, nil
	}
	scopeID := strings.TrimSpace(stored.ScopeID)
	ordered := sortedInstances(instances)

	for _, instance := range ordered {
		if !inTreeSchedulable(instance, kind) {
			continue
		}
		switch kind {
		case scope.CollectorPagerDuty:
			plan, matched, err := buildPagerDutyWebhookPlan(instance, scopeID, observedAt, planKey)
			if err != nil {
				return plannedWebhookRun{}, false, err
			}
			if matched {
				return plan, true, nil
			}
		case scope.CollectorJira:
			plan, matched, err := buildJiraWebhookPlan(instance, scopeID, observedAt, planKey)
			if err != nil {
				return plannedWebhookRun{}, false, err
			}
			if matched {
				return plan, true, nil
			}
		}
	}

	for _, instance := range ordered {
		if !componentSchedulable(instance, kind) {
			continue
		}
		cfg, ok, err := activation.ParseConfig(instance.Configuration)
		if err != nil || !ok || cfg.Host == nil {
			continue
		}
		host := cfg.Host.Normalized()
		if host.SourceSystem != string(kind) || strings.TrimSpace(host.Scope.ID) != scopeID {
			continue
		}
		run, items, err := extension.WorkPlanner{}.PlanComponentExtensionWork(ctx, extension.PlanRequest{
			Instance:    normalizedPlanInstance(instance, observedAt),
			ObservedAt:  observedAt,
			PlanKey:     planKey,
			TriggerKind: workflow.TriggerKindWebhook,
		})
		if err != nil {
			return plannedWebhookRun{}, false, err
		}
		return plannedWebhookRun{run: run, items: items}, true, nil
	}

	return plannedWebhookRun{}, false, nil
}

func buildPagerDutyWebhookPlan(
	instance workflow.CollectorInstance,
	scopeID string,
	observedAt time.Time,
	planKey string,
) (plannedWebhookRun, bool, error) {
	if err := workflow.ValidatePagerDutyCollectorConfiguration(instance.Configuration); err != nil {
		return plannedWebhookRun{}, false, nil
	}
	var doc pagerDutyConfigDoc
	if err := json.Unmarshal([]byte(instance.Configuration), &doc); err != nil {
		return plannedWebhookRun{}, false, nil
	}
	for _, target := range doc.Targets {
		if strings.TrimSpace(target.ScopeID) != scopeID {
			continue
		}
		instanceID := strings.TrimSpace(instance.InstanceID)
		provider := strings.TrimSpace(target.Provider)
		accountID := strings.TrimSpace(target.AccountID)
		runID := fmt.Sprintf("%s:%s:%s:%s", scope.CollectorPagerDuty, instanceID, workflow.TriggerKindWebhook, planKey)
		scopeSetBytes, err := json.Marshal(map[string]any{
			"collector_instance_id": instanceID,
			"targets": []map[string]string{
				{"scope_id": scopeID, "provider": provider, "account_id": accountID},
			},
		})
		if err != nil {
			return plannedWebhookRun{}, false, err
		}
		generationID := "pagerduty:" + facts.StableID("PagerDutyWorkflowGeneration", map[string]any{
			"instance_id": instanceID,
			"plan_key":    planKey,
			"scope_id":    scopeID,
		})
		run := workflow.Run{
			RunID:              runID,
			TriggerKind:        workflow.TriggerKindWebhook,
			Status:             workflow.RunStatusCollectionPending,
			RequestedScopeSet:  string(scopeSetBytes),
			RequestedCollector: string(scope.CollectorPagerDuty),
			CreatedAt:          observedAt,
			UpdatedAt:          observedAt,
		}
		item := workflow.WorkItem{
			WorkItemID:          fmt.Sprintf("%s:%s:%s", scope.CollectorPagerDuty, instanceID, generationID),
			RunID:               runID,
			CollectorKind:       scope.CollectorPagerDuty,
			CollectorInstanceID: instanceID,
			SourceSystem:        string(scope.CollectorPagerDuty),
			ScopeID:             scopeID,
			AcceptanceUnitID:    scopeID,
			SourceRunID:         generationID,
			GenerationID:        generationID,
			FairnessKey:         fmt.Sprintf("%s:%s:%s", scope.CollectorPagerDuty, instanceID, provider),
			ClaimPriority:       WebhookClaimPriority,
			Status:              workflow.WorkItemStatusPending,
			CreatedAt:           observedAt,
			UpdatedAt:           observedAt,
		}
		if err := run.Validate(); err != nil {
			return plannedWebhookRun{}, false, err
		}
		if err := item.Validate(); err != nil {
			return plannedWebhookRun{}, false, err
		}
		return plannedWebhookRun{run: run, items: []workflow.WorkItem{item}}, true, nil
	}
	return plannedWebhookRun{}, false, nil
}

func buildJiraWebhookPlan(
	instance workflow.CollectorInstance,
	scopeID string,
	observedAt time.Time,
	planKey string,
) (plannedWebhookRun, bool, error) {
	if err := workflow.ValidateJiraCollectorConfiguration(instance.Configuration); err != nil {
		return plannedWebhookRun{}, false, nil
	}
	var doc jiraConfigDoc
	if err := json.Unmarshal([]byte(instance.Configuration), &doc); err != nil {
		return plannedWebhookRun{}, false, nil
	}
	for _, target := range doc.Targets {
		if strings.TrimSpace(target.ScopeID) != scopeID {
			continue
		}
		instanceID := strings.TrimSpace(instance.InstanceID)
		provider := strings.TrimSpace(target.Provider)
		siteID := strings.TrimSpace(target.SiteID)
		runID := fmt.Sprintf("%s:%s:%s:%s", scope.CollectorJira, instanceID, workflow.TriggerKindWebhook, planKey)
		scopeSetBytes, err := json.Marshal(map[string]any{
			"collector_instance_id": instanceID,
			"targets": []map[string]string{
				{"scope_id": scopeID, "provider": provider, "site_id": siteID},
			},
		})
		if err != nil {
			return plannedWebhookRun{}, false, err
		}
		generationID := "jira:" + facts.StableID("JiraWorkflowGeneration", map[string]any{
			"instance_id": instanceID,
			"plan_key":    planKey,
			"scope_id":    scopeID,
		})
		run := workflow.Run{
			RunID:              runID,
			TriggerKind:        workflow.TriggerKindWebhook,
			Status:             workflow.RunStatusCollectionPending,
			RequestedScopeSet:  string(scopeSetBytes),
			RequestedCollector: string(scope.CollectorJira),
			CreatedAt:          observedAt,
			UpdatedAt:          observedAt,
		}
		item := workflow.WorkItem{
			WorkItemID:          fmt.Sprintf("%s:%s:%s", scope.CollectorJira, instanceID, generationID),
			RunID:               runID,
			CollectorKind:       scope.CollectorJira,
			CollectorInstanceID: instanceID,
			SourceSystem:        string(scope.CollectorJira),
			ScopeID:             scopeID,
			AcceptanceUnitID:    scopeID,
			SourceRunID:         generationID,
			GenerationID:        generationID,
			FairnessKey:         fmt.Sprintf("%s:%s:%s", scope.CollectorJira, instanceID, siteID),
			ClaimPriority:       WebhookClaimPriority,
			Status:              workflow.WorkItemStatusPending,
			CreatedAt:           observedAt,
			UpdatedAt:           observedAt,
		}
		if err := run.Validate(); err != nil {
			return plannedWebhookRun{}, false, err
		}
		if err := item.Validate(); err != nil {
			return plannedWebhookRun{}, false, err
		}
		return plannedWebhookRun{run: run, items: []workflow.WorkItem{item}}, true, nil
	}
	return plannedWebhookRun{}, false, nil
}

type actionsWebhookMatch struct {
	instance workflow.CollectorInstance
	scopeIDs []string
}

func resolveActionsWebhookMatches(
	repository string,
	instances []workflow.CollectorInstance,
) ([]actionsWebhookMatch, error) {
	var matches []actionsWebhookMatch
	var configErrs []error
	for _, instance := range sortedInstances(instances) {
		if !inTreeSchedulable(instance, scope.CollectorCICDRun) {
			continue
		}
		scopes, err := cicdrun.ConfiguredGitHubScopes(instance.Configuration, repository)
		if err != nil {
			configErrs = append(configErrs, fmt.Errorf("collector instance %q: %w", instance.InstanceID, err))
			continue
		}
		if len(scopes) > 0 {
			matches = append(matches, actionsWebhookMatch{instance: instance, scopeIDs: scopes})
		}
	}
	if len(configErrs) > 0 {
		return nil, fmt.Errorf("%w: invalid ci_cd_run configuration: %w", ErrClaimPlaneUnavailable, errors.Join(configErrs...))
	}
	return matches, nil
}

func actionsWebhookRunID(instanceID, planKey string) string {
	return fmt.Sprintf(
		"%s:%s:%s:%s",
		scope.CollectorCICDRun,
		strings.TrimSpace(instanceID),
		workflow.TriggerKindWebhook,
		strings.TrimSpace(planKey),
	)
}

func planActionsWebhookMatches(
	ctx context.Context,
	matches []actionsWebhookMatch,
	open *openRunIndex,
	observedAt time.Time,
	planKey string,
) ([]plannedWebhookRun, int, error) {
	plans := make([]plannedWebhookRun, 0, len(matches))
	coalesced := 0
	for _, match := range matches {
		instanceID := strings.TrimSpace(match.instance.InstanceID)
		runID := actionsWebhookRunID(instanceID, planKey)
		uncovered := make([]string, 0, len(match.scopeIDs))
		for _, scopeID := range match.scopeIDs {
			if open.hasOtherRunCoveringScope(scope.CollectorCICDRun, instanceID, scopeID, runID) {
				coalesced++
				continue
			}
			uncovered = append(uncovered, scopeID)
		}
		if len(uncovered) == 0 {
			continue
		}
		run, items, err := cicdrun.WorkPlanner{}.PlanCICDRunWork(ctx, cicdrun.PlanRequest{
			Instance:    normalizedPlanInstance(match.instance, observedAt),
			ObservedAt:  observedAt,
			PlanKey:     planKey,
			TriggerKind: workflow.TriggerKindWebhook,
			ScopeIDs:    uncovered,
		})
		if err != nil {
			return nil, coalesced, err
		}
		plans = append(plans, plannedWebhookRun{run: run, items: items})
	}
	return plans, coalesced, nil
}
