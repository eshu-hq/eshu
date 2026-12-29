// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intake

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	gcpscope "github.com/eshu-hq/eshu/go/internal/runtime/freshness/gcp"
	gcpfreshness "github.com/eshu-hq/eshu/go/internal/runtime/freshness/gcp/freshness"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

type gcpRuntimeConfig struct {
	LiveCollectionEnabled bool             `json:"live_collection_enabled"`
	Scopes                []gcpScopeConfig `json:"scopes"`
}

type gcpScopeConfig struct {
	ScopeID         string `json:"scope_id"`
	ParentScopeKind string `json:"parent_scope_kind"`
	ParentScopeID   string `json:"parent_scope_id"`
	AssetTypeFamily string `json:"asset_type_family"`
	ContentFamily   string `json:"content_family"`
	LocationBucket  string `json:"location_bucket"`
	CredentialRef   string `json:"credential_ref"`
	Enabled         bool   `json:"enabled"`
}

type gcpWebhookMatch struct {
	instance workflow.CollectorInstance
	scopes   []gcpScopeConfig
}

func parseGCPEnabledScopes(raw string) ([]gcpScopeConfig, error) {
	normalized := strings.TrimSpace(raw)
	if normalized == "" {
		normalized = "{}"
	}
	var decoded gcpRuntimeConfig
	if err := json.Unmarshal([]byte(normalized), &decoded); err != nil {
		return nil, err
	}
	if !decoded.LiveCollectionEnabled {
		return nil, fmt.Errorf("live_collection_enabled must be true")
	}
	out := make([]gcpScopeConfig, 0, len(decoded.Scopes))
	seen := make(map[string]struct{}, len(decoded.Scopes))
	for _, entry := range decoded.Scopes {
		if !entry.Enabled {
			continue
		}
		entry = normalizeGCPScope(entry)
		if !validGCPScope(entry) {
			return nil, fmt.Errorf("invalid gcp scope configuration")
		}
		if _, dup := seen[entry.ScopeID]; dup {
			return nil, fmt.Errorf("duplicate gcp scope_id %q", entry.ScopeID)
		}
		seen[entry.ScopeID] = struct{}{}
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ScopeID < out[j].ScopeID })
	if len(out) == 0 {
		return nil, fmt.Errorf("no enabled gcp scopes")
	}
	return out, nil
}

func normalizeGCPScope(entry gcpScopeConfig) gcpScopeConfig {
	entry.ScopeID = strings.TrimSpace(entry.ScopeID)
	entry.ParentScopeKind = strings.TrimSpace(entry.ParentScopeKind)
	entry.ParentScopeID = strings.TrimSpace(entry.ParentScopeID)
	entry.AssetTypeFamily = firstNonEmptyStr(strings.TrimSpace(entry.AssetTypeFamily), "mixed")
	entry.ContentFamily = firstNonEmptyStr(strings.TrimSpace(entry.ContentFamily), "resource")
	entry.LocationBucket = firstNonEmptyStr(strings.TrimSpace(entry.LocationBucket), "global")
	entry.CredentialRef = strings.TrimSpace(entry.CredentialRef)
	if entry.ScopeID == "" {
		entry.ScopeID = gcpscope.DeriveScopeID(
			gcpscope.ParentScopeKind(entry.ParentScopeKind),
			entry.ParentScopeID,
			entry.AssetTypeFamily,
			entry.ContentFamily,
			entry.LocationBucket,
		)
	}
	return entry
}

func validGCPScope(entry gcpScopeConfig) bool {
	if !gcpscope.ParentScopeKind(entry.ParentScopeKind).Valid() {
		return false
	}
	if entry.ParentScopeID == "" || strings.ContainsAny(entry.ParentScopeID, ":/?#") {
		return false
	}
	if entry.CredentialRef == "" || entry.ScopeID == "" {
		return false
	}
	for _, part := range []string{entry.AssetTypeFamily, entry.ContentFamily, entry.LocationBucket} {
		if part == "" || strings.ContainsAny(part, ":/?#") {
			return false
		}
	}
	return true
}

func firstNonEmptyStr(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func resolveGCPWebhookMatches(
	stored gcpfreshness.StoredTrigger,
	instances []workflow.CollectorInstance,
) []gcpWebhookMatch {
	target := stored.Target()
	assetFamily := gcpscope.AssetTypeFamily(target.AssetType)
	locationBucket := gcpscope.LocationBucket(target.Location)
	var matches []gcpWebhookMatch
	for _, instance := range sortedInstances(instances) {
		if !inTreeSchedulable(instance, scope.CollectorGCP) {
			continue
		}
		scopes, err := parseGCPEnabledScopes(instance.Configuration)
		if err != nil {
			continue
		}
		matched := make([]gcpScopeConfig, 0)
		for _, candidate := range scopes {
			if candidate.ParentScopeKind != string(target.ParentScopeKind) ||
				candidate.ParentScopeID != target.ParentScopeID ||
				candidate.AssetTypeFamily != assetFamily ||
				candidate.LocationBucket != locationBucket {
				continue
			}
			matched = append(matched, candidate)
		}
		if len(matched) > 0 {
			matches = append(matches, gcpWebhookMatch{instance: instance, scopes: matched})
		}
	}
	return matches
}

func gcpWebhookRunID(instanceID, planKey string) string {
	return fmt.Sprintf("%s:%s:%s:%s", scope.CollectorGCP, strings.TrimSpace(instanceID), workflow.TriggerKindWebhook, planKey)
}

func planGCPWebhookMatches(
	matches []gcpWebhookMatch,
	open *openRunIndex,
	observedAt time.Time,
	planKey string,
) ([]plannedWebhookRun, int, error) {
	plans := make([]plannedWebhookRun, 0, len(matches))
	coalesced := 0
	for _, match := range matches {
		instanceID := strings.TrimSpace(match.instance.InstanceID)
		runID := gcpWebhookRunID(instanceID, planKey)
		uncovered := make([]gcpScopeConfig, 0, len(match.scopes))
		for _, sc := range match.scopes {
			if open.hasOtherRunCoveringScope(scope.CollectorGCP, instanceID, sc.ScopeID, runID) {
				coalesced++
				continue
			}
			uncovered = append(uncovered, sc)
		}
		if len(uncovered) == 0 {
			continue
		}
		plan, err := buildGCPWebhookPlan(match.instance, uncovered, observedAt, planKey)
		if err != nil {
			return nil, coalesced, err
		}
		plans = append(plans, plan)
	}
	return plans, coalesced, nil
}

func buildGCPWebhookPlan(
	instance workflow.CollectorInstance,
	scopes []gcpScopeConfig,
	observedAt time.Time,
	planKey string,
) (plannedWebhookRun, error) {
	instanceID := strings.TrimSpace(instance.InstanceID)
	runID := gcpWebhookRunID(instanceID, planKey)
	type requestedTarget struct {
		ScopeID         string `json:"scope_id"`
		ParentScopeKind string `json:"parent_scope_kind"`
		ParentScopeID   string `json:"parent_scope_id"`
		AssetTypeFamily string `json:"asset_type_family"`
		ContentFamily   string `json:"content_family"`
		LocationBucket  string `json:"location_bucket"`
	}
	payload := struct {
		CollectorInstanceID string            `json:"collector_instance_id"`
		Targets             []requestedTarget `json:"targets"`
	}{
		CollectorInstanceID: instanceID,
		Targets:             make([]requestedTarget, 0, len(scopes)),
	}
	items := make([]workflow.WorkItem, 0, len(scopes))
	for _, target := range scopes {
		payload.Targets = append(payload.Targets, requestedTarget{
			ScopeID:         target.ScopeID,
			ParentScopeKind: target.ParentScopeKind,
			ParentScopeID:   target.ParentScopeID,
			AssetTypeFamily: target.AssetTypeFamily,
			ContentFamily:   target.ContentFamily,
			LocationBucket:  target.LocationBucket,
		})
		generationID := "gcp:" + facts.StableID("GCPWorkflowGeneration", map[string]any{
			"instance_id": instanceID,
			"plan_key":    planKey,
			"scope_id":    target.ScopeID,
		})
		item := workflow.WorkItem{
			WorkItemID:          fmt.Sprintf("%s:%s:%s", scope.CollectorGCP, instanceID, generationID),
			RunID:               runID,
			CollectorKind:       scope.CollectorGCP,
			CollectorInstanceID: instanceID,
			SourceSystem:        string(scope.CollectorGCP),
			ScopeID:             target.ScopeID,
			AcceptanceUnitID:    target.ScopeID,
			SourceRunID:         generationID,
			GenerationID:        generationID,
			FairnessKey:         fmt.Sprintf("%s:%s:%s", scope.CollectorGCP, instanceID, target.ScopeID),
			ClaimPriority:       WebhookClaimPriority,
			Status:              workflow.WorkItemStatusPending,
			CreatedAt:           observedAt,
			UpdatedAt:           observedAt,
		}
		if err := item.Validate(); err != nil {
			return plannedWebhookRun{}, err
		}
		items = append(items, item)
	}
	scopeSetBytes, err := json.Marshal(payload)
	if err != nil {
		return plannedWebhookRun{}, err
	}
	run := workflow.Run{
		RunID:              runID,
		TriggerKind:        workflow.TriggerKindWebhook,
		Status:             workflow.RunStatusCollectionPending,
		RequestedScopeSet:  string(scopeSetBytes),
		RequestedCollector: string(scope.CollectorGCP),
		CreatedAt:          observedAt,
		UpdatedAt:          observedAt,
	}
	if err := run.Validate(); err != nil {
		return plannedWebhookRun{}, err
	}
	return plannedWebhookRun{run: run, items: items}, nil
}
