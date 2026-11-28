// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	ociregistry "github.com/eshu-hq/eshu/go/internal/coordinator/oci/registry"
	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/aws/scheduled"
	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/tfstate"
	packages "github.com/eshu-hq/eshu/go/internal/coordinator/registry/package"
	"github.com/eshu-hq/eshu/go/internal/coordinator/semantic"
	"github.com/eshu-hq/eshu/go/internal/coordinator/vulnerability"
	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// Store is the narrow durable surface the workflow coordinator needs.
type Store interface {
	ReconcileCollectorInstances(context.Context, time.Time, []workflow.DesiredCollectorInstance) error
	ListCollectorInstances(context.Context) ([]workflow.CollectorInstance, error)
	CreateRun(context.Context, workflow.Run) error
	// CreateRunWithWorkItemsIfNoOpenTargets admits scheduled work only when no
	// non-terminal run already owns the same collector target tuple. It reports
	// the targets that cleared that guard and the rows the store actually
	// accepted separately, because only the second number is work in the queue.
	CreateRunWithWorkItemsIfNoOpenTargets(context.Context, workflow.Run, []workflow.WorkItem) (workflow.RunAdmission, error)
	EnqueueWorkItems(context.Context, []workflow.WorkItem) error
	ReapExpiredClaims(context.Context, time.Time, int, time.Duration) ([]workflow.Claim, error)
	ReconcileWorkflowRuns(context.Context, time.Time) (int, error)
	// ExpireStaleOpenRuns terminal-fails pending and claimed items of
	// non-terminal runs older than maxAge (eshu-hq/eshu#10791), so one
	// stuck-open run cannot hold its targets' open-target guard forever.
	ExpireStaleOpenRuns(context.Context, time.Time, time.Duration) ([]workflow.ExpiredStaleRunItem, error)
}

// CollectorInstanceProjectionRepairer is the durable surface that repairs the
// typed extension_hosted and scan interval projection of collector_instances
// rows another writer left without one (#11715). Like [SlotProgressStore] it
// is separate from [Store], so a store without it keeps reconciling: the
// satellite collector-failure reader refuses rows that are not current.
type CollectorInstanceProjectionRepairer interface {
	RepairCollectorInstanceProjections(context.Context) (workflow.CollectorInstanceProjectionRepair, error)
}

// GovernanceAuditAppender records validation-safe hosted governance audit events.
type GovernanceAuditAppender interface {
	Append(context.Context, []governanceaudit.Event) error
}

// TerraformStatePlanner plans Terraform-state workflow rows from collector
// instance configuration. Its request type lives in the tfstate child package
// (extracted per issue #6057); this interface itself stays here, at root,
// alongside the other not-yet-decomposed Service planner interfaces, because
// decomposing Service's interface block is a separate design decision.
// The child's WorkPlanner satisfies this interface structurally — Go does not
// require it to declare the implementation, only to match this method
// signature exactly, which is why root needs no other change to keep
// compiling once the scheduler half moves.
type TerraformStatePlanner interface {
	PlanTerraformStateWork(context.Context, tfstate.PlanRequest) (workflow.Run, []workflow.WorkItem, error)
}

// OCIRegistryPlanner plans OCI registry workflow rows from collector instance
// configuration. Its request type lives in the oci/registry child package
// (extracted per issue #6057); this interface itself stays here, at root,
// alongside the other not-yet-decomposed Service planner interfaces, because
// decomposing Service.go's interface block is a separate design decision.
// The child's WorkPlanner satisfies this interface structurally — Go does not
// require it to declare the implementation, only to match this method
// signature exactly, which is why root needs no other change to keep
// compiling once the scheduler half moves.
type OCIRegistryPlanner interface {
	PlanOCIRegistryWork(context.Context, ociregistry.PlanRequest) (workflow.Run, []workflow.WorkItem, error)
}

// PackageRegistryPlanner plans package-registry workflow rows from collector
// instance configuration.
type PackageRegistryPlanner interface {
	PlanPackageRegistryWork(context.Context, packages.PlanRequest) (workflow.Run, []workflow.WorkItem, error)
}

// VulnerabilityIntelligencePlanner plans vulnerability-intelligence workflow
// rows from collector instance configuration.
type VulnerabilityIntelligencePlanner interface {
	PlanVulnerabilityIntelligenceWork(context.Context, vulnerability.IntelligencePlanRequest) (workflow.Run, []workflow.WorkItem, vulnerability.IntelligenceDerivationObservation, error)
}

// OwnedPackageTargetReader loads active dependency evidence that can bound
// derived package-registry and vulnerability-intelligence work. One read
// returns one hash slot of the target set with its window stats (#9422).
type OwnedPackageTargetReader interface {
	ListOwnedPackageDependencyTargets(
		context.Context,
		workflow.OwnedPackageDependencyTargetFilter,
	) (workflow.OwnedPackageDependencyTargetPage, error)
}

// AWSScheduledPlanner plans scheduled AWS collector work from configuration.
type AWSScheduledPlanner interface {
	PlanAWSScheduledWork(context.Context, scheduled.PlanRequest) (workflow.Run, []workflow.WorkItem, error)
}

// Service is the workflow coordinator runner.
type Service struct {
	Config                           Config
	Store                            Store
	Metrics                          Metrics
	Logger                           *slog.Logger
	TerraformStatePlanner            TerraformStatePlanner
	OCIRegistryPlanner               OCIRegistryPlanner
	PackageRegistryPlanner           PackageRegistryPlanner
	VulnerabilityIntelligencePlanner VulnerabilityIntelligencePlanner
	SBOMAttestationPlanner           SBOMAttestationPlanner
	ScannerWorkerPlanner             ScannerWorkerPlanner
	ScannerImagePlanner              ScannerImagePlanner
	ScannerImageDiscoveryStore       ScannerImageDiscoveryStore
	PublicAdvisoryPolicyStore        PublicAdvisoryPolicyStore
	// ControlRolePolicyRevision and ControlDatabaseIdentity pin protected
	// coordinator operations to the startup-attested control connection.
	ControlRolePolicyRevision int64
	ControlDatabaseIdentity   string
	SecurityAlertPlanner      SecurityAlertPlanner
	CICDRunPlanner            CICDRunPlanner
	CICDRunActionsTriggers    CICDRunActionsTriggerStore
	CICDRunInstruments        *telemetry.Instruments
	PagerDutyPlanner          PagerDutyPlanner
	JiraPlanner               JiraPlanner
	PrometheusMimirPlanner    PrometheusMimirPlanner
	TempoPlanner              TempoPlanner
	GCPPlanner                GCPPlanner
	GrafanaPlanner            GrafanaPlanner
	LokiPlanner               LokiPlanner
	ComponentExtensionPlanner ComponentExtensionPlanner
	OwnedPackageTargetReader  OwnedPackageTargetReader
	// GoModuleRepositoryReader reads one rotation page of repositories for a
	// Go reachability activation. It is required only when an activation
	// enables derive_from_go_modules.
	GoModuleRepositoryReader GoModuleRepositoryReader
	// GoModuleSingleRepositoryReader reads one repository for an operator
	// out-of-rotation plan (eshu-hq/eshu#10002). It is required only for that
	// one-shot path; the rotation never touches it.
	GoModuleSingleRepositoryReader GoModuleSingleRepositoryReader
	// GoEvidenceFencer retracts Go evidence the commit-skew rule names. It is
	// required with GoModuleRepositoryReader: without it, evidence of an old
	// commit could stay active with no bound.
	GoEvidenceFencer GoEvidenceFencer
	// GenerationRetentionSoftCutoff is the generation retention soft cutoff the
	// reducer prunes by, set from the same environment variable (#10089). The
	// commit-skew fence reads repository history back to it, so a rotation past
	// half of it logs a warning. Zero means unknown, and nothing warns.
	GenerationRetentionSoftCutoff     time.Duration
	TenantGrantReader                 TenantGrantReader
	OSPackageAdvisoryTargetReader     OSPackageAdvisoryTargetReader
	SBOMComponentAdvisoryTargetReader SBOMComponentAdvisoryTargetReader
	// FindingCVEIDReader loads the distinct CVE ids on active findings for
	// the findings-derived FIRST EPSS derivation (eshu-hq/eshu#9876).
	FindingCVEIDReader FindingCVEIDReader
	// NVDWindowCursorReader loads the stored NVD rolling cursor for the
	// rolling NVD window derivation (eshu-hq/eshu#9971).
	NVDWindowCursorReader NVDWindowCursorReader
	// GHSAWindowCursorReader loads the stored per-type GHSA rolling cursors
	// for the rolling GHSA window derivation (eshu-hq/eshu#10517).
	GHSAWindowCursorReader GHSAWindowCursorReader
	// TargetRefreshProgressStore persists the per-target plan times one
	// vulnerability-intelligence instance paces its configured targets
	// from (eshu-hq/eshu#9879). It is required only when a target sets
	// refresh_interval; instances without the field never touch it.
	TargetRefreshProgressStore TargetRefreshProgressStore
	// NVDBaselineCheckpointReader serves the stored NVD baseline year
	// checkpoints one baseline run resumes from (eshu-hq/eshu#10746). It is
	// required only when an instance enables derive_nvd_baseline;
	// instances without the section never touch it.
	NVDBaselineCheckpointReader NVDBaselineCheckpointReader
	// NVDBaselinePlanReader serves the per-year NVD baseline plan rows one
	// baseline run paces from and reads in flight from
	// (eshu-hq/eshu#10828). It is wired in production; a nil reader is
	// tolerated only in tests, and an enabled derivation without one
	// holds loudly instead of planning blind.
	NVDBaselinePlanReader NVDBaselinePlanReader
	// NVDBaselineTripLatchStore is the durable NVD baseline trip latch the
	// service reads before planning and writes after each hourly sample
	// (eshu-hq/eshu#10746). It is required only when an instance enables
	// derive_nvd_baseline.
	NVDBaselineTripLatchStore vulnerability.NVDBaselineTripLatchStore
	// NVDBaselineDrainStore probes the drain phase of one committed
	// baseline chunk by key (eshu-hq/eshu#10746). It is required only when
	// an instance enables derive_nvd_baseline and a checkpointed year
	// needs probing.
	NVDBaselineDrainStore vulnerability.NVDBaselineDrainStore
	// NVDBaselineTripSampler probes the winners dirty log for the hourly
	// baseline trip-line sample (eshu-hq/eshu#10746). It is required only
	// when an instance enables derive_nvd_baseline and the stored sample
	// is older than an hour.
	NVDBaselineTripSampler NVDBaselineTripSampler
	// NVDBaselineInstruments receives the #10746 service-side baseline
	// signals: the hourly trip transition and dirty gauges, the ETA and
	// not-done age gauges, and the drain probe timeout count. Nil records
	// nothing.
	NVDBaselineInstruments *telemetry.Instruments
	// NVDBaselineTickMemory is the per-run baseline memory across ticks:
	// the last reported held-year counts and the hourly progress
	// snapshots the ETA divides by. Nil degrades loudly instead of going
	// quiet.
	NVDBaselineTickMemory *NVDBaselineTickMemory
	// OSVDeltaChangedNameReader loads the delta feed's changed_name facts
	// for the change-driven replan (eshu-hq/eshu#9777 step 2). It is
	// required only when the instance opts into osv_delta_replan;
	// instances without the flag never touch it.
	OSVDeltaChangedNameReader OSVDeltaChangedNameReader
	// OSVDeltaStoredNameReader loads the packages Eshu already stores per
	// advisory id for the replan intersection. Like the changed-name
	// reader, only flag-on instances touch it.
	OSVDeltaStoredNameReader OSVDeltaStoredNameReader
	// OSVDeltaOwnedNameResolver maps intersected names onto the owned
	// inventory for the replan drain. Like the readers, only flag-on
	// instances touch it.
	OSVDeltaOwnedNameResolver OSVDeltaOwnedNameResolver
	// OSVDeltaReplanStore persists the per-instance replan queue and its
	// commit watermark. Like the readers, only flag-on instances touch it.
	OSVDeltaReplanStore  OSVDeltaReplanStore
	AWSScheduledPlanner  AWSScheduledPlanner
	AWSFreshnessTriggers AWSFreshnessTriggerStore
	AWSFreshnessPlanner  AWSFreshnessPlanner
	AWSFreshnessEvents   awsFreshnessEventCounter
	GCPFreshnessTriggers GCPFreshnessTriggerStore
	GCPFreshnessEvents   gcpFreshnessEventCounter
	// GCPFreshnessFanOut is optional. When set, it records the number of
	// scopes one GCP freshness trigger fanned out to (#4338).
	GCPFreshnessFanOut gcpFreshnessFanOutRecorder
	// ActivationDerivedScopes is optional. When set, it counts the derived
	// scopes planned for a component activation per ecosystem (#9311).
	ActivationDerivedScopes activationDerivedScopeCounter
	// ActivationDerivedScopesFenced is optional. When set, it counts the
	// go-reachability generations the commit-skew fence retracted (#10055).
	ActivationDerivedScopesFenced activationDerivedScopeCounter
	IncidentFreshnessTriggers     IncidentFreshnessTriggerStore
	GovernanceAudit               GovernanceAuditAppender
	// SemanticProviderWorker is the optional egress-gated semantic-provider
	// execution worker. It is nil unless explicitly configured, and even when
	// configured it makes no real provider traffic unless its default-OFF
	// execution flag and an enabled provider client are both supplied.
	SemanticProviderWorker *semantic.ProviderWorker
	// WorkItemRetention deletes old terminal workflow_work_items rows when
	// Config.WorkItemRetention is enabled in active mode (#8829). Run fails
	// when retention is enabled and this is nil.
	WorkItemRetention WorkItemRetentionStore
	Clock             func() time.Time
}

// Run periodically reconciles declarative collector instance state and, in
// active mode, advances workflow control-plane truth.
func (s Service) Run(ctx context.Context) error {
	if s.Store == nil {
		return fmt.Errorf("workflow coordinator store is required")
	}
	s.Config = s.Config.withDefaults()
	if err := s.Config.Validate(); err != nil {
		return err
	}
	s.logScanIntervalOverrides()
	if err := s.checkWorkItemRetention(); err != nil {
		return err
	}

	if err := s.runReconcile(ctx); err != nil {
		return fmt.Errorf("initial collector reconciliation: %w", err)
	}
	if s.Config.DeploymentMode == deploymentModeActive {
		if err := s.runReapExpiredClaims(ctx); err != nil {
			return fmt.Errorf("initial expired-claim reap: %w", err)
		}
		if err := s.runWorkflowReconciliation(ctx); err != nil {
			return fmt.Errorf("initial workflow run reconciliation: %w", err)
		}
	}
	// Retention starts after the initial run reconciliation, so runs that
	// just finished are already closed when its first pass checks run status.
	// It runs on its own loop so a pass never delays reap or reconciliation;
	// stopping it cancels an in-flight pass and waits for it.
	stopWorkItemRetention := s.startWorkItemRetention(ctx)
	defer stopWorkItemRetention()
	if s.Logger != nil {
		message := "workflow coordinator running in dark mode"
		if s.Config.DeploymentMode == deploymentModeActive {
			message = "workflow coordinator running in active mode"
		}
		s.Logger.Info(
			message,
			"deployment_mode", s.Config.DeploymentMode,
			"claims_enabled", s.Config.ClaimsEnabled,
			"collector_instances", len(s.Config.CollectorInstances),
			"reconcile_interval", s.Config.ReconcileInterval.String(),
			"run_reconcile_interval", s.Config.RunReconcileInterval.String(),
			"reap_interval", s.Config.ReapInterval.String(),
		)
	}

	reconcileTicker := time.NewTicker(s.Config.ReconcileInterval)
	defer reconcileTicker.Stop()
	var reapTicker *time.Ticker
	var runReconcileTicker *time.Ticker
	if s.Config.DeploymentMode == deploymentModeActive {
		reapTicker = time.NewTicker(s.Config.ReapInterval)
		defer reapTicker.Stop()
		runReconcileTicker = time.NewTicker(s.Config.RunReconcileInterval)
		defer runReconcileTicker.Stop()
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-reconcileTicker.C:
			if err := s.runReconcile(ctx); err != nil {
				return fmt.Errorf("reconcile collector instances: %w", err)
			}
		case <-tickerChan(reapTicker):
			if err := s.runActiveMaintenance(ctx); err != nil {
				return err
			}
		case <-tickerChan(runReconcileTicker):
			if err := s.runWorkflowReconciliation(ctx); err != nil {
				return fmt.Errorf("reconcile workflow runs: %w", err)
			}
		}
	}
}

func (s Service) now() time.Time {
	if s.Clock != nil {
		return s.Clock()
	}
	return time.Now()
}

func (s Service) runReconcile(ctx context.Context) error {
	startedAt := time.Now()
	observedAt := s.now().UTC()
	desiredCount := len(s.Config.CollectorInstances)

	if err := s.reconcilePublicAdvisoryPolicy(ctx); err != nil {
		s.recordReconcile(ctx, ReconcileObservation{
			Outcome:  reconcileOutcomeReconcileError,
			Duration: time.Since(startedAt), DesiredCount: desiredCount,
		})
		return err
	}
	if err := s.Store.ReconcileCollectorInstances(ctx, observedAt, s.Config.CollectorInstances); err != nil {
		s.recordReconcile(ctx, ReconcileObservation{
			Outcome:      reconcileOutcomeReconcileError,
			Duration:     time.Since(startedAt),
			DesiredCount: desiredCount,
		})
		return err
	}
	s.repairCollectorInstanceProjections(ctx)

	instances, err := s.Store.ListCollectorInstances(ctx)
	if err != nil {
		s.recordReconcile(ctx, ReconcileObservation{
			Outcome:      reconcileOutcomeStateReadError,
			Duration:     time.Since(startedAt),
			DesiredCount: desiredCount,
		})
		return fmt.Errorf("list durable collector instances: %w", err)
	}

	durableCount := len(instances)
	schedulingInstances, err := s.filterCollectorInstancesByEgress(ctx, observedAt, instances)
	if err != nil {
		s.recordReconcile(ctx, ReconcileObservation{
			Outcome:      reconcileOutcomeReconcileError,
			Duration:     time.Since(startedAt),
			DesiredCount: desiredCount,
			DurableCount: durableCount,
		})
		return err
	}
	drift := desiredCount - durableCount
	if drift < 0 {
		drift = -drift
	}
	// Give verified Actions deliveries the first claim at this tick. The
	// scheduled scan remains a bounded backfill when no webhook work is open.
	webhookHandoffErr := s.runCICDRunWebhookHandoff(ctx)
	if webhookHandoffErr != nil && s.Logger != nil {
		s.Logger.Warn("ci/cd webhook handoff failed; scheduled backfill continues", "error", webhookHandoffErr)
	}
	for _, scheduler := range reconcileSchedulers() {
		if err := scheduler.schedule(s, ctx, observedAt, schedulingInstances); err != nil {
			s.recordReconcile(ctx, ReconcileObservation{
				Outcome:      reconcileOutcomeReconcileError,
				Duration:     time.Since(startedAt),
				DesiredCount: desiredCount,
				DurableCount: durableCount,
			})
			return err
		}
	}
	if webhookHandoffErr != nil {
		s.recordReconcile(ctx, ReconcileObservation{
			Outcome:      reconcileOutcomeReconcileError,
			Duration:     time.Since(startedAt),
			DesiredCount: desiredCount,
			DurableCount: durableCount,
		})
		return fmt.Errorf("handoff ci/cd webhook deliveries: %w", webhookHandoffErr)
	}
	s.recordReconcile(ctx, ReconcileObservation{
		Outcome:      reconcileOutcomeSuccess,
		Duration:     time.Since(startedAt),
		DesiredCount: desiredCount,
		DurableCount: durableCount,
	})
	if drift > 0 && s.Logger != nil {
		s.Logger.Warn(
			"workflow coordinator collector instance drift detected",
			"desired_collector_instances", desiredCount,
			"durable_collector_instances", durableCount,
			"collector_instance_drift", drift,
		)
	}
	return nil
}

// repairCollectorInstanceProjections runs one repair pass after a successful
// reconcile when the store supports it. The store counts the pass on its
// instruments. A failure is logged and does not fail the tick: a reconcile
// error ends Run, and the satellite reader already fails closed on a row that
// is not current.
func (s Service) repairCollectorInstanceProjections(ctx context.Context) {
	repairer, ok := s.Store.(CollectorInstanceProjectionRepairer)
	if !ok {
		return
	}
	result, err := repairer.RepairCollectorInstanceProjections(ctx)
	if s.Logger == nil {
		return
	}
	if err != nil {
		s.Logger.Warn("collector instance projection repair failed; rows not current stay refused by the satellite reader",
			"error", err)
		return
	}
	if result.NotCurrent > 0 {
		s.Logger.Warn("collector instance projection rows still not current after repair",
			"repaired_rows", result.Repaired,
			"raced_rows", result.Raced,
			"not_current_rows", result.NotCurrent)
	}
}
