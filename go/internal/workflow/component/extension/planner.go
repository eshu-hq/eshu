// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extension

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
	"github.com/eshu-hq/eshu/go/internal/workflow/component/activation"
	"github.com/eshu-hq/eshu/go/internal/workflow/planner/contract"
)

// PlanRequest carries one generic component extension planning request. The
// coordinator never resolves component credentials or executes component
// artifacts while planning.
//
// TriggerKind is empty for the scheduled path, which plans a schedule run (or
// a bootstrap run for a bootstrap instance). The AWS freshness router sets
// workflow.TriggerKindWebhook to plan a triggered run of the whole activation
// (#12470). Any other value is rejected.
type PlanRequest struct {
	Instance    workflow.CollectorInstance
	ObservedAt  time.Time
	PlanKey     string
	TriggerKind workflow.TriggerKind
}

// WorkPlanner plans one activation-scoped workflow item for a claim-capable
// component extension instance. It is the concrete planner the coordinator
// wires for every generic component-extension collector kind.
type WorkPlanner struct{}

// PlanComponentExtensionWork returns one collection-pending run and one work
// item for the activated component instance. The tuple is deterministic for
// the component, instance, manifest digest, config handle, and plan key so
// repeated coordinator reconciles remain idempotent.
func (p WorkPlanner) PlanComponentExtensionWork(
	_ context.Context,
	request PlanRequest,
) (workflow.Run, []workflow.WorkItem, error) {
	config, err := validateComponentExtensionPlanRequest(request)
	if err != nil {
		return workflow.Run{}, nil, err
	}
	observedAt := request.ObservedAt.UTC()
	triggerKind := componentExtensionTriggerKind(request)
	run := workflow.Run{
		RunID:              componentExtensionRunID(request.Instance, config, triggerKind, request.PlanKey),
		TriggerKind:        triggerKind,
		Status:             workflow.RunStatusCollectionPending,
		RequestedScopeSet:  componentExtensionRequestedScopeSet(request.Instance, config),
		RequestedCollector: string(request.Instance.CollectorKind),
		CreatedAt:          observedAt,
		UpdatedAt:          observedAt,
	}
	item := componentExtensionWorkItem(request.Instance, config, run.RunID, request.PlanKey, observedAt)
	return run, []workflow.WorkItem{item}, nil
}

func validateComponentExtensionPlanRequest(
	request PlanRequest,
) (activation.Config, error) {
	if err := request.Instance.Validate(); err != nil {
		return activation.Config{}, fmt.Errorf("component extension plan request: %w", err)
	}
	if !request.Instance.Enabled {
		return activation.Config{}, fmt.Errorf("component extension planner requires enabled collector instance")
	}
	if !request.Instance.ClaimsEnabled {
		return activation.Config{}, fmt.Errorf("component extension planner requires claim-enabled collector instance")
	}
	if request.ObservedAt.IsZero() {
		return activation.Config{}, fmt.Errorf("component extension planner observed_at must not be zero")
	}
	if err := contract.ValidateSafePlanKey("component extension planner", request.PlanKey); err != nil {
		return activation.Config{}, err
	}
	if request.TriggerKind != "" && request.TriggerKind != workflow.TriggerKindWebhook {
		return activation.Config{}, fmt.Errorf("component extension planner trigger kind %q is not supported", request.TriggerKind)
	}
	config, ok, err := activation.ParseConfig(request.Instance.Configuration)
	if err != nil {
		return activation.Config{}, err
	}
	if !ok {
		return activation.Config{}, fmt.Errorf("component extension planner requires component activation configuration")
	}
	return config, nil
}

func componentExtensionRunID(
	instance workflow.CollectorInstance,
	config activation.Config,
	triggerKind workflow.TriggerKind,
	planKey string,
) string {
	return fmt.Sprintf(
		"%s:%s:%s:%s",
		strings.TrimSpace(string(instance.CollectorKind)),
		strings.TrimSpace(instance.InstanceID),
		triggerKind,
		componentExtensionIdentity(config, planKey),
	)
}

func componentExtensionTriggerKind(request PlanRequest) workflow.TriggerKind {
	if request.TriggerKind != "" {
		return request.TriggerKind
	}
	if request.Instance.Bootstrap {
		return workflow.TriggerKindBootstrap
	}
	return workflow.TriggerKindSchedule
}

func componentExtensionRequestedScopeSet(
	instance workflow.CollectorInstance,
	config activation.Config,
) string {
	payload := struct {
		CollectorInstanceID string                                 `json:"collector_instance_id"`
		CollectorKind       string                                 `json:"collector_kind"`
		ComponentID         string                                 `json:"component_id"`
		ComponentVersion    string                                 `json:"component_version"`
		ManifestDigest      string                                 `json:"manifest_digest"`
		ConfigHandle        string                                 `json:"config_handle"`
		Host                *component.ActivationHostClaimMetadata `json:"host,omitempty"`
		Runtime             struct {
			SDKProtocol string `json:"sdk_protocol"`
			Adapter     string `json:"adapter"`
		} `json:"runtime"`
	}{
		CollectorInstanceID: strings.TrimSpace(instance.InstanceID),
		CollectorKind:       strings.TrimSpace(string(instance.CollectorKind)),
		ComponentID:         strings.TrimSpace(config.ComponentID),
		ComponentVersion:    strings.TrimSpace(config.ComponentVersion),
		ManifestDigest:      strings.TrimSpace(config.ManifestDigest),
		ConfigHandle:        strings.TrimSpace(config.ConfigHandle),
	}
	if host, ok := componentExtensionHostClaim(config); ok {
		payload.Host = &host
	}
	payload.Runtime.SDKProtocol = strings.TrimSpace(config.Runtime.SDKProtocol)
	payload.Runtime.Adapter = strings.TrimSpace(config.Runtime.Adapter)
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

func componentExtensionWorkItem(
	instance workflow.CollectorInstance,
	config activation.Config,
	runID string,
	planKey string,
	observedAt time.Time,
) workflow.WorkItem {
	sourceSystem, scopeID := componentExtensionClaimIdentity(config)
	// A component generation IS its run: the claimed-collection runtime invariant
	// for non-terraform kinds requires GenerationID == SourceRunID (see
	// collector.validateClaimedGeneration). Mint a single identity for both, as
	// every other non-terraform scheduler does.
	generationID := "component-generation:" + componentExtensionIdentity(config, planKey)
	sourceRunID := generationID
	return workflow.WorkItem{
		WorkItemID:          "component-work:" + componentExtensionIdentity(config, planKey),
		RunID:               runID,
		CollectorKind:       instance.CollectorKind,
		CollectorInstanceID: strings.TrimSpace(instance.InstanceID),
		SourceSystem:        sourceSystem,
		ScopeID:             scopeID,
		AcceptanceUnitID:    scopeID,
		SourceRunID:         sourceRunID,
		GenerationID:        generationID,
		FairnessKey: fmt.Sprintf(
			"%s:%s:%s:%s",
			strings.TrimSpace(string(instance.CollectorKind)),
			strings.TrimSpace(instance.InstanceID),
			sourceSystem,
			scopeID,
		),
		Status:    workflow.WorkItemStatusPending,
		VisibleAt: observedAt,
		CreatedAt: observedAt,
		UpdatedAt: observedAt,
	}
}

func componentExtensionClaimIdentity(config activation.Config) (string, string) {
	if host, ok := componentExtensionHostClaim(config); ok {
		return host.SourceSystem, host.Scope.ID
	}
	scopeID := "component:" + componentExtensionIdentity(config, "")
	return strings.TrimSpace(config.ComponentID), scopeID
}

func componentExtensionHostClaim(config activation.Config) (component.ActivationHostClaimMetadata, bool) {
	if config.Host == nil {
		return component.ActivationHostClaimMetadata{}, false
	}
	host := config.Host.Normalized()
	if host.Empty() {
		return component.ActivationHostClaimMetadata{}, false
	}
	return host, true
}

func componentExtensionIdentity(config activation.Config, planKey string) string {
	identity := map[string]any{
		"component_id":      strings.TrimSpace(config.ComponentID),
		"component_version": strings.TrimSpace(config.ComponentVersion),
		"manifest_digest":   strings.TrimSpace(config.ManifestDigest),
		"config_handle":     strings.TrimSpace(config.ConfigHandle),
		"plan_key":          strings.TrimSpace(planKey),
	}
	if host, ok := componentExtensionHostClaim(config); ok {
		identity["host_source_system"] = host.SourceSystem
		identity["host_scope_id"] = host.Scope.ID
		identity["host_scope_kind"] = host.Scope.Kind
	}
	return facts.StableID("ComponentExtensionWorkflow", identity)
}
