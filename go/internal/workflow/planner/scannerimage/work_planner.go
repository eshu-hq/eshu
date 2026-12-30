// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannerimage

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	scannercomponent "github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/runtime/schedule"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/planner/contract"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

// WorkPlanner plans deterministic workflow runs and scanner image targets from
// bounded canonical running-image discovery pages.
type WorkPlanner struct{}

type scannerWorkerTargetMetadata struct {
	ScopeID    string
	TargetKind scannercomponent.TargetKind
}

// DerivedImagePlanRequest carries one bounded, protected discovery page. The
// page is a planning input; durable admission rechecks source authority.
type DerivedImagePlanRequest struct {
	Instance               workflow.CollectorInstance
	ObservedAt             time.Time
	PlanKey                string
	AuthorizationNamespace vulnconfig.ScannerAuthorizationNamespace
	TenantID               string
	WorkspaceID            string
	SubjectClass           string
	PolicyRevisionHash     string
	Candidates             []vulnconfig.RunningImageObservationCandidate
}

// PlanDerivedImageWork groups the page by immutable image and authorization
// boundary, preserving every distinct canonical source binding for admission.
// Candidates that cannot form a valid target skip with a recorded reason
// instead of failing the page, so one malformed candidate cannot stall the
// durable discovery cursor; admission rechecks every admitted binding.
func (p WorkPlanner) PlanDerivedImageWork(
	_ context.Context, request DerivedImagePlanRequest,
) (workflow.Run, []workflow.WorkItem, []vulnconfig.ScannerImageTarget, []schedule.DerivedTargetSkipEvidence, error) {
	empty := func(err error) (workflow.Run, []workflow.WorkItem, []vulnconfig.ScannerImageTarget, []schedule.DerivedTargetSkipEvidence, error) {
		return workflow.Run{}, nil, nil, nil, err
	}
	if err := validateDerivedImagePlanRequest(request); err != nil {
		return empty(err)
	}
	if len(request.Candidates) > 256 {
		return empty(fmt.Errorf("scanner image discovery page exceeds 256 candidates"))
	}
	var config struct {
		Analyzer                string `json:"analyzer"`
		DeriveFromRunningImages bool   `json:"derive_from_running_images"`
	}
	if err := json.Unmarshal([]byte(request.Instance.Configuration), &config); err != nil {
		return empty(fmt.Errorf("scanner image discovery configuration: %w", err))
	}
	if !config.DeriveFromRunningImages || config.Analyzer != string(scannercomponent.AnalyzerImageUnpacking) {
		return empty(fmt.Errorf("scanner image discovery requires enabled instance opt-in"))
	}
	observedAt := request.ObservedAt.UTC()
	run := workflow.Run{
		RunID:              scannerWorkerRunID(request.Instance, request.PlanKey),
		TriggerKind:        scannerWorkerTriggerKind(request.Instance),
		Status:             workflow.RunStatusCollectionPending,
		RequestedCollector: string(request.Instance.CollectorKind),
		CreatedAt:          observedAt,
		UpdatedAt:          observedAt,
	}
	skippedCounts := map[string]map[string]int{}
	skippedPackages := map[string][]schedule.DerivedTargetSkippedPackage{}
	skippedSources := map[string]struct{}{}
	targets := make([]vulnconfig.ScannerImageTarget, 0, len(request.Candidates))
	indices := make(map[string]int, len(request.Candidates))
	for _, candidate := range request.Candidates {
		if candidate.ManifestDigest == "" || candidate.RuntimeDigest == "" {
			schedule.RecordDerivedTargetSkip(skippedCounts, skippedPackages,
				schedule.DerivedTargetSkipReasonMissingDigest, candidate.AuthorizationDomain, nil)
			skippedSources[candidate.ProducerInstanceID] = struct{}{}
			continue
		}
		target := vulnconfig.ScannerImageTarget{
			AuthorizationNamespace: request.AuthorizationNamespace,
			TenantID:               request.TenantID,
			WorkspaceID:            request.WorkspaceID,
			SubjectClass:           request.SubjectClass,
			PolicyRevisionHash:     request.PolicyRevisionHash,
			AuthorizationDomain:    candidate.AuthorizationDomain,
			ManifestDigest:         candidate.ManifestDigest,
			Sources: []vulnconfig.ScannerImageSourceBinding{{
				SourceObservationID:       candidate.ObservationID,
				SourceCollectorInstanceID: candidate.ProducerInstanceID,
				SourceScopeID:             candidate.SourceScopeID,
				SourceGenerationID:        candidate.SourceGenerationID,
				Registry:                  candidate.Registry,
				Repository:                candidate.Repository,
				RuntimeDigest:             candidate.RuntimeDigest,
				RuntimeDigestKind:         vulnconfig.ScannerRuntimeDigestKind(candidate.RuntimeDigestKind),
				RuntimeImageReference:     candidate.RuntimeImageReference,
				ManifestVerificationID:    candidate.ManifestVerificationID,
			}},
		}
		target.ScanTargetID = vulnconfig.ScannerImageTargetScopeID(target)
		if i, exists := indices[target.ScanTargetID]; exists {
			targets[i].Sources = append(targets[i].Sources, target.Sources[0])
			continue
		}
		indices[target.ScanTargetID] = len(targets)
		targets = append(targets, target)
	}
	items := make([]workflow.WorkItem, 0, len(targets))
	metadataTargets := make([]scannerWorkerTargetMetadata, 0, len(targets))
	kept := targets[:0]
	for i := range targets {
		target := &targets[i]
		metadata := scannerWorkerTargetMetadata{
			ScopeID:    target.ScanTargetID,
			TargetKind: scannercomponent.TargetImage,
		}
		item, err := scannerWorkerWorkItem(request.Instance, scannercomponent.AnalyzerImageUnpacking,
			metadata, run.RunID, request.PlanKey, observedAt)
		if err != nil {
			return empty(err)
		}
		item.TenantID, item.WorkspaceID = target.TenantID, target.WorkspaceID
		item.SubjectClass, item.PolicyRevisionHash = target.SubjectClass, target.PolicyRevisionHash
		target.WorkItemID = item.WorkItemID
		if err := target.Validate(); err != nil {
			schedule.RecordDerivedTargetSkip(skippedCounts, skippedPackages,
				schedule.DerivedTargetSkipReasonInvalidCandidate, target.AuthorizationDomain, nil)
			for _, source := range target.Sources {
				skippedSources[source.SourceCollectorInstanceID] = struct{}{}
			}
			continue
		}
		items = append(items, item)
		metadataTargets = append(metadataTargets, metadata)
		kept = append(kept, *target)
	}
	targets = kept
	run.RequestedScopeSet = scannerWorkerRequestedScopeSet(request.Instance,
		scannercomponent.AnalyzerImageUnpacking, metadataTargets)
	sources := make([]string, 0, len(skippedSources))
	for source := range skippedSources {
		if source != "" {
			sources = append(sources, source)
		}
	}
	sort.Strings(sources)
	skipped := schedule.DerivedTargetSkipEvidenceByReasonForClass(
		string(request.Instance.CollectorKind), schedule.TargetClassDerivedImage,
		"running_image", len(request.Candidates), len(targets), skippedCounts, sources, skippedPackages)
	return run, items, targets, skipped, nil
}

func validateDerivedImagePlanRequest(request DerivedImagePlanRequest) error {
	if err := request.Instance.Validate(); err != nil {
		return fmt.Errorf("scanner-worker plan request: %w", err)
	}
	if request.Instance.CollectorKind != scope.CollectorScannerWorker {
		return fmt.Errorf("scanner-worker planner requires collector_kind %q", scope.CollectorScannerWorker)
	}
	if !request.Instance.Enabled {
		return fmt.Errorf("scanner-worker planner requires enabled collector instance")
	}
	if !request.Instance.ClaimsEnabled {
		return fmt.Errorf("scanner-worker planner requires claim-enabled collector instance")
	}
	if request.ObservedAt.IsZero() {
		return fmt.Errorf("scanner-worker planner observed_at must not be zero")
	}
	if err := contract.ValidateSafePlanKey("scanner-worker planner", request.PlanKey); err != nil {
		return fmt.Errorf("scanner-worker planner plan_key: %w", err)
	}
	return nil
}

func scannerWorkerRunID(instance workflow.CollectorInstance, planKey string) string {
	return fmt.Sprintf(
		"%s:%s:%s:%s",
		scope.CollectorScannerWorker,
		strings.TrimSpace(instance.InstanceID),
		scannerWorkerTriggerKind(instance),
		strings.TrimSpace(planKey),
	)
}

func scannerWorkerTriggerKind(instance workflow.CollectorInstance) workflow.TriggerKind {
	if instance.Bootstrap {
		return workflow.TriggerKindBootstrap
	}
	return workflow.TriggerKindSchedule
}

func scannerWorkerRequestedScopeSet(
	instance workflow.CollectorInstance,
	analyzer scannercomponent.AnalyzerKind,
	targets []scannerWorkerTargetMetadata,
) string {
	type requestedTarget struct {
		ScopeID    string `json:"scope_id"`
		TargetKind string `json:"target_kind"`
	}
	payload := struct {
		CollectorInstanceID string            `json:"collector_instance_id"`
		Analyzer            string            `json:"analyzer"`
		Targets             []requestedTarget `json:"targets"`
	}{
		CollectorInstanceID: strings.TrimSpace(instance.InstanceID),
		Analyzer:            string(analyzer),
		Targets:             make([]requestedTarget, 0, len(targets)),
	}
	for _, target := range targets {
		payload.Targets = append(payload.Targets, requestedTarget{
			ScopeID:    strings.TrimSpace(target.ScopeID),
			TargetKind: string(target.TargetKind),
		})
	}
	sort.Slice(payload.Targets, func(i, j int) bool {
		return payload.Targets[i].ScopeID < payload.Targets[j].ScopeID
	})
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

func scannerWorkerWorkItem(
	instance workflow.CollectorInstance,
	analyzer scannercomponent.AnalyzerKind,
	target scannerWorkerTargetMetadata,
	runID string,
	planKey string,
	observedAt time.Time,
) (workflow.WorkItem, error) {
	scopeID := strings.TrimSpace(target.ScopeID)
	instanceID := strings.TrimSpace(instance.InstanceID)
	generationID := "scanner_worker:" + facts.StableID("ScannerWorkerWorkflowGeneration", map[string]any{
		"analyzer":    string(analyzer),
		"instance_id": instanceID,
		"plan_key":    strings.TrimSpace(planKey),
		"scope_id":    scopeID,
	})
	item := workflow.WorkItem{
		WorkItemID:          fmt.Sprintf("%s:%s:%s", scope.CollectorScannerWorker, instanceID, generationID),
		RunID:               runID,
		CollectorKind:       scope.CollectorScannerWorker,
		CollectorInstanceID: instanceID,
		SourceSystem:        string(scope.CollectorScannerWorker),
		ScopeID:             scopeID,
		AcceptanceUnitID:    scopeID,
		SourceRunID:         generationID,
		GenerationID:        generationID,
		FairnessKey:         fmt.Sprintf("%s:%s:%s", scope.CollectorScannerWorker, instanceID, target.TargetKind),
		Status:              workflow.WorkItemStatusPending,
		CreatedAt:           observedAt.UTC(),
		UpdatedAt:           observedAt.UTC(),
	}
	if err := item.Validate(); err != nil {
		return workflow.WorkItem{}, fmt.Errorf("scanner-worker planner validate work item: %w", err)
	}
	return item, nil
}
