// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannerimage

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	scannercomponent "github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	"github.com/eshu-hq/eshu/go/internal/runtime/schedule"
	"github.com/eshu-hq/eshu/go/internal/scope"
	pgscanner "github.com/eshu-hq/eshu/go/internal/storage/postgres/scannerimage"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/component/activation"
	derivedplanner "github.com/eshu-hq/eshu/go/internal/workflow/planner"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

const defaultDiscoveryPageLimit = 256

// DiscoveryMode selects whether and under which authority boundary derived
// running-image discovery runs.
type DiscoveryMode string

// Supported DiscoveryMode values selecting whether and under which authority
// boundary derived running-image discovery runs.
const (
	// ModeDisabled keeps derived running-image discovery off.
	ModeDisabled DiscoveryMode = "disabled"
	// ModeLocal authorizes sources against an explicit local scope allowlist.
	ModeLocal DiscoveryMode = "local"
	// ModeHosted authorizes sources against core hosted tenant/workspace grants.
	ModeHosted DiscoveryMode = "hosted"
)

// Policy configures core-owned running-image discovery and authority proof.
type Policy struct {
	Mode                DiscoveryMode
	Revision            int64
	LocalSourceScopeIDs []string
	TenantID            string
	WorkspaceID         string
	SubjectClass        string
	PolicyRevisionHash  string
	RolePolicyRevision  int64
	DatabaseIdentity    string
	PageLimit           int
}

// Validate checks policy coherence when discovery is enabled.
func (p Policy) Validate() error {
	switch p.Mode {
	case "", ModeDisabled:
		return nil
	case ModeLocal:
		if p.Revision <= 0 || p.RolePolicyRevision <= 0 || strings.TrimSpace(p.DatabaseIdentity) == "" {
			return fmt.Errorf("scanner image local discovery requires positive revision, role policy revision, and database identity")
		}
		if len(p.LocalSourceScopeIDs) == 0 || len(p.LocalSourceScopeIDs) > 1024 {
			return fmt.Errorf("scanner image local discovery requires 1..1024 local source scope IDs")
		}
		if strings.TrimSpace(p.TenantID) != "" || strings.TrimSpace(p.WorkspaceID) != "" ||
			strings.TrimSpace(p.SubjectClass) != "" || strings.TrimSpace(p.PolicyRevisionHash) != "" {
			return fmt.Errorf("scanner image local discovery must not carry hosted tenant boundary fields")
		}
		return nil
	case ModeHosted:
		if p.Revision <= 0 || p.RolePolicyRevision <= 0 || strings.TrimSpace(p.DatabaseIdentity) == "" {
			return fmt.Errorf("scanner image hosted discovery requires positive revision, role policy revision, and database identity")
		}
		if strings.TrimSpace(p.TenantID) == "" || strings.TrimSpace(p.WorkspaceID) == "" ||
			strings.TrimSpace(p.SubjectClass) == "" || strings.TrimSpace(p.PolicyRevisionHash) == "" {
			return fmt.Errorf("scanner image hosted discovery requires tenant_id, workspace_id, subject_class, and policy_revision_hash")
		}
		if len(p.LocalSourceScopeIDs) != 0 {
			return fmt.Errorf("scanner image hosted discovery must not carry local source scope IDs")
		}
		return nil
	default:
		return fmt.Errorf("unsupported scanner image discovery mode %q", p.Mode)
	}
}

// DiscoveryStore abstracts the core Postgres scannerimage store.
type DiscoveryStore interface {
	SyncInstanceAuthorityEpochs(
		ctx context.Context,
		rolePolicyRevision int64,
		databaseIdentity string,
		states []pgscanner.InstanceEpochState,
	) error
	ListPendingAttempts(
		ctx context.Context,
		scannerInstanceID string,
		limit int,
	) ([]pgscanner.PendingAttempt, error)
	RecordAttemptStatus(
		ctx context.Context,
		workItemID, status string,
		rolePolicyRevision int64,
		databaseIdentity string,
	) (bool, error)
	ListAuthorizedRunningImageObservationsPage(
		ctx context.Context,
		request vulnconfig.RunningImageDiscoveryRequest,
		authority pgscanner.InstanceAuthority,
	) (vulnconfig.RunningImageDiscoveryPage, error)
	PreparePage(
		ctx context.Context,
		run workflow.Run,
		items []workflow.WorkItem,
		targets []vulnconfig.ScannerImageTarget,
		request vulnconfig.RunningImageDiscoveryRequest,
		authority pgscanner.InstanceAuthority,
		expected, next vulnconfig.RunningImageDiscoveryCursor,
		isScopeOpen func(scanScopeID string) bool,
	) (pgscanner.PreparePageResult, error)
	AdvanceCursor(
		ctx context.Context,
		request vulnconfig.RunningImageDiscoveryRequest,
		expected, next vulnconfig.RunningImageDiscoveryCursor,
	) error
}

// ImageWorkPlanner converts one bounded discovery page into deterministic
// workflow rows and scanner image targets.
type ImageWorkPlanner interface {
	PlanDerivedImageWork(ctx context.Context, request DerivedImagePlanRequest) (
		workflow.Run, []workflow.WorkItem, []vulnconfig.ScannerImageTarget,
		[]schedule.DerivedTargetSkipEvidence, error,
	)
}

// Planner implements derivedplanner.FamilyPlanner for derived running-image
// scanner discovery over workflow.v1.
type Planner struct {
	Policy      Policy
	Store       DiscoveryStore
	RunStatus   RunStatusReader
	WorkPlanner ImageWorkPlanner
	Logger      *slog.Logger
}

var (
	_ derivedplanner.FamilyPlanner  = (*Planner)(nil)
	_ derivedplanner.TickReconciler = (*Planner)(nil)
)

// CollectorKind returns scope.CollectorScannerWorker.
func (p *Planner) CollectorKind() scope.CollectorKind {
	return scope.CollectorScannerWorker
}

// Plan reads one bounded discovery page for a running-image scanner instance,
// proves and prepares core targets/bindings/pending attempts, and returns a
// PlannedRun whose OnAdmitted advances the durable discovery cursor.
func (p *Planner) Plan(ctx context.Context, input derivedplanner.PlanInput) ([]derivedplanner.PlannedRun, error) {
	if p.Policy.Mode == "" || p.Policy.Mode == ModeDisabled {
		return nil, nil
	}
	if err := p.Policy.Validate(); err != nil {
		return nil, err
	}
	if p.Store == nil {
		return nil, fmt.Errorf("scanner image discovery requires store")
	}
	instance := input.Instance
	if !instance.Enabled || !instance.ClaimsEnabled {
		return nil, nil
	}
	if activation.IsConfiguration(instance.Configuration) {
		return nil, nil
	}
	optIn, registryDomains, err := parseScannerInstanceConfig(instance.Configuration)
	if err != nil {
		return nil, fmt.Errorf("scanner image discovery instance %q configuration: %w", instance.InstanceID, err)
	}
	if !optIn {
		return nil, nil
	}

	producers := enabledProducerKeys(input.AllInstances, instance.InstanceID)
	if len(producers) == 0 {
		if p.Logger != nil {
			p.Logger.WarnContext(ctx, "derived planner skipped scanner image discovery: no enabled producer instances",
				"collector_instance_id", instance.InstanceID,
			)
		}
		return nil, nil
	}

	authority := pgscanner.InstanceAuthority{
		EnabledProducers:    producers,
		RegistryDomainsJSON: registryDomains,
	}
	request := p.buildDiscoveryRequest(instance.InstanceID)
	page, err := p.Store.ListAuthorizedRunningImageObservationsPage(ctx, request, authority)
	if err != nil {
		return nil, fmt.Errorf("read scanner image discovery page for %q: %w", instance.InstanceID, err)
	}
	if len(page.Candidates) > request.Limit || page.NextCursor.Version != page.ExpectedCursor.Version+1 {
		return nil, fmt.Errorf("scanner image discovery page for %q violates bounded cursor contract", instance.InstanceID)
	}

	reconcileInterval := input.ReconcileInterval
	if reconcileInterval <= 0 {
		reconcileInterval = schedule.DefaultReconcileInterval
	}
	interval, err := derivedplanner.ResolveScanInterval(instance.Configuration, reconcileInterval)
	if err != nil {
		return nil, fmt.Errorf("read scanner image interval for %q: %w", instance.InstanceID, err)
	}
	observedAt := input.ObservedAt.UTC()
	planKey := fmt.Sprintf(
		"derived-%s-r%d-v%d",
		derivedplanner.ScheduledPlanKey(instance, observedAt, interval, reconcileInterval),
		p.Policy.Revision,
		page.ExpectedCursor.Version,
	)

	wp := p.WorkPlanner
	if wp == nil {
		wp = WorkPlanner{}
	}
	run, items, targets, skipped, err := wp.PlanDerivedImageWork(ctx, DerivedImagePlanRequest{
		Instance:               instance,
		ObservedAt:             observedAt,
		PlanKey:                planKey,
		AuthorizationNamespace: request.AuthorizationNamespace,
		TenantID:               request.TenantID,
		WorkspaceID:            request.WorkspaceID,
		SubjectClass:           request.SubjectClass,
		PolicyRevisionHash:     request.PolicyRevisionHash,
		Candidates:             page.Candidates,
	})
	if err != nil {
		return nil, fmt.Errorf("plan scanner image page for %q: %w", instance.InstanceID, err)
	}

	prepared, err := p.Store.PreparePage(
		ctx, run, items, targets, request, authority,
		page.ExpectedCursor, page.NextCursor,
		func(scanScopeID string) bool {
			return input.OpenRuns.HasOpenScopeExcludingRun(
				scope.CollectorScannerWorker, instance.InstanceID, scanScopeID, run.RunID,
			)
		},
	)
	if err != nil {
		return nil, fmt.Errorf("prepare scanner image page for %q: %w", instance.InstanceID, err)
	}

	if len(prepared.EligibleItems) == 0 {
		p.logPage(ctx, instance.InstanceID, request, page, len(targets), 0, 0, len(skipped), prepared.CursorAdvanced)
		return nil, nil
	}

	tracked := make(map[string]struct{}, len(prepared.EligibleItems))
	for _, item := range prepared.EligibleItems {
		tracked[item.ScopeID] = struct{}{}
	}
	eligibleItems := prepared.EligibleItems
	expectedCursor := page.ExpectedCursor
	nextCursor := page.NextCursor
	targetCount := len(targets)
	skipCount := len(skipped)

	return []derivedplanner.PlannedRun{{
		Run:                 run,
		Items:               eligibleItems,
		CommitTrackedScopes: tracked,
		OnAdmitted: func(cbCtx context.Context, outcome derivedplanner.AdmissionOutcome) error {
			if outcome.SkippedByOpenGuard {
				return fmt.Errorf(
					"scanner image discovery cursor held for %q: run skipped by rival open-run guard",
					instance.InstanceID,
				)
			}
			for _, item := range eligibleItems {
				status, ok := outcome.AdmittedScopes[item.ScopeID]
				if !ok || status == derivedplanner.ScopeAdmissionAmbiguous || status == derivedplanner.ScopeAdmissionConflictDropped {
					return fmt.Errorf(
						"scanner image discovery cursor held for %q: scope %q admission outcome=%q",
						instance.InstanceID, item.ScopeID, status,
					)
				}
			}
			if err := p.Store.AdvanceCursor(cbCtx, request, expectedCursor, nextCursor); err != nil {
				return fmt.Errorf("advance scanner image discovery cursor for %q: %w", instance.InstanceID, err)
			}
			p.logPage(cbCtx, instance.InstanceID, request, page, targetCount, len(eligibleItems), outcome.InsertedWorkItems, skipCount, true)
			return nil
		},
	}}, nil
}

func (p *Planner) buildDiscoveryRequest(instanceID string) vulnconfig.RunningImageDiscoveryRequest {
	limit := p.Policy.PageLimit
	if limit <= 0 || limit > defaultDiscoveryPageLimit {
		limit = defaultDiscoveryPageLimit
	}
	ns := vulnconfig.ScannerAuthorizationLocal
	if p.Policy.Mode == ModeHosted {
		ns = vulnconfig.ScannerAuthorizationHosted
	}
	req := vulnconfig.RunningImageDiscoveryRequest{
		ScannerCollectorInstanceID: instanceID,
		AuthorizationNamespace:     ns,
		DiscoveryPolicyRevision:    p.Policy.Revision,
		ExpectedRolePolicyRevision: p.Policy.RolePolicyRevision,
		ExpectedDatabaseIdentity:   strings.TrimSpace(p.Policy.DatabaseIdentity),
		Limit:                      limit,
	}
	if ns == vulnconfig.ScannerAuthorizationLocal {
		req.LocalSourceScopeIDs = append([]string(nil), p.Policy.LocalSourceScopeIDs...)
	} else {
		req.TenantID = strings.TrimSpace(p.Policy.TenantID)
		req.WorkspaceID = strings.TrimSpace(p.Policy.WorkspaceID)
		req.SubjectClass = strings.TrimSpace(p.Policy.SubjectClass)
		req.PolicyRevisionHash = strings.TrimSpace(p.Policy.PolicyRevisionHash)
	}
	return req
}

func (p *Planner) logPage(
	ctx context.Context,
	instanceID string,
	request vulnconfig.RunningImageDiscoveryRequest,
	page vulnconfig.RunningImageDiscoveryPage,
	targets, eligible, inserted, skipEvidence int,
	cursorAdvanced bool,
) {
	if p.Logger == nil {
		return
	}
	p.Logger.InfoContext(ctx, "derived planner processed scanner image discovery page",
		"collector_instance_id", instanceID,
		"authorization_namespace", string(request.AuthorizationNamespace),
		"candidates", len(page.Candidates),
		"targets", targets,
		"eligible_work_items", eligible,
		"enqueued_work_items", inserted,
		"skipped_tag_only", page.SkippedTagOnly,
		"skipped_unresolved_config", page.SkippedUnresolvedConfig,
		"skip_evidence_reasons", skipEvidence,
		"cursor_version", page.NextCursor.Version,
		"cursor_advanced", cursorAdvanced,
	)
}

func parseScannerInstanceConfig(raw string) (bool, []byte, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		return false, nil, nil
	}
	var cfg struct {
		Analyzer                string          `json:"analyzer"`
		DeriveFromRunningImages bool            `json:"derive_from_running_images"`
		RegistryDomains         json.RawMessage `json:"registry_domains"`
	}
	if err := json.Unmarshal([]byte(trimmed), &cfg); err != nil {
		return false, nil, fmt.Errorf("parse scanner configuration: %w", err)
	}
	if !cfg.DeriveFromRunningImages {
		return false, nil, nil
	}
	if strings.TrimSpace(cfg.Analyzer) != string(scannercomponent.AnalyzerImageUnpacking) {
		return false, nil, fmt.Errorf("derive_from_running_images requires analyzer=%q, got %q", scannercomponent.AnalyzerImageUnpacking, cfg.Analyzer)
	}
	if len(cfg.RegistryDomains) == 0 {
		return false, nil, fmt.Errorf("derive_from_running_images requires registry_domains array")
	}
	var domains []json.RawMessage
	if err := json.Unmarshal(cfg.RegistryDomains, &domains); err != nil {
		return false, nil, fmt.Errorf("registry_domains must be a JSON array: %w", err)
	}
	return true, cfg.RegistryDomains, nil
}

func enabledProducerKeys(instances []workflow.CollectorInstance, scannerInstanceID string) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0)
	for _, inst := range instances {
		if !inst.Enabled || !inst.ClaimsEnabled {
			continue
		}
		if inst.InstanceID == scannerInstanceID {
			continue
		}
		if inst.CollectorKind != scope.CollectorKubernetesLive && inst.CollectorKind != scope.CollectorAWS {
			continue
		}
		key := fmt.Sprintf("%s:%s", inst.CollectorKind, strings.TrimSpace(inst.InstanceID))
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}
