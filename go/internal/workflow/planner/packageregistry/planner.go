// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package packageregistry

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"sort"
	"strings"
	"time"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/runtime/schedule"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/component/activation"
	derivedplanner "github.com/eshu-hq/eshu/go/internal/workflow/planner"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

const (
	defaultDerivedPackageTargets = 100
	maxDerivedPackageTargets     = 5000
	defaultDerivedPackageLimit   = 1
	defaultDerivedVersionLimit   = 200
)

// OwnedPackageTargetReader reads one hash-slot page of owned-package
// dependency targets from core PostgreSQL fact projections.
type OwnedPackageTargetReader interface {
	ListOwnedPackageDependencyTargets(
		ctx context.Context,
		filter workflow.OwnedPackageDependencyTargetFilter,
	) (workflow.OwnedPackageDependencyTargetPage, error)
}

// DerivationConfiguration controls owned-package target derivation for a
// package_registry collector instance.
type DerivationConfiguration struct {
	Enabled      bool     `json:"enabled"`
	Ecosystems   []string `json:"ecosystems"`
	PlanningMode string   `json:"planning_mode"`
	TargetLimit  int      `json:"target_limit"`
	PackageLimit int      `json:"package_limit"`
	VersionLimit int      `json:"version_limit"`
}

// Planner implements derivedplanner.FamilyPlanner for package_registry
// owned-package derivation over workflow.v1.
type Planner struct {
	OwnedPackageTargetReader OwnedPackageTargetReader
	Logger                   *slog.Logger
}

var _ derivedplanner.FamilyPlanner = (*Planner)(nil)

// CollectorKind returns scope.CollectorPackageRegistry.
func (p *Planner) CollectorKind() scope.CollectorKind {
	return scope.CollectorPackageRegistry
}

// Plan derives owned-package targets for a package_registry instance with
// derive_from_owned_packages.enabled == true. Component activations and
// static-only instances return nil, nil without reading Postgres.
func (p *Planner) Plan(ctx context.Context, input derivedplanner.PlanInput) ([]derivedplanner.PlannedRun, error) {
	instance := input.Instance
	if activation.IsConfiguration(instance.Configuration) {
		return nil, nil
	}
	cfg, err := parseRuntimeConfiguration(instance.Configuration)
	if err != nil {
		return nil, fmt.Errorf("plan package registry derived targets for %q: %w", instance.InstanceID, err)
	}
	if !cfg.DeriveFromOwnedPackages.Enabled {
		return nil, nil
	}
	if p.OwnedPackageTargetReader == nil {
		return nil, fmt.Errorf("owned package target reader is required for package_registry instance %q", instance.InstanceID)
	}

	reconcileInterval := input.ReconcileInterval
	if reconcileInterval <= 0 {
		reconcileInterval = schedule.DefaultReconcileInterval
	}
	interval, err := derivedplanner.ResolveScanInterval(instance.Configuration, reconcileInterval)
	if err != nil {
		return nil, fmt.Errorf("read scan interval for %q: %w", instance.InstanceID, err)
	}
	observedAt := input.ObservedAt.UTC()
	phase := schedule.InstancePhaseOffset(instance.InstanceID, interval, reconcileInterval)
	derivation := cfg.DeriveFromOwnedPackages
	targetLimit := derivedTargetLimit(derivation.TargetLimit)
	ecosystems := derivationEcosystems(derivation.Ecosystems)

	page, err := p.OwnedPackageTargetReader.ListOwnedPackageDependencyTargets(ctx, workflow.OwnedPackageDependencyTargetFilter{
		Ecosystems:                  schedule.SortedStringSetValues(ecosystems),
		Limit:                       schedule.DerivedTargetReadLimit(targetLimit),
		TargetLimit:                 schedule.DerivedTargetSlotLimitForMode(derivation.PlanningMode, targetLimit),
		RotationBucket:              schedule.DerivedTargetRotationBucketForModeWithPhase(derivation.PlanningMode, observedAt, interval, phase),
		ExpandPackageManagerAliases: true,
	})
	if err != nil {
		return nil, fmt.Errorf("load package registry derived targets for %q: %w", instance.InstanceID, err)
	}

	derived, skipped := deriveTargets(cfg.Targets, derivation, ecosystems, targetLimit, page.Targets, page.Window)
	if len(derived) == 0 {
		return nil, nil
	}

	planKey := packageRegistryPlanKey(instance, observedAt, interval, phase, derivation.PlanningMode)
	runID := derivedPackageRegistryRunID(instance, planKey)
	run := workflow.Run{
		RunID:              runID,
		TriggerKind:        packageRegistryTriggerKind(instance),
		Status:             workflow.RunStatusCollectionPending,
		RequestedScopeSet:  requestedScopeSet(instance, derived, skipped),
		RequestedCollector: string(scope.CollectorPackageRegistry),
		CreatedAt:          observedAt,
		UpdatedAt:          observedAt,
	}
	items := make([]workflow.WorkItem, 0, len(derived))
	for ordinal, target := range derived {
		item, err := buildWorkItem(instance, target, runID, planKey, observedAt, ordinal)
		if err != nil {
			return nil, fmt.Errorf("build package registry work item for %q: %w", instance.InstanceID, err)
		}
		items = append(items, item)
	}
	return []derivedplanner.PlannedRun{{
		Run:   run,
		Items: items,
		OnAdmitted: func(cbCtx context.Context, outcome derivedplanner.AdmissionOutcome) error {
			if p.Logger != nil && outcome.InsertedWorkItems > 0 {
				p.Logger.InfoContext(cbCtx, "derived planner admitted package_registry owned-package run",
					"collector_instance_id", instance.InstanceID,
					"plan_key", planKey,
					"slot", page.Window.Slot,
					"slot_count", page.Window.SlotCount,
					"total_targets", page.Window.TotalTargets,
					"planned_work_items", len(items),
					"enqueued_work_items", outcome.InsertedWorkItems,
				)
			}
			return nil
		},
	}}, nil
}

type runtimeConfiguration struct {
	Targets                 []staticTarget          `json:"targets"`
	DeriveFromOwnedPackages DerivationConfiguration `json:"derive_from_owned_packages"`
}

type staticTarget struct {
	ScopeID   string   `json:"scope_id"`
	Ecosystem string   `json:"ecosystem"`
	Registry  string   `json:"registry"`
	Packages  []string `json:"packages"`
}

type derivedTarget struct {
	Provider     string
	Ecosystem    string
	Registry     string
	ScopeID      string
	Namespace    string
	PackageName  string
	PackageLimit int
	VersionLimit int
	SourceURI    string
	MetadataURL  string
}

func parseRuntimeConfiguration(raw string) (runtimeConfiguration, error) {
	if err := workflow.ValidatePackageRegistryCollectorConfiguration(raw); err != nil {
		return runtimeConfiguration{}, fmt.Errorf("validate package registry configuration: %w", err)
	}
	var decoded runtimeConfiguration
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return runtimeConfiguration{}, fmt.Errorf("decode package registry configuration: %w", err)
	}
	return decoded, nil
}

func deriveTargets(
	staticTargets []staticTarget,
	derivation DerivationConfiguration,
	ecosystems map[string]struct{},
	limit int,
	owned []workflow.OwnedPackageDependencyTarget,
	window workflow.OwnedPackageDependencyTargetWindow,
) ([]derivedTarget, []schedule.DerivedTargetSkipEvidence) {
	packageLimit := derivation.PackageLimit
	if packageLimit <= 0 {
		packageLimit = defaultDerivedPackageLimit
	}
	versionLimit := derivation.VersionLimit
	if versionLimit <= 0 {
		versionLimit = defaultDerivedVersionLimit
	}
	seen := make(map[string]struct{}, len(staticTargets)+len(owned))
	for _, st := range staticTargets {
		if id := strings.TrimSpace(st.ScopeID); id != "" {
			seen[id] = struct{}{}
		}
		// Static targets may declare a custom scope_id (such as
		// "package-registry://npm/npm/lodash") alongside packages:["lodash"].
		// Mark each normalized owned-package ID so hybrid instances never
		// double-plan a package already covered by TargetPlanner.
		for _, pkg := range st.Packages {
			if derived, ok := targetForOwnedPackage(workflow.OwnedPackageDependencyTarget{
				Ecosystem:   vulnconfig.CanonicalOwnedPackageEcosystem(st.Ecosystem),
				PackageName: pkg,
			}, packageLimit, versionLimit); ok {
				seen[derived.ScopeID] = struct{}{}
			}
		}
	}
	out := make([]derivedTarget, 0, min(limit, len(owned)))
	skipped := 0
	for _, target := range owned {
		target.Ecosystem = vulnconfig.CanonicalOwnedPackageEcosystem(target.Ecosystem)
		if !schedule.StringSetContains(ecosystems, target.Ecosystem) {
			continue
		}
		derived, ok := targetForOwnedPackage(target, packageLimit, versionLimit)
		if !ok {
			continue
		}
		if _, exists := seen[derived.ScopeID]; exists {
			continue
		}
		seen[derived.ScopeID] = struct{}{}
		if len(out) >= limit {
			skipped++
			continue
		}
		out = append(out, derived)
	}
	skipped += int(window.UnreadTargets())
	evidence := schedule.DerivedTargetBudgetSkipEvidence(
		string(scope.CollectorPackageRegistry),
		limit,
		len(out),
		skipped,
		schedule.SortedStringSetValues(ecosystems),
		nil,
	)
	return out, evidence
}

func derivedTargetLimit(raw int) int {
	limit := schedule.DerivationLimit(raw, defaultDerivedPackageTargets)
	if limit > maxDerivedPackageTargets {
		return maxDerivedPackageTargets
	}
	return limit
}

func derivationEcosystems(values []string) map[string]struct{} {
	out := map[string]struct{}{}
	source := values
	if len(source) == 0 {
		source = []string{"npm"}
	}
	for _, value := range source {
		ecosystem := packageidentity.NormalizeEcosystem(packageidentity.Ecosystem(value))
		if ecosystem == "" {
			continue
		}
		if ecosystem == packageidentity.EcosystemGoModule {
			out["go"] = struct{}{}
			continue
		}
		out[string(ecosystem)] = struct{}{}
	}
	return out
}

type ecosystemTargetSpec struct {
	ecosystem   packageidentity.Ecosystem
	provider    string
	registry    string
	metadataURL func(packageidentity.Identity) string
}

func ecosystemSpec(raw string) (ecosystemTargetSpec, bool) {
	ecosystem := packageidentity.NormalizeEcosystem(packageidentity.Ecosystem(raw))
	switch ecosystem {
	case packageidentity.EcosystemNPM:
		return ecosystemTargetSpec{
			ecosystem: packageidentity.EcosystemNPM,
			provider:  "npm",
			registry:  "https://registry.npmjs.org",
			metadataURL: func(identity packageidentity.Identity) string {
				return "https://registry.npmjs.org/" + url.PathEscape(identity.NormalizedName)
			},
		}, true
	case packageidentity.EcosystemPyPI:
		return ecosystemTargetSpec{
			ecosystem: packageidentity.EcosystemPyPI,
			provider:  "pypi",
			registry:  "https://pypi.org/pypi",
			metadataURL: func(identity packageidentity.Identity) string {
				return "https://pypi.org/pypi/" + url.PathEscape(identity.NormalizedName) + "/json"
			},
		}, true
	case packageidentity.EcosystemGoModule:
		return ecosystemTargetSpec{ecosystem: ecosystem, provider: "go", registry: "https://proxy.golang.org"}, true
	case packageidentity.EcosystemMaven:
		return ecosystemTargetSpec{ecosystem: ecosystem, provider: "maven", registry: "https://repo.maven.apache.org/maven2"}, true
	case packageidentity.EcosystemNuGet:
		return ecosystemTargetSpec{ecosystem: ecosystem, provider: "nuget", registry: "https://api.nuget.org/v3/index.json"}, true
	case packageidentity.EcosystemComposer:
		return ecosystemTargetSpec{ecosystem: ecosystem, provider: "packagist", registry: "https://repo.packagist.org"}, true
	case packageidentity.EcosystemRubyGems:
		return ecosystemTargetSpec{ecosystem: ecosystem, provider: "rubygems", registry: "https://rubygems.org"}, true
	case packageidentity.EcosystemCargo:
		return ecosystemTargetSpec{ecosystem: ecosystem, provider: "crates.io", registry: "https://crates.io"}, true
	default:
		return ecosystemTargetSpec{}, false
	}
}

func targetForOwnedPackage(
	target workflow.OwnedPackageDependencyTarget,
	packageLimit int,
	versionLimit int,
) (derivedTarget, bool) {
	spec, ok := ecosystemSpec(target.Ecosystem)
	if !ok {
		return derivedTarget{}, false
	}
	rawName := strings.TrimSpace(target.PackageName)
	namespace := ""
	if spec.ecosystem == packageidentity.EcosystemMaven {
		if ns, name, hasColon := strings.Cut(rawName, ":"); hasColon {
			namespace = strings.TrimSpace(ns)
			rawName = strings.TrimSpace(name)
		}
	}
	identity, err := packageidentity.Normalize(packageidentity.RawIdentity{
		Ecosystem: spec.ecosystem,
		Registry:  spec.registry,
		RawName:   rawName,
		Namespace: namespace,
	})
	if err != nil {
		return derivedTarget{}, false
	}
	metadataURL := ""
	if spec.metadataURL != nil {
		metadataURL = spec.metadataURL(identity)
	}
	return derivedTarget{
		Provider:     spec.provider,
		Ecosystem:    string(spec.ecosystem),
		Registry:     spec.registry,
		ScopeID:      identity.PackageID,
		Namespace:    identity.Namespace,
		PackageName:  identity.NormalizedName,
		PackageLimit: packageLimit,
		VersionLimit: versionLimit,
		SourceURI:    schedule.FirstNonBlank(metadataURL, identity.PackageID),
		MetadataURL:  metadataURL,
	}, true
}

func packageRegistryPlanKey(
	instance workflow.CollectorInstance,
	observedAt time.Time,
	interval, phase time.Duration,
	planningMode string,
) string {
	if instance.Bootstrap {
		return "bootstrap"
	}
	prefix := strings.TrimSpace(string(instance.Mode))
	if prefix == "" {
		prefix = "schedule"
	}
	return schedule.DerivedTargetPlanKeyWithPhase(prefix, observedAt, interval, phase, planningMode)
}

func packageRegistryTriggerKind(instance workflow.CollectorInstance) workflow.TriggerKind {
	if instance.Bootstrap {
		return workflow.TriggerKindBootstrap
	}
	return workflow.TriggerKindSchedule
}

func derivedPackageRegistryRunID(instance workflow.CollectorInstance, planKey string) string {
	return fmt.Sprintf(
		"%s:%s:%s:derived:%s",
		scope.CollectorPackageRegistry,
		strings.TrimSpace(instance.InstanceID),
		packageRegistryTriggerKind(instance),
		strings.TrimSpace(planKey),
	)
}

func requestedScopeSet(
	instance workflow.CollectorInstance,
	targets []derivedTarget,
	skipped []schedule.DerivedTargetSkipEvidence,
) string {
	type requestedTarget struct {
		ScopeID     string `json:"scope_id"`
		Provider    string `json:"provider"`
		Ecosystem   string `json:"ecosystem"`
		Registry    string `json:"registry"`
		PackageName string `json:"package_name,omitempty"`
		Derived     bool   `json:"derived"`
		TargetClass string `json:"target_class"`
	}
	payload := struct {
		CollectorInstanceID string                               `json:"collector_instance_id"`
		Targets             []requestedTarget                    `json:"targets"`
		SkippedTargets      []schedule.DerivedTargetSkipEvidence `json:"skipped_targets,omitempty"`
	}{
		CollectorInstanceID: strings.TrimSpace(instance.InstanceID),
		Targets:             make([]requestedTarget, 0, len(targets)),
		SkippedTargets:      skipped,
	}
	for _, target := range targets {
		payload.Targets = append(payload.Targets, requestedTarget{
			ScopeID:     target.ScopeID,
			Provider:    target.Provider,
			Ecosystem:   target.Ecosystem,
			Registry:    target.Registry,
			PackageName: target.PackageName,
			Derived:     true,
			TargetClass: schedule.TargetClassOwnedPackage,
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

func buildWorkItem(
	instance workflow.CollectorInstance,
	target derivedTarget,
	runID string,
	planKey string,
	observedAt time.Time,
	ordinal int,
) (workflow.WorkItem, error) {
	scopeID := strings.TrimSpace(target.ScopeID)
	createdAt := schedule.TargetCreatedAt(observedAt, ordinal)
	generationID := "package_registry:" + facts.StableID("PackageRegistryWorkflowGeneration", map[string]any{
		"instance_id": strings.TrimSpace(instance.InstanceID),
		"plan_key":    strings.TrimSpace(planKey),
		"scope_id":    scopeID,
	})
	item := workflow.WorkItem{
		WorkItemID:          fmt.Sprintf("%s:%s:%s", scope.CollectorPackageRegistry, instance.InstanceID, generationID),
		RunID:               runID,
		CollectorKind:       scope.CollectorPackageRegistry,
		CollectorInstanceID: strings.TrimSpace(instance.InstanceID),
		SourceSystem:        string(scope.CollectorPackageRegistry),
		ScopeID:             scopeID,
		AcceptanceUnitID:    scopeID,
		SourceRunID:         generationID,
		GenerationID:        generationID,
		FairnessKey:         fmt.Sprintf("%s:%s:%s", scope.CollectorPackageRegistry, strings.TrimSpace(instance.InstanceID), strings.TrimSpace(target.Ecosystem)),
		ClaimPriority:       schedule.TargetClassRank(schedule.TargetClassOwnedPackage),
		ClaimEcosystem:      strings.TrimSpace(target.Ecosystem),
		Status:              workflow.WorkItemStatusPending,
		CreatedAt:           createdAt,
		UpdatedAt:           createdAt,
	}
	if err := item.Validate(); err != nil {
		return workflow.WorkItem{}, fmt.Errorf("validate package registry work item: %w", err)
	}
	return item, nil
}
