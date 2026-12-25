// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intake

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	awsfreshness "github.com/eshu-hq/eshu/go/internal/coordinator/aws/freshness"
	"github.com/eshu-hq/eshu/go/internal/coordinator/component/activation"
	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/component/extension"
	"github.com/eshu-hq/eshu/go/internal/coordinator/schedule"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

var awsHostScopeIDPattern = regexp.MustCompile(`^aws:[0-9]{12}:[^:/?#]+(?::[^:/?#]+)?$`)

// freshnessPlanKey produces a deterministic, safe plan key bucketed by window
// and keyed by a fixed-length hash of targetKey so duplicate deliveries within
// one window converge while distinct targets on the same collector instance do
// not collide on RunID.
func freshnessPlanKey(observedAt time.Time, window time.Duration, targetKey string) string {
	if window <= 0 {
		window = defaultCoalesceWindow
	}
	bucket := observedAt.UTC().Truncate(window).Format("20060102T150405Z")
	sum := sha256.Sum256([]byte(strings.TrimSpace(targetKey)))
	return "freshness-" + bucket + "-" + hex.EncodeToString(sum[:8])
}

func inTreeSchedulable(instance workflow.CollectorInstance, kind scope.CollectorKind) bool {
	if instance.CollectorKind != kind || !instance.Enabled || !instance.ClaimsEnabled {
		return false
	}
	return !activation.IsConfiguration(instance.Configuration)
}

func componentSchedulable(instance workflow.CollectorInstance, kind scope.CollectorKind) bool {
	if instance.CollectorKind != kind || !instance.Enabled || !instance.ClaimsEnabled {
		return false
	}
	return activation.IsConfiguration(instance.Configuration)
}

func sortedInstances(instances []workflow.CollectorInstance) []workflow.CollectorInstance {
	ordered := make([]workflow.CollectorInstance, len(instances))
	copy(ordered, instances)
	sort.Slice(ordered, func(i, j int) bool {
		return ordered[i].InstanceID < ordered[j].InstanceID
	})
	return ordered
}

func normalizedPlanInstance(instance workflow.CollectorInstance, observedAt time.Time) workflow.CollectorInstance {
	if instance.CreatedAt.IsZero() {
		instance.CreatedAt = observedAt
	}
	if instance.UpdatedAt.IsZero() {
		instance.UpdatedAt = observedAt
	}
	if instance.LastObservedAt.IsZero() {
		instance.LastObservedAt = instance.UpdatedAt
	}
	return instance
}

type awsTargetScope struct {
	AccountID       string   `json:"account_id"`
	AllowedRegions  []string `json:"allowed_regions"`
	AllowedServices []string `json:"allowed_services"`
}

type awsRuntimeConfig struct {
	TargetScopes []awsTargetScope `json:"target_scopes"`
}

func parseAWSTargetScopes(raw string) ([]awsTargetScope, error) {
	var decoded awsRuntimeConfig
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return nil, fmt.Errorf("decode AWS collector configuration: %w", err)
	}
	if len(decoded.TargetScopes) == 0 {
		return nil, fmt.Errorf("AWS collector configuration requires target_scopes")
	}
	out := make([]awsTargetScope, 0, len(decoded.TargetScopes))
	for i, entry := range decoded.TargetScopes {
		accountID := strings.TrimSpace(entry.AccountID)
		if !isAWSAccountID(accountID) {
			return nil, fmt.Errorf("target_scopes[%d]: invalid account_id", i)
		}
		regions, err := normalizeAWSList(entry.AllowedRegions, false)
		if err != nil {
			return nil, fmt.Errorf("target_scopes[%d]: allowed_regions: %w", i, err)
		}
		services, err := normalizeAWSList(entry.AllowedServices, true)
		if err != nil {
			return nil, fmt.Errorf("target_scopes[%d]: allowed_services: %w", i, err)
		}
		out = append(out, awsTargetScope{
			AccountID:       accountID,
			AllowedRegions:  regions,
			AllowedServices: services,
		})
	}
	return out, nil
}

func normalizeAWSList(values []string, checkService bool) ([]string, error) {
	if len(values) == 0 {
		return nil, fmt.Errorf("must not be empty")
	}
	cleaned := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || value == "*" {
			return nil, fmt.Errorf("must not contain empty or wildcard entries")
		}
		if checkService && !awsfreshness.SupportsServiceKind(value) {
			return nil, fmt.Errorf("unsupported service_kind %q", value)
		}
		cleaned = append(cleaned, value)
	}
	return cleaned, nil
}

func isAWSAccountID(value string) bool {
	if len(value) != 12 {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}

func awsTargetAuthorized(target awsfreshness.Target, scopes []awsTargetScope) bool {
	for _, candidate := range scopes {
		if candidate.AccountID != target.AccountID {
			continue
		}
		if !slices.Contains(candidate.AllowedRegions, target.Region) {
			continue
		}
		if !slices.Contains(candidate.AllowedServices, target.ServiceKind) {
			continue
		}
		return true
	}
	return false
}

func parseAWSComponentTargetScopes(componentConfig json.RawMessage) ([]awsTargetScope, error) {
	trimmed := bytes.TrimSpace(componentConfig)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, fmt.Errorf("empty component config")
	}
	var block struct {
		TargetScopes []struct {
			AccountID       *string   `json:"account_id"`
			AllowedRegions  *[]string `json:"allowed_regions"`
			AllowedServices *[]string `json:"allowed_services"`
		} `json:"target_scopes"`
	}
	if err := json.Unmarshal(trimmed, &block); err != nil || len(block.TargetScopes) == 0 {
		return nil, fmt.Errorf("target_scopes must be a non-empty list")
	}
	out := make([]awsTargetScope, 0, len(block.TargetScopes))
	for _, entry := range block.TargetScopes {
		if entry.AccountID == nil || !isAWSAccountID(strings.TrimSpace(*entry.AccountID)) {
			return nil, fmt.Errorf("invalid account_id")
		}
		regions, err := normalizeComponentLowerList(entry.AllowedRegions)
		if err != nil {
			return nil, err
		}
		services, err := normalizeComponentLowerList(entry.AllowedServices)
		if err != nil {
			return nil, err
		}
		out = append(out, awsTargetScope{
			AccountID:       strings.TrimSpace(*entry.AccountID),
			AllowedRegions:  regions,
			AllowedServices: services,
		})
	}
	return out, nil
}

func normalizeComponentLowerList(values *[]string) ([]string, error) {
	if values == nil || len(*values) == 0 {
		return nil, fmt.Errorf("list must not be empty")
	}
	cleaned := make([]string, 0, len(*values))
	for _, value := range *values {
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "" || value == "*" {
			return nil, fmt.Errorf("invalid list entry")
		}
		cleaned = append(cleaned, value)
	}
	return cleaned, nil
}

func matchAWSComponentTarget(target awsfreshness.Target, scopes []awsTargetScope) (int, bool) {
	account := strings.TrimSpace(target.AccountID)
	region := strings.ToLower(strings.TrimSpace(target.Region))
	service := strings.ToLower(strings.TrimSpace(target.ServiceKind))
	width, matched := 0, false
	for _, entry := range scopes {
		if entry.AccountID != account || !slices.Contains(entry.AllowedServices, service) {
			continue
		}
		if region != awsfreshness.GlobalRegion && !slices.Contains(entry.AllowedRegions, region) {
			continue
		}
		if !matched || len(entry.AllowedServices) < width {
			width, matched = len(entry.AllowedServices), true
		}
	}
	return width, matched
}

func planAWSWebhook(
	ctx context.Context,
	stored awsfreshness.StoredTrigger,
	instances []workflow.CollectorInstance,
	observedAt time.Time,
	coalesceWindow time.Duration,
	componentMinInterval time.Duration,
) (plannedWebhookRun, bool, error) {
	target := stored.Target()
	ordered := sortedInstances(instances)

	for _, instance := range ordered {
		if !inTreeSchedulable(instance, scope.CollectorAWS) {
			continue
		}
		scopes, err := parseAWSTargetScopes(instance.Configuration)
		if err != nil || !awsTargetAuthorized(target, scopes) {
			continue
		}
		planKey := freshnessPlanKey(observedAt, coalesceWindow, "aws:"+stored.FreshnessKey)
		plan, err := buildInTreeAWSPlan(instance, target, observedAt, planKey)
		if err != nil {
			return plannedWebhookRun{}, false, err
		}
		return plan, true, nil
	}

	var best *workflow.CollectorInstance
	bestWidth := 0
	for i := range ordered {
		instance := &ordered[i]
		if !componentSchedulable(*instance, scope.CollectorAWS) {
			continue
		}
		cfg, ok, err := activation.ParseConfig(instance.Configuration)
		if err != nil || !ok || cfg.Host == nil {
			continue
		}
		host := cfg.Host.Normalized()
		if host.SourceSystem != string(scope.CollectorAWS) || !awsHostScopeIDPattern.MatchString(host.Scope.ID) {
			continue
		}
		if strings.Split(host.Scope.ID, ":")[1] != target.AccountID {
			continue
		}
		scopes, err := parseAWSComponentTargetScopes(cfg.ComponentConfig)
		if err != nil {
			continue
		}
		width, matched := matchAWSComponentTarget(target, scopes)
		if !matched {
			continue
		}
		if best == nil || width < bestWidth || (width == bestWidth && instance.InstanceID < best.InstanceID) {
			best, bestWidth = instance, width
		}
	}
	if best == nil {
		return plannedWebhookRun{}, false, nil
	}
	// Component activations scan the whole activation, not one EventBridge
	// target, so bucket the plan key per instance over componentMinInterval
	// (default 1h) with deterministic per-instance phase staggering (#12470).
	phase := time.Duration(0)
	if !best.Bootstrap {
		phase = schedule.InstancePhaseOffset(best.InstanceID, componentMinInterval, coalesceWindow)
	}
	componentPlanKey := schedule.DerivedTargetPlanKeyWithPhase(
		"freshness",
		observedAt,
		componentMinInterval,
		phase,
		schedule.PlanningModeRotating,
	)
	run, items, err := extension.WorkPlanner{}.PlanComponentExtensionWork(ctx, extension.PlanRequest{
		Instance:    normalizedPlanInstance(*best, observedAt),
		ObservedAt:  observedAt,
		PlanKey:     componentPlanKey,
		TriggerKind: workflow.TriggerKindWebhook,
	})
	if err != nil {
		return plannedWebhookRun{}, false, err
	}
	return plannedWebhookRun{run: run, items: items}, true, nil
}

func buildInTreeAWSPlan(
	instance workflow.CollectorInstance,
	target awsfreshness.Target,
	observedAt time.Time,
	planKey string,
) (plannedWebhookRun, error) {
	instanceID := strings.TrimSpace(instance.InstanceID)
	runID := fmt.Sprintf("%s:%s:%s:%s", scope.CollectorAWS, instanceID, workflow.TriggerKindWebhook, planKey)
	scopeID := target.ScopeID()
	acceptanceUnitID, err := target.AcceptanceUnitID()
	if err != nil {
		return plannedWebhookRun{}, err
	}
	scopeSetBytes, err := json.Marshal(struct {
		CollectorInstanceID string `json:"collector_instance_id"`
		Targets             []struct {
			AccountID   string `json:"account_id"`
			Region      string `json:"region"`
			ServiceKind string `json:"service_kind"`
			ScopeID     string `json:"scope_id"`
		} `json:"targets"`
	}{
		CollectorInstanceID: instanceID,
		Targets: []struct {
			AccountID   string `json:"account_id"`
			Region      string `json:"region"`
			ServiceKind string `json:"service_kind"`
			ScopeID     string `json:"scope_id"`
		}{
			{
				AccountID:   target.AccountID,
				Region:      target.Region,
				ServiceKind: target.ServiceKind,
				ScopeID:     scopeID,
			},
		},
	})
	if err != nil {
		return plannedWebhookRun{}, err
	}
	generationID := "aws_freshness:" + facts.StableID("AWSFreshnessWorkflowGeneration", map[string]any{
		"instance_id": instanceID,
		"plan_key":    planKey,
		"scope_id":    scopeID,
	})
	run := workflow.Run{
		RunID:              runID,
		TriggerKind:        workflow.TriggerKindWebhook,
		Status:             workflow.RunStatusCollectionPending,
		RequestedScopeSet:  string(scopeSetBytes),
		RequestedCollector: string(scope.CollectorAWS),
		CreatedAt:          observedAt,
		UpdatedAt:          observedAt,
	}
	item := workflow.WorkItem{
		WorkItemID:          fmt.Sprintf("%s:%s:%s", scope.CollectorAWS, instanceID, generationID),
		RunID:               runID,
		CollectorKind:       scope.CollectorAWS,
		CollectorInstanceID: instanceID,
		SourceSystem:        string(scope.CollectorAWS),
		ScopeID:             scopeID,
		AcceptanceUnitID:    acceptanceUnitID,
		SourceRunID:         generationID,
		GenerationID:        generationID,
		FairnessKey:         fmt.Sprintf("%s:%s:%s", scope.CollectorAWS, instanceID, target.AccountID),
		ClaimPriority:       WebhookClaimPriority,
		Status:              workflow.WorkItemStatusPending,
		CreatedAt:           observedAt,
		UpdatedAt:           observedAt,
	}
	if err := run.Validate(); err != nil {
		return plannedWebhookRun{}, err
	}
	if err := item.Validate(); err != nil {
		return plannedWebhookRun{}, err
	}
	return plannedWebhookRun{run: run, items: []workflow.WorkItem{item}}, nil
}
