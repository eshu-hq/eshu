// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	"github.com/eshu-hq/eshu/go/internal/coordinator/component/activation"
	"github.com/eshu-hq/eshu/go/internal/coordinator/reachability"
	"github.com/eshu-hq/eshu/go/internal/coordinator/schedule"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// GoModuleRepositoryReader reads one rotation page of repositories to scan, with
// their observed commit and remote: those holding a go.mod, and those that lost it
// while their go-reachability scope still holds Go evidence. It is a bounded read: one
// primary-key probe when the bucket's run exists, otherwise at most one page of
// candidates.
type GoModuleRepositoryReader interface {
	ListGoModuleRepositories(
		context.Context,
		scannercomponent.GoModuleRepositoryFilter,
	) (scannercomponent.GoModuleRepositoryPage, error)
}

// GoEvidenceFencer retracts go-reachability generations the commit-skew rule named,
// and reopens the scopes holding findings for each repository in the same transaction.
// Each fence names the generation the page read as active, so a successor activated
// since that read makes it a no-op. The result counts what it actually did, and it is
// valid alongside an error.
type GoEvidenceFencer interface {
	FenceStaleGoEvidence(
		context.Context,
		[]scannercomponent.StaleEvidenceFence,
		time.Time,
	) (scannercomponent.StaleEvidenceFenceResult, error)
}

// checkGoModuleDerivation is the rule set for a Go reachability activation's
// derive block, applied at startup and again at reconcile as a backstop for a
// stale durable row. Only the Go reachability component derives; any other
// activation returns a zero derivation and no error. It reads nothing and logs
// nothing.
func checkGoModuleDerivation(kind scope.CollectorKind, config activation.Config) (reachability.Derivation, error) {
	if kind != scope.CollectorScannerWorker || !activationCarriesComponentConfig(kind, config.ComponentID) {
		return reachability.Derivation{}, nil
	}
	derivation, err := reachability.DerivationFromConfig(config.ComponentConfig)
	if err != nil || !derivation.Enabled() {
		return reachability.Derivation{}, err
	}
	if err := checkActivationHost(config, scope.CollectorScannerWorker); err != nil {
		return reachability.Derivation{}, err
	}
	return derivation, nil
}

// validateActivationDerivationSchedule refuses a Go reachability cadence the
// reconcile ticker cannot honor. A bucket narrower than the tick, or not a
// multiple of it, would make consecutive ticks skip rotation slots and starve
// repositories. Config.Validate calls it for every desired instance, so a bad
// value fails startup, and a disabled section is held to the same rule as an
// in-tree block. A configuration that is not such an activation returns nil.
func validateActivationDerivationSchedule(kind scope.CollectorKind, configuration string, reconcileInterval time.Duration) error {
	config, ok, err := activation.ParseConfig(configuration)
	if err != nil || !ok || kind != scope.CollectorScannerWorker || !activationCarriesComponentConfig(kind, config.ComponentID) {
		return nil
	}
	derivation, err := reachability.DerivationFromConfig(config.ComponentConfig)
	if err != nil {
		return err
	}
	return validateGoModuleInterval(derivation, reconcileInterval)
}

// validateGoModuleInterval applies the shared scan_interval rules, and their
// error text, to a derive section's cadence.
func validateGoModuleInterval(derivation reachability.Derivation, reconcileInterval time.Duration) error {
	document := fmt.Sprintf(`{%q:%q}`, schedule.ScanIntervalConfigKey, derivation.Interval())
	if err := validateScanInterval(document, reconcileInterval); err != nil {
		return fmt.Errorf("derive_from_go_modules: %w", err)
	}
	return nil
}

// activationPlansOnlyDerivedScopes reports whether the coordinator's derived
// scopes are an activation's only work, so its host scope gets no work item.
func activationPlansOnlyDerivedScopes(kind scope.CollectorKind, config activation.Config) bool {
	if kind == scope.CollectorTerraformState {
		enabled, err := checkTerraformStateActivationConfig(kind, config)
		return err == nil && enabled
	}
	derivation, err := checkGoModuleDerivation(kind, config)
	return err == nil && derivation.Enabled()
}

// scheduleGoModuleDerivedScopes plans one rotation page of Go repositories for a
// Go reachability activation. The page is fixed for its plan bucket: once the
// bucket's run exists the reader reports it and a repeat pass stops, so the run's
// requested_scope_set is never rewritten under an open claim. A commit that lands
// mid-bucket is planned on that repository's next rotation visit. A page that plans
// no run creates none, so it is re-read every tick for its bucket; that bounded cost
// is deliberate, because it admits a target as soon as it closes.
//
// The commit-skew fence runs on the page before the plan is admitted. A failed
// fence fails the pass and creates no run, so the next reconcile re-reads the page
// and retries; with a run in place the bucket would stop at the planned probe and
// the fence would wait a whole rotation. A fenced repository is still planned, on
// this page and later ones, because only a claim can land its successor.
func (s Service) scheduleGoModuleDerivedScopes(
	ctx context.Context,
	observedAt time.Time,
	instance workflow.CollectorInstance,
	config activation.Config,
) error {
	derivation, err := checkGoModuleDerivation(instance.CollectorKind, config)
	if err != nil {
		var hostErr activationHostMismatchError
		if errors.As(err, &hostErr) && s.Logger != nil {
			s.Logger.Error(
				"workflow coordinator refused derived scopes for component activation",
				"collector_kind", instance.CollectorKind,
				"collector_instance_id", instance.InstanceID,
				"host_source_system", hostErr.SourceSystem,
				"host_scope_kind", hostErr.ScopeKind,
				"reason", "host_scope_kind_or_source_system_mismatch",
			)
		}
		return fmt.Errorf("plan go reachability derived scopes for %q: %w", instance.InstanceID, err)
	}
	if !derivation.Enabled() {
		return nil
	}
	if s.GoModuleRepositoryReader == nil {
		return fmt.Errorf("go module repository reader is required for go reachability activation %q", instance.InstanceID)
	}
	if s.GoEvidenceFencer == nil {
		return fmt.Errorf("go evidence fencer is required for go reachability activation %q", instance.InstanceID)
	}
	// The section's interval, not the instance's: the derived Go module scopes
	// rotate on derive_from_go_modules.scan_interval, while an activation's
	// top-level scan_interval (#12470) sizes only its host-scope bucket, which a
	// derived-only Go reachability activation never plans.
	if err := validateGoModuleInterval(derivation, s.Config.ReconcileInterval); err != nil {
		return fmt.Errorf("plan go reachability derived scopes for %q: %w", instance.InstanceID, err)
	}
	interval := derivation.Interval()
	// A bootstrap key is fixed, which would pin the fleet to its first page. Each
	// bucket still plans at most one page, so a bootstrap instance rotates too.
	bucketInstance := instance
	bucketInstance.Bootstrap = false
	phase := s.instanceSchedulePhase(bucketInstance, interval)
	planKey := "go-modules-" + s.scheduledPlanKey(bucketInstance, observedAt, interval)
	page, err := s.GoModuleRepositoryReader.ListGoModuleRepositories(ctx, scannercomponent.GoModuleRepositoryFilter{
		RunID:          reachability.RunID(instance, planKey),
		RotationBucket: schedule.DerivedTargetRotationBucketWithPhase(observedAt, interval, phase),
		PageSize:       scannercomponent.GoModulePageSize,
	})
	if err != nil {
		return fmt.Errorf("read go module repositories for %q: %w", instance.InstanceID, err)
	}
	if page.AlreadyPlanned {
		return nil
	}
	s.warnGoRotationOutgrowsRetention(instance, page, interval)
	fence := reachability.StaleEvidence(page.Repositories, observedAt, interval, page.SlotCount)
	fenced, err := s.fenceStaleGoEvidence(ctx, observedAt, instance, fence)
	if err != nil {
		return fmt.Errorf("fence stale go evidence for %q: %w", instance.InstanceID, err)
	}
	run, items, skipped, err := reachability.Plan(reachability.PlanRequest{
		Instance: instance, ObservedAt: observedAt, PlanKey: planKey,
		TriggerKind:  reachability.RequestTriggerKind(reachability.PlanRequest{Instance: instance}),
		Repositories: page.Repositories,
	})
	if err != nil {
		return fmt.Errorf("plan go reachability derived scopes for %q: %w", instance.InstanceID, err)
	}
	enqueued := 0
	if len(items) > 0 {
		s.recordActivationDerivedScopes(ctx, instance, items)
		enqueued, err = s.createWorkflowWorkIfNoOpenTargets(ctx, instance, run, items)
		if err != nil {
			return fmt.Errorf("create go reachability derived scoped work for %q: %w", instance.InstanceID, err)
		}
	}
	if s.Logger != nil {
		s.Logger.Info(
			"workflow coordinator planned derived scopes for component activation",
			"collector_kind", instance.CollectorKind,
			"collector_instance_id", instance.InstanceID,
			"plan_key", planKey,
			"planned_work_items", len(items),
			"enqueued_work_items", enqueued,
			"candidates", page.Candidates,
			"total_candidates", page.TotalCandidates,
			"go_module_repositories", len(page.Repositories),
			"evidence_only_repositories", page.EvidenceOnly,
			"slot", page.Slot,
			"slot_count", page.SlotCount,
			"skipped_invalid_repository_id", skipped[reachability.SkipInvalidRepositoryID],
			"skipped_duplicate_repository", skipped[reachability.SkipDuplicateRepository],
			"skipped_unsupported_remote", skipped[reachability.SkipUnsupportedRemote],
			"skipped_unsupported_remote_with_evidence", skipped[reachability.SkipUnsupportedRemoteWithEvidence],
			"skipped_missing_commit", skipped[reachability.SkipMissingCommit],
			"fenced_stale_evidence", fenced.Fenced,
			"fence_holders_reopened", fenced.HoldersReopened,
			"fence_candidates_skipped_no_commit", fence.SkippedNoCommit,
			"fence_history_pruned", fence.HistoryPruned,
		)
	}
	return nil
}

// goRotationRetentionBreachReason names the breach on the warning log.
const goRotationRetentionBreachReason = "go_rotation_exceeds_half_retention_cutoff"

// warnGoRotationOutgrowsRetention warns when the rotation period is longer than half
// the generation retention soft cutoff (#10089). The commit-skew fence measures skew
// from the repository's superseded generations, which retention prunes at that cutoff,
// and its bound is two rotations. Past this point a busy repository can read as pruned
// and be fenced while its successor is still in flight on a healthy scanner, so a rising
// fence_history_pruned would otherwise have no named cause. It runs once per plan bucket,
// on the slot count the page read returned, and writes no metric.
func (s Service) warnGoRotationOutgrowsRetention(
	instance workflow.CollectorInstance,
	page scannercomponent.GoModuleRepositoryPage,
	interval time.Duration,
) {
	if s.Logger == nil || s.GenerationRetentionSoftCutoff <= 0 {
		return
	}
	rotation := schedule.OwnedTargetRotationFreshness(int64(page.SlotCount), interval, s.GenerationRetentionSoftCutoff/2)
	if !rotation.Exceeds() {
		return
	}
	s.Logger.Warn(
		"workflow coordinator go reachability rotation is longer than half the generation retention cutoff",
		"collector_kind", instance.CollectorKind,
		"collector_instance_id", instance.InstanceID,
		"reason", goRotationRetentionBreachReason,
		"slot_count", rotation.SlotCount,
		"interval_seconds", rotation.Interval.Seconds(),
		"rotation_period_seconds", rotation.Period.Seconds(),
		"retention_cutoff_seconds", s.GenerationRetentionSoftCutoff.Seconds(),
		"total_candidates", page.TotalCandidates,
	)
}

// fenceStaleGoEvidence applies one page's fence decision and counts the generations
// actually retracted, including those retracted before an error. A fence that lost
// the race to a successor counts nothing, so the metric means evidence was retracted.
func (s Service) fenceStaleGoEvidence(
	ctx context.Context,
	observedAt time.Time,
	instance workflow.CollectorInstance,
	decision reachability.FenceDecision,
) (scannercomponent.StaleEvidenceFenceResult, error) {
	if len(decision.Fences) == 0 {
		return scannercomponent.StaleEvidenceFenceResult{}, nil
	}
	fenced, err := s.GoEvidenceFencer.FenceStaleGoEvidence(ctx, decision.Fences, observedAt)
	if fenced.Fenced > 0 && s.ActivationDerivedScopesFenced != nil {
		s.ActivationDerivedScopesFenced.Add(ctx, int64(fenced.Fenced), metric.WithAttributes(
			attribute.String(telemetry.MetricDimensionCollectorKind, string(instance.CollectorKind)),
			attribute.String(telemetry.MetricDimensionEcosystem, scannercomponent.EcosystemGo),
			attribute.String(telemetry.MetricDimensionReason, reachability.FenceReasonStaleEvidence),
		))
	}
	return fenced, err
}
