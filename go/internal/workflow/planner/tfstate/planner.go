// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/runtime/schedule"
	"github.com/eshu-hq/eshu/go/internal/scope"
	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/component/activation"
	derivedplanner "github.com/eshu-hq/eshu/go/internal/workflow/planner"
)

// Planner implements derivedplanner.FamilyPlanner for terraform_state
// discovery and git-generation readiness gating over workflow.v1.
type Planner struct {
	GitReadiness coretfstate.GitReadinessChecker
	BackendFacts coretfstate.BackendFactReader
	Logger       *slog.Logger
}

var _ derivedplanner.FamilyPlanner = (*Planner)(nil)

// CollectorKind returns scope.CollectorTerraformState.
func (p *Planner) CollectorKind() scope.CollectorKind {
	return scope.CollectorTerraformState
}

// Plan resolves exact Terraform-state candidates for a discovery-configured
// terraform_state collector instance. Component-extension activations and
// static-target-only instances return nil, nil cleanly.
func (p *Planner) Plan(ctx context.Context, input derivedplanner.PlanInput) ([]derivedplanner.PlannedRun, error) {
	instance := input.Instance
	if activation.IsConfiguration(instance.Configuration) {
		return nil, nil
	}
	if isStaticOnlyTargetsConfig(instance.Configuration) {
		return nil, nil
	}
	if err := workflow.ValidateTerraformStateCollectorConfiguration(instance.Configuration); err != nil {
		return nil, fmt.Errorf("plan terraform state work for %q: %w", instance.InstanceID, err)
	}
	discoveryConfig, err := coretfstate.ParseDiscoveryConfig(instance.Configuration)
	if err != nil {
		return nil, fmt.Errorf("parse terraform state discovery config for %q: %w", instance.InstanceID, err)
	}
	if p.GitReadiness == nil {
		return nil, fmt.Errorf("terraform state git readiness checker is required for %q", instance.InstanceID)
	}
	if p.BackendFacts == nil {
		return nil, fmt.Errorf("terraform state backend fact reader is required for %q", instance.InstanceID)
	}

	reconcileInterval := input.ReconcileInterval
	if reconcileInterval <= 0 {
		reconcileInterval = schedule.DefaultReconcileInterval
	}
	interval, err := derivedplanner.ResolveScanInterval(instance.Configuration, reconcileInterval)
	if err != nil {
		return nil, fmt.Errorf("read scan interval for %q: %w", instance.InstanceID, err)
	}

	candidates, err := (coretfstate.DiscoveryResolver{
		Config:       discoveryConfig,
		GitReadiness: p.GitReadiness,
		BackendFacts: p.BackendFacts,
	}).Resolve(ctx)
	if err != nil {
		if coretfstate.IsWaitingOnGitGeneration(err) {
			if p.Logger != nil {
				p.Logger.InfoContext(
					ctx, "terraform state workflow planning waiting on git generation",
					"collector_instance_id", instance.InstanceID,
					"collector_kind", instance.CollectorKind,
					"status", "waiting_on_git_generation",
				)
			}
			return nil, nil
		}
		return nil, fmt.Errorf("resolve terraform state candidates for %q: %w", instance.InstanceID, err)
	}
	if len(candidates) == 0 {
		return nil, nil
	}

	observedAt := input.ObservedAt.UTC()
	planKey := derivedplanner.ScheduledPlanKey(instance, observedAt, interval, reconcileInterval)
	runID := terraformStateRunID(instance, planKey)
	run := workflow.Run{
		RunID:              runID,
		TriggerKind:        terraformStateTriggerKind(instance),
		Status:             workflow.RunStatusCollectionPending,
		RequestedScopeSet:  terraformStateRequestedScopeSet(instance, candidates),
		RequestedCollector: string(scope.CollectorTerraformState),
		CreatedAt:          observedAt,
		UpdatedAt:          observedAt,
	}
	items := make([]workflow.WorkItem, 0, len(candidates))
	for _, candidate := range candidates {
		item, err := terraformStateWorkItem(instance, candidate, runID, observedAt)
		if err != nil {
			return nil, fmt.Errorf("build terraform state work item for %q: %w", instance.InstanceID, err)
		}
		items = append(items, item)
	}
	return []derivedplanner.PlannedRun{{
		Run:   run,
		Items: items,
		OnAdmitted: func(cbCtx context.Context, outcome derivedplanner.AdmissionOutcome) error {
			if p.Logger != nil && outcome.InsertedWorkItems > 0 {
				p.Logger.InfoContext(cbCtx, "derived planner admitted terraform_state discovery run",
					"collector_instance_id", instance.InstanceID,
					"plan_key", planKey,
					"candidates", len(candidates),
					"enqueued_work_items", outcome.InsertedWorkItems,
				)
			}
			return nil
		},
	}}, nil
}

// isStaticOnlyTargetsConfig reports whether raw declares a non-empty static
// "targets" array with neither "target_scopes" nor "discovery", indicating
// ownership by eshu-workflow's static TargetPlanner.
func isStaticOnlyTargetsConfig(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		return false
	}
	var doc struct {
		Targets      []json.RawMessage `json:"targets"`
		TargetScopes []json.RawMessage `json:"target_scopes"`
		Discovery    json.RawMessage   `json:"discovery"`
	}
	if err := json.Unmarshal([]byte(trimmed), &doc); err != nil {
		return false
	}
	hasDiscovery := len(strings.TrimSpace(string(doc.Discovery))) > 0 && strings.TrimSpace(string(doc.Discovery)) != "null"
	return len(doc.Targets) > 0 && len(doc.TargetScopes) == 0 && !hasDiscovery
}

func terraformStateRunID(instance workflow.CollectorInstance, planKey string) string {
	return fmt.Sprintf(
		"%s:%s:%s:%s",
		scope.CollectorTerraformState,
		strings.TrimSpace(instance.InstanceID),
		terraformStateTriggerKind(instance),
		strings.TrimSpace(planKey),
	)
}

func terraformStateTriggerKind(instance workflow.CollectorInstance) workflow.TriggerKind {
	if instance.Bootstrap {
		return workflow.TriggerKindBootstrap
	}
	return workflow.TriggerKindSchedule
}

func terraformStateRequestedScopeSet(
	instance workflow.CollectorInstance,
	candidates []coretfstate.DiscoveryCandidate,
) string {
	type requestedCandidate struct {
		ScopeID     string `json:"scope_id"`
		CandidateID string `json:"candidate_id"`
		Source      string `json:"source"`
		BackendKind string `json:"backend_kind"`
	}
	payload := struct {
		CollectorInstanceID string               `json:"collector_instance_id"`
		Candidates          []requestedCandidate `json:"candidates"`
	}{
		CollectorInstanceID: strings.TrimSpace(instance.InstanceID),
		Candidates:          make([]requestedCandidate, 0, len(candidates)),
	}
	for _, candidate := range candidates {
		scopeValue, err := terraformStateCandidateScope(candidate)
		if err != nil {
			continue
		}
		candidateID, err := coretfstate.CandidatePlanningID(candidate)
		if err != nil {
			continue
		}
		payload.Candidates = append(payload.Candidates, requestedCandidate{
			ScopeID:     scopeValue.ScopeID,
			CandidateID: candidateID,
			Source:      string(candidate.Source),
			BackendKind: string(candidate.State.BackendKind),
		})
	}
	sort.Slice(payload.Candidates, func(i, j int) bool {
		return payload.Candidates[i].CandidateID < payload.Candidates[j].CandidateID
	})
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

func terraformStateWorkItem(
	instance workflow.CollectorInstance,
	candidate coretfstate.DiscoveryCandidate,
	runID string,
	observedAt time.Time,
) (workflow.WorkItem, error) {
	scopeValue, err := terraformStateCandidateScope(candidate)
	if err != nil {
		return workflow.WorkItem{}, err
	}
	candidateID, err := coretfstate.CandidatePlanningID(candidate)
	if err != nil {
		return workflow.WorkItem{}, fmt.Errorf("terraform state candidate planning id: %w", err)
	}
	acceptanceUnitID := strings.TrimSpace(candidate.RepoID)
	if acceptanceUnitID == "" {
		acceptanceUnitID = scopeValue.PartitionKey
	}
	item := workflow.WorkItem{
		WorkItemID:          fmt.Sprintf("%s:%s:%s:%s", scope.CollectorTerraformState, instance.InstanceID, runID, candidateID),
		RunID:               runID,
		CollectorKind:       scope.CollectorTerraformState,
		CollectorInstanceID: strings.TrimSpace(instance.InstanceID),
		SourceSystem:        string(scope.CollectorTerraformState),
		ScopeID:             scopeValue.ScopeID,
		AcceptanceUnitID:    acceptanceUnitID,
		SourceRunID:         candidateID,
		GenerationID:        candidateID,
		FairnessKey:         fmt.Sprintf("%s:%s", scope.CollectorTerraformState, strings.TrimSpace(instance.InstanceID)),
		Status:              workflow.WorkItemStatusPending,
		CreatedAt:           observedAt.UTC(),
		UpdatedAt:           observedAt.UTC(),
	}
	if err := item.Validate(); err != nil {
		return workflow.WorkItem{}, fmt.Errorf("validate terraform state work item: %w", err)
	}
	return item, nil
}

func terraformStateCandidateScope(candidate coretfstate.DiscoveryCandidate) (scope.IngestionScope, error) {
	metadata := map[string]string{}
	if repoID := strings.TrimSpace(candidate.RepoID); repoID != "" {
		metadata["repo_id"] = repoID
	}
	s, err := scope.NewTerraformStateSnapshotScope(
		strings.TrimSpace(candidate.RepoID),
		string(candidate.State.BackendKind),
		candidate.State.Locator,
		metadata,
	)
	if err != nil {
		return scope.IngestionScope{}, fmt.Errorf("terraform state snapshot scope: %w", err)
	}
	return s, nil
}
