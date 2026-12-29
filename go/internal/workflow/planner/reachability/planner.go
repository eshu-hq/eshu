// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reachability

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	coordreach "github.com/eshu-hq/eshu/go/internal/correlation/reachability"
	"github.com/eshu-hq/eshu/go/internal/runtime/schedule"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/component/activation"
	derivedplanner "github.com/eshu-hq/eshu/go/internal/workflow/planner"
)

const (
	minScanInterval               = time.Second
	goRotationRetentionBreachName = "go_rotation_exceeds_half_retention_cutoff"
	hostMismatchReason            = "host_scope_kind_or_source_system_mismatch"
)

// GoModuleRepositoryReader reads one bounded rotation page of git repositories
// holding a go.mod or active Go evidence from core PostgreSQL.
type GoModuleRepositoryReader interface {
	ListGoModuleRepositories(
		ctx context.Context,
		filter scannercomponent.GoModuleRepositoryFilter,
	) (scannercomponent.GoModuleRepositoryPage, error)
}

// Planner implements derivedplanner.FamilyPlanner for Go reachability
// component activations registered under scope.CollectorScannerWorker.
type Planner struct {
	GoModuleRepositoryReader      GoModuleRepositoryReader
	GenerationRetentionSoftCutoff time.Duration
	// ExpectedFenceScanInterval pins the scan_interval that core lifecycle
	// stale-evidence fencers (cmd/ingester and cmd/projector) use for their
	// 2 * slotCount * scan_interval commit-skew bound. Zero defaults to
	// coordreach.DefaultScanInterval (24h). Any activation specifying a
	// different scan_interval fails closed so planner rotation and lifecycle
	// fencing can never silently diverge.
	ExpectedFenceScanInterval time.Duration
	Instruments               *telemetry.Instruments
	Logger                    *slog.Logger

	noWorkLogMu      sync.Mutex
	lastLoggedNoWork map[string]string
}

var _ derivedplanner.FamilyPlanner = (*Planner)(nil)

// CollectorKind returns scope.CollectorScannerWorker.
func (p *Planner) CollectorKind() scope.CollectorKind {
	return scope.CollectorScannerWorker
}

// Plan derives one bounded rotation page of Go reachability work items for a
// Go reachability scanner_worker component activation. Non-activation
// instances, sibling scanner_worker components, and activations with
// derive_from_go_modules disabled return nil, nil cleanly.
func (p *Planner) Plan(ctx context.Context, input derivedplanner.PlanInput) ([]derivedplanner.PlannedRun, error) {
	instance := input.Instance
	config, ok, err := activation.ParseConfig(instance.Configuration)
	if err != nil {
		return nil, fmt.Errorf("plan go reachability derived scopes for %q: %w", instance.InstanceID, err)
	}
	if !ok || strings.TrimSpace(config.ComponentID) != scannercomponent.IDGoReachability {
		return nil, nil
	}
	derivation, err := coordreach.DerivationFromConfig(config.ComponentConfig)
	if err != nil {
		return nil, fmt.Errorf("plan go reachability derived scopes for %q: %w", instance.InstanceID, err)
	}
	if !derivation.Enabled() {
		return nil, nil
	}
	if err := checkActivationHost(config, scope.CollectorScannerWorker); err != nil {
		var hostErr hostMismatchError
		if errors.As(err, &hostErr) && p.Logger != nil {
			p.Logger.ErrorContext(
				ctx, "derived planner refused derived scopes for component activation",
				"collector_kind", instance.CollectorKind,
				"collector_instance_id", instance.InstanceID,
				"host_source_system", hostErr.SourceSystem,
				"host_scope_kind", hostErr.ScopeKind,
				"reason", hostMismatchReason,
			)
		}
		return nil, fmt.Errorf("plan go reachability derived scopes for %q: %w", instance.InstanceID, err)
	}
	if p.GoModuleRepositoryReader == nil {
		return nil, fmt.Errorf("go module repository reader is required for go reachability activation %q", instance.InstanceID)
	}

	reconcileInterval := input.ReconcileInterval
	if reconcileInterval <= 0 {
		reconcileInterval = schedule.DefaultReconcileInterval
	}
	interval := derivation.Interval()
	if err := validateGoModuleInterval(interval, reconcileInterval, p.expectedFenceScanInterval()); err != nil {
		return nil, fmt.Errorf("plan go reachability derived scopes for %q: %w", instance.InstanceID, err)
	}

	observedAt := input.ObservedAt.UTC()
	phase := schedule.InstancePhaseOffset(instance.InstanceID, interval, reconcileInterval)
	planKey := goModulesPlanKey(instance, observedAt, interval, phase)
	rotationBucket := schedule.DerivedTargetRotationBucketWithPhase(observedAt, interval, phase)

	// Pass blank RunID so core Postgres never probes workflow_runs (ADR-0001).
	// Open-run deduplication and partial-failure replay stay with
	// derivedplanner.Service over workflow.v1.
	page, err := p.GoModuleRepositoryReader.ListGoModuleRepositories(ctx, scannercomponent.GoModuleRepositoryFilter{
		RunID:          "",
		RotationBucket: rotationBucket,
		PageSize:       scannercomponent.GoModulePageSize,
	})
	if err != nil {
		return nil, fmt.Errorf("read go module repositories for %q: %w", instance.InstanceID, err)
	}

	p.warnGoRotationOutgrowsRetention(ctx, instance, page, interval)

	req := coordreach.PlanRequest{
		Instance:     instance,
		ObservedAt:   observedAt,
		PlanKey:      planKey,
		Repositories: page.Repositories,
	}
	run, items, skipped, err := coordreach.Plan(req)
	if err != nil {
		return nil, fmt.Errorf("plan go reachability derived scopes for %q: %w", instance.InstanceID, err)
	}

	expectedRunID := coordreach.RunID(instance, planKey)
	planned := derivedplanner.PlannedRun{
		Run:   run,
		Items: items,
		OnAdmitted: func(cbCtx context.Context, outcome derivedplanner.AdmissionOutcome) error {
			if outcome.InsertedWorkItems <= 0 {
				return nil
			}
			p.recordDerivedScopesPlanned(cbCtx, instance, outcome.InsertedWorkItems)
			p.logPlannedPage(cbCtx, instance, expectedRunID, planKey, page, skipped, len(items), outcome.InsertedWorkItems)
			return nil
		},
		OnNoWork: func(cbCtx context.Context) error {
			if !p.claimNoWorkLogOnce(instance.InstanceID, planKey) {
				return nil
			}
			p.logPlannedPage(cbCtx, instance, expectedRunID, planKey, page, skipped, 0, 0)
			return nil
		},
	}
	return []derivedplanner.PlannedRun{planned}, nil
}

type hostMismatchError struct {
	Want         scope.CollectorKind
	SourceSystem string
	ScopeKind    string
}

func (e hostMismatchError) Error() string {
	return fmt.Sprintf(
		"component activation host must label source_system and scope.kind as %q (got source_system=%q scope.kind=%q)",
		e.Want, e.SourceSystem, e.ScopeKind,
	)
}

func checkActivationHost(config activation.Config, want scope.CollectorKind) error {
	host := hostMismatchError{Want: want}
	if config.Host != nil {
		host.SourceSystem, host.ScopeKind = config.Host.SourceSystem, config.Host.Scope.Kind
	}
	if host.SourceSystem != string(want) || host.ScopeKind != string(want) {
		return host
	}
	return nil
}

func (p *Planner) expectedFenceScanInterval() time.Duration {
	if p.ExpectedFenceScanInterval > 0 {
		return p.ExpectedFenceScanInterval
	}
	return coordreach.DefaultScanInterval
}

func (p *Planner) claimNoWorkLogOnce(instanceID, planKey string) bool {
	p.noWorkLogMu.Lock()
	defer p.noWorkLogMu.Unlock()
	if p.lastLoggedNoWork == nil {
		p.lastLoggedNoWork = map[string]string{}
	}
	if p.lastLoggedNoWork[instanceID] == planKey {
		return false
	}
	p.lastLoggedNoWork[instanceID] = planKey
	return true
}

func validateGoModuleInterval(interval, reconcileInterval, expectedFenceInterval time.Duration) error {
	if interval < minScanInterval {
		return fmt.Errorf("derive_from_go_modules: %s %s must be at least %s",
			schedule.ScanIntervalConfigKey, interval, minScanInterval)
	}
	if reconcileInterval <= 0 {
		reconcileInterval = schedule.DefaultReconcileInterval
	}
	if interval < reconcileInterval {
		return fmt.Errorf("derive_from_go_modules: %s %s must not be shorter than the reconcile interval %s",
			schedule.ScanIntervalConfigKey, interval, reconcileInterval)
	}
	if interval%reconcileInterval != 0 {
		return fmt.Errorf("derive_from_go_modules: %s %s must be an integer multiple of the reconcile interval %s",
			schedule.ScanIntervalConfigKey, interval, reconcileInterval)
	}
	if expectedFenceInterval > 0 && interval != expectedFenceInterval {
		return fmt.Errorf("derive_from_go_modules: %s %s must match lifecycle stale-evidence fence interval %s",
			schedule.ScanIntervalConfigKey, interval, expectedFenceInterval)
	}
	return nil
}

func goModulesPlanKey(
	instance workflow.CollectorInstance,
	observedAt time.Time,
	interval, phase time.Duration,
) string {
	prefix := strings.TrimSpace(string(instance.Mode))
	if prefix == "" {
		prefix = "schedule"
	}
	return "go-modules-" + schedule.DerivedTargetPlanKeyWithPhase(prefix, observedAt, interval, phase, schedule.PlanningModeRotating)
}

func (p *Planner) recordDerivedScopesPlanned(ctx context.Context, instance workflow.CollectorInstance, count int) {
	if p.Instruments == nil || p.Instruments.ActivationDerivedScopesPlanned == nil || count <= 0 {
		return
	}
	p.Instruments.ActivationDerivedScopesPlanned.Add(ctx, int64(count), metric.WithAttributes(
		attribute.String(telemetry.MetricDimensionCollectorKind, string(instance.CollectorKind)),
		attribute.String(telemetry.MetricDimensionCollectorInstanceID, instance.InstanceID),
		attribute.String(telemetry.MetricDimensionEcosystem, scannercomponent.EcosystemGo),
	))
}

func (p *Planner) warnGoRotationOutgrowsRetention(
	ctx context.Context,
	instance workflow.CollectorInstance,
	page scannercomponent.GoModuleRepositoryPage,
	interval time.Duration,
) {
	if p.Logger == nil || p.GenerationRetentionSoftCutoff <= 0 {
		return
	}
	rotation := schedule.OwnedTargetRotationFreshness(int64(page.SlotCount), interval, p.GenerationRetentionSoftCutoff/2)
	if !rotation.Exceeds() {
		return
	}
	p.Logger.WarnContext(
		ctx, "derived planner go reachability rotation is longer than half the generation retention cutoff",
		"collector_kind", instance.CollectorKind,
		"collector_instance_id", instance.InstanceID,
		"reason", goRotationRetentionBreachName,
		"slot_count", rotation.SlotCount,
		"interval_seconds", rotation.Interval.Seconds(),
		"rotation_period_seconds", rotation.Period.Seconds(),
		"retention_cutoff_seconds", p.GenerationRetentionSoftCutoff.Seconds(),
		"total_candidates", page.TotalCandidates,
	)
}

func (p *Planner) logPlannedPage(
	ctx context.Context,
	instance workflow.CollectorInstance,
	runID string,
	planKey string,
	page scannercomponent.GoModuleRepositoryPage,
	skipped map[string]int,
	plannedCount int,
	enqueuedCount int,
) {
	if p.Logger == nil {
		return
	}
	p.Logger.InfoContext(
		ctx, "derived planner planned derived scopes for component activation",
		"collector_kind", instance.CollectorKind,
		"collector_instance_id", instance.InstanceID,
		"run_id", runID,
		"plan_key", planKey,
		"planned_work_items", plannedCount,
		"enqueued_work_items", enqueuedCount,
		"candidates", page.Candidates,
		"total_candidates", page.TotalCandidates,
		"go_module_repositories", len(page.Repositories),
		"evidence_only_repositories", page.EvidenceOnly,
		"slot", page.Slot,
		"slot_count", page.SlotCount,
		"skipped_invalid_repository_id", skipped[coordreach.SkipInvalidRepositoryID],
		"skipped_duplicate_repository", skipped[coordreach.SkipDuplicateRepository],
		"skipped_unsupported_remote", skipped[coordreach.SkipUnsupportedRemote],
		"skipped_unsupported_remote_with_evidence", skipped[coordreach.SkipUnsupportedRemoteWithEvidence],
		"skipped_missing_commit", skipped[coordreach.SkipMissingCommit],
	)
}
