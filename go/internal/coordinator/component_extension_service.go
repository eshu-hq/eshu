// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator //nolint:dirgate // Root owns scheduling, policy, audit, and durable admission.

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	"github.com/eshu-hq/eshu/go/internal/collector/terraformstate"
	"github.com/eshu-hq/eshu/go/internal/coordinator/component/activation"
	"github.com/eshu-hq/eshu/go/internal/coordinator/egress"
	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/aws/freshness"
	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/component/extension"
	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/tfstate"
	"github.com/eshu-hq/eshu/go/internal/coordinator/vulnerability"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// ComponentExtensionPlanner plans generic component extension workflow rows.
type ComponentExtensionPlanner interface {
	PlanComponentExtensionWork(context.Context, extension.PlanRequest) (workflow.Run, []workflow.WorkItem, error)
}

func (s Service) scheduleComponentExtensionWork(
	ctx context.Context,
	observedAt time.Time,
	instances []workflow.CollectorInstance,
) error {
	if s.Config.DeploymentMode != deploymentModeActive || !s.Config.ClaimsEnabled {
		return nil
	}
	for _, instance := range instances {
		if !shouldScheduleComponentExtension(instance) {
			continue
		}
		config, configOK, configErr := activation.ParseConfig(instance.Configuration)
		if configErr == nil && configOK {
			decision := s.Config.ExtensionEgressPolicy.Decide(egress.ExtensionRequest{
				ComponentID:   config.ComponentID,
				InstanceID:    instance.InstanceID,
				CollectorKind: instance.CollectorKind,
			})
			if decision.Action == egress.ExtensionActionDeny {
				if err := s.recordExtensionEgressAudit(ctx, observedAt, instance, config, decision); err != nil {
					return fmt.Errorf("record component extension egress audit for %q: %w", instance.InstanceID, err)
				}
				if s.Logger != nil {
					s.Logger.Info(
						"workflow coordinator skipped component extension scheduling by egress policy",
						"collector_kind", instance.CollectorKind,
						"component_id", config.ComponentID,
						"instance_id", instance.InstanceID,
						"reason", decision.Reason,
					)
				}
				continue
			}
		}
		if s.ComponentExtensionPlanner == nil {
			return fmt.Errorf("component extension planner is required for active component extension collectors")
		}
		interval, err := s.scanInterval(instance)
		if err != nil {
			return fmt.Errorf("read scan interval for %q: %w", instance.InstanceID, err)
		}
		run, items, err := s.ComponentExtensionPlanner.PlanComponentExtensionWork(
			ctx,
			extension.PlanRequest{
				Instance:   instance,
				ObservedAt: observedAt,
				PlanKey:    s.scheduledPlanKey(instance, observedAt, interval),
			},
		)
		if err != nil {
			return fmt.Errorf("plan component extension work for %q: %w", instance.InstanceID, err)
		}
		// A Go reachability activation's host scope names no repository, so a
		// claim for it would have nothing to scan. Its derived scopes are its
		// only work; a bad derive block fails in the hook below.
		derivedOnly := configErr == nil && configOK && activationPlansOnlyDerivedScopes(instance.CollectorKind, config)
		if len(items) > 0 && !derivedOnly {
			if _, err := s.createWorkflowWorkIfNoOpenTargets(ctx, instance, run, items); err != nil {
				return fmt.Errorf("create component extension scheduled work for %q: %w", instance.InstanceID, err)
			}
		}
		// A kind-scoped hook plans the scopes the coordinator derives for
		// this activation (vulnerability_intelligence OSV scopes, Go
		// reachability repository scopes) as a
		// second run, after the egress decision above and through the same
		// durable admission. The open-target guard admits per scope, so an
		// open host-scope item does not block them (#9311).
		if configErr == nil && configOK {
			if err := s.scheduleActivationDerivedScopes(ctx, observedAt, instance, config, interval); err != nil {
				return err
			}
		}
	}
	return nil
}

func shouldScheduleComponentExtension(instance workflow.CollectorInstance) bool {
	if !instance.Enabled || !instance.ClaimsEnabled {
		return false
	}
	return hasComponentActivationConfiguration(instance)
}

// hasComponentActivationConfiguration reports whether the instance carries
// generic component-extension activation configuration, so the generic
// component planner owns it. A malformed or incomplete activation document
// counts: the generic planner reports that error, and no in-tree planner may
// claim the instance as well. Blank and in-tree target configuration return
// false. The generic scheduler, every in-tree kind scheduler (through
// inTreeSchedulable), and the startup claim validation in Config.Validate use
// this one check, so the two sides always partition instances without overlap
// or a gap.
func hasComponentActivationConfiguration(instance workflow.CollectorInstance) bool {
	return isComponentActivationConfiguration(instance.Configuration)
}

// isComponentActivationConfiguration is the single parse behind
// hasComponentActivationConfiguration, taking the configuration text so the
// desired-instance startup path, which has no stored row yet, shares it. Every
// caller passes the jsonb-canonical document: the scheduler and status reader
// read it back from PostgreSQL, and startup gets it from LoadConfig, which
// canonicalizes each desired configuration (workflow.CanonicalCollectorConfiguration)
// before Validate, so duplicate or case-variant keys cannot split the verdicts
// (#11722).
func isComponentActivationConfiguration(configuration string) bool {
	return activation.IsConfiguration(configuration)
}

// activationDerivedScopeCounter records derived scopes planned for a component
// activation. telemetry.Instruments.ActivationDerivedScopesPlanned satisfies
// it; a nil value disables the counter.
type activationDerivedScopeCounter interface {
	Add(ctx context.Context, incr int64, options ...metric.AddOption)
}

// activationCarriesComponentConfig reports whether the registry readback keeps
// an activation's config block as activation.Config.ComponentConfig. Only a
// component whose coordinator plans host-derived scopes, forwards component
// discovery configuration, or routes freshness triggers needs it:
// vulnerability_intelligence activations, terraform_state activations
// (#12217), aws activations (whose target_scopes the AWS freshness router
// matches triggers against, #12470), and the Go reachability scanner. Every
// other activation's stored configuration stays exactly what it was,
// including the other scanner_worker components, so their consumers see no
// change.
func activationCarriesComponentConfig(kind scope.CollectorKind, componentID string) bool {
	if kind == scope.CollectorVulnerabilityIntelligence || kind == scope.CollectorTerraformState || kind == scope.CollectorAWS {
		return true
	}
	return kind == scope.CollectorScannerWorker && strings.TrimSpace(componentID) == scannercomponent.IDGoReachability
}

// scheduleActivationDerivedScopes is the kind-scoped hook that
// scheduleComponentExtensionWork calls for each activation after the egress
// decision allowed it. It plans the scopes the coordinator derives for that
// kind, through the same readers, plan key, rotation, and durable admission
// (createWorkflowWorkIfNoOpenTargets) the in-tree scheduler uses. Kinds without
// derived scopes return at once and read nothing.
func (s Service) scheduleActivationDerivedScopes(
	ctx context.Context,
	observedAt time.Time,
	instance workflow.CollectorInstance,
	config activation.Config,
	interval time.Duration,
) error {
	switch instance.CollectorKind {
	case scope.CollectorVulnerabilityIntelligence:
		return s.scheduleVulnerabilityActivationDerivedScopes(ctx, observedAt, instance, config, interval)
	case scope.CollectorScannerWorker:
		return s.scheduleGoModuleDerivedScopes(ctx, observedAt, instance, config)
	case scope.CollectorTerraformState:
		return s.scheduleTerraformStateActivationDerivedScopes(ctx, observedAt, instance, config, interval)
	default:
		return nil
	}
}

// activationHostMismatchError reports an activation that enables derived
// scopes while its host.sourceSystem or host.scope.kind is not the collector
// kind it derives for. The worker stamps every generation with
// host.scope.kind, so derived generations under any other kind or source
// would be mislabeled against that kind's history. All three values are
// collector labels, not secrets, and the message names them.
type activationHostMismatchError struct {
	SourceSystem string
	ScopeKind    string
	Want         scope.CollectorKind
}

func (e activationHostMismatchError) Error() string {
	return fmt.Sprintf("host.sourceSystem %q and host.scope.kind %q must both be %q",
		e.SourceSystem, e.ScopeKind, e.Want)
}

// checkActivationDocumentDerivation applies [checkActivationDerivation] to a
// desired instance's configuration, which LoadConfig has already
// canonicalized (#11722). Config.Validate calls it for every
// instance, so an activation document that arrives through
// ESHU_COLLECTOR_INSTANCES_JSON fails startup the same way a registry
// activation does, and so does a disabled one, like an in-tree instance with a
// bad derive config. A configuration that is not an activation document, or a
// malformed one, returns nil here: in-tree validators own the first, and the
// generic planner reports the second at reconcile (#8919).
func checkActivationDocumentDerivation(kind scope.CollectorKind, configuration string) error {
	config, ok, err := activation.ParseConfig(configuration)
	if err != nil || !ok {
		return nil
	}
	if !activationCarriesComponentConfig(kind, config.ComponentID) {
		return nil
	}
	if _, err = checkGoModuleDerivation(kind, config); err != nil {
		return err
	}
	if _, err = checkTerraformStateActivationConfig(kind, config); err != nil {
		return err
	}
	_, err = checkActivationDerivation(kind, config)
	return err
}

func checkTerraformStateActivationConfig(kind scope.CollectorKind, config activation.Config) (bool, error) {
	if kind != scope.CollectorTerraformState {
		return false, nil
	}
	trimmed := strings.TrimSpace(string(config.ComponentConfig))
	if trimmed == "" || trimmed == "null" {
		return false, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &fields); err != nil {
		return false, fmt.Errorf("terraform_state config must be a JSON object: %w", err)
	}
	_, hasDiscovery := fields["discovery"]
	_, hasTargetScopes := fields["target_scopes"]
	_, hasAWS := fields["aws"]
	if !hasDiscovery && !hasTargetScopes && !hasAWS {
		return false, nil
	}
	if err := workflow.ValidateTerraformStateCollectorConfiguration(trimmed); err != nil {
		return false, err
	}
	return true, nil
}

func (s Service) scheduleTerraformStateActivationDerivedScopes(
	ctx context.Context,
	observedAt time.Time,
	instance workflow.CollectorInstance,
	config activation.Config,
	interval time.Duration,
) error {
	enabled, err := checkTerraformStateActivationConfig(instance.CollectorKind, config)
	if err != nil {
		return fmt.Errorf("validate terraform_state activation config for %q: %w", instance.InstanceID, err)
	}
	if !enabled {
		return nil
	}
	if s.TerraformStatePlanner == nil {
		return fmt.Errorf("terraform state planner is required for active terraform_state component activations")
	}
	planInstance := instance
	planInstance.Configuration = string(config.ComponentConfig)
	planKey := s.scheduledPlanKey(instance, observedAt, interval)
	run, items, err := s.TerraformStatePlanner.PlanTerraformStateWork(ctx, tfstate.PlanRequest{
		Instance:   planInstance,
		ObservedAt: observedAt,
		PlanKey:    planKey,
	})
	if err != nil {
		if terraformstate.IsWaitingOnGitGeneration(err) {
			s.logTerraformStateWait(instance, err)
			return nil
		}
		return fmt.Errorf("plan terraform state derived scopes for %q: %w", instance.InstanceID, err)
	}
	if len(items) == 0 {
		return nil
	}
	admitted, err := s.createWorkflowWorkIfNoOpenTargets(ctx, instance, run, items)
	if err != nil {
		return fmt.Errorf("create terraform state derived scoped work for %q: %w", instance.InstanceID, err)
	}
	if s.Logger != nil {
		s.Logger.Info(
			"workflow coordinator planned derived scopes for component activation",
			"collector_kind", instance.CollectorKind,
			"collector_instance_id", instance.InstanceID,
			"plan_key", planKey,
			"run_id", run.RunID,
			"planned_work_items", len(items),
			"enqueued_work_items", admitted,
		)
	}
	return nil
}

// checkActivationDerivation is the one rule set for an activation's derive
// block. Coordinator startup calls it twice: componentActivationRuntimeConfig
// for a registry activation and Config.Validate (through
// [checkActivationDocumentDerivation]) for every desired instance, including a
// static ESHU_COLLECTOR_INSTANCES_JSON one, so a refused block fails LoadConfig
// before any durable write. The reconcile hook calls it again as a backstop
// for a stale durable row. A kind without
// host-planned derived scopes returns a zero derivation and no error. For
// vulnerability_intelligence it returns the decoded derivation, or the error
// from [vulnerability.ActivationDerivationFromConfig] (an invalid value, or
// [workflow.DeriveListNotExplicitError] for a blank list), or an
// [activationHostMismatchError] when an enabled derivation's host — or the
// host of a derive-disabled activation carrying standing static targets
// (#9880) — is not vulnerability_intelligence. It reads nothing and logs nothing.
func checkActivationDerivation(kind scope.CollectorKind, config activation.Config) (vulnerability.ActivationDerivation, error) {
	if kind != scope.CollectorVulnerabilityIntelligence {
		return vulnerability.ActivationDerivation{}, nil
	}
	derivation, err := vulnerability.ActivationDerivationFromConfig(config.ComponentConfig)
	if err != nil {
		return vulnerability.ActivationDerivation{}, err
	}
	// Standing static targets mint on both derivation branches at
	// reconcile (#9880), stamped with the host's labels like derived
	// scopes. Validate them here, above the enabled split, so a
	// duplicate-static or undecodable block fails LoadConfig before any
	// durable write instead of passing startup and crash-failing every
	// reconcile tick in the planner.
	hostScopeID := ""
	if config.Host != nil {
		hostScopeID = config.Host.Scope.ID
	}
	standing, standingErr := vulnerability.ActivationHasStandingStaticTargets(string(config.ComponentConfig), hostScopeID)
	if standingErr != nil {
		return vulnerability.ActivationDerivation{}, standingErr
	}
	if !derivation.Enabled() && !standing {
		return vulnerability.ActivationDerivation{}, nil
	}
	if err := checkActivationHost(config, scope.CollectorVulnerabilityIntelligence); err != nil {
		return vulnerability.ActivationDerivation{}, err
	}
	if !derivation.Enabled() {
		return vulnerability.ActivationDerivation{}, nil
	}
	return derivation, nil
}

// checkActivationHost refuses an enabled derivation whose host does not label
// its generations with the collector kind it derives for.
func checkActivationHost(config activation.Config, want scope.CollectorKind) error {
	host := activationHostMismatchError{Want: want}
	if config.Host != nil {
		host.SourceSystem, host.ScopeKind = config.Host.SourceSystem, config.Host.Scope.Kind
	}
	if host.SourceSystem != string(want) || host.ScopeKind != string(want) {
		return host
	}
	return nil
}

// refuseActivationHostMismatch logs one host-mismatch refusal and returns it
// wrapped for the caller. Both the enabled-derivation check and the
// standing static gate refuse through it, so the operator signal and the
// error text stay one shape.
func (s Service) refuseActivationHostMismatch(instance workflow.CollectorInstance, hostErr activationHostMismatchError) error {
	if s.Logger != nil {
		s.Logger.Error(
			"workflow coordinator refused derived scopes for component activation",
			"collector_kind", instance.CollectorKind,
			"collector_instance_id", instance.InstanceID,
			"host_source_system", hostErr.SourceSystem,
			"host_scope_kind", hostErr.ScopeKind,
			"reason", "host_scope_kind_or_source_system_mismatch",
		)
	}
	return fmt.Errorf("plan vulnerability intelligence derived scopes for %q: %w", instance.InstanceID, hostErr)
}

func (s Service) recordActivationDerivedScopes(ctx context.Context, instance workflow.CollectorInstance, items []workflow.WorkItem) {
	if s.ActivationDerivedScopes == nil {
		return
	}
	for ecosystem, count := range vulnerability.DerivedTargetEcosystemCounts(items) {
		s.ActivationDerivedScopes.Add(ctx, int64(count), metric.WithAttributes(
			attribute.String(telemetry.MetricDimensionCollectorKind, string(instance.CollectorKind)),
			attribute.String(telemetry.MetricDimensionCollectorInstanceID, instance.InstanceID),
			attribute.String(telemetry.MetricDimensionEcosystem, ecosystem),
		))
	}
}

// awsHostScopeIDPattern matches valid AWS activation host.scope.id values:
// either a 3-part single-activation regional scope (aws:<12-digit-account>:<region>)
// or a 4-part service-sliced scope (aws:<12-digit-account>:<region>:<slice>).
var awsHostScopeIDPattern = regexp.MustCompile(`^aws:[0-9]{12}:[a-z0-9-]+(:[a-z0-9-]+)?$`)

type activationHostScopeOwner struct {
	instanceID    string
	collectorKind scope.CollectorKind
}

// validateActivationHostScopes fails closed at coordinator startup when two
// active claiming activations share one host.scope.id (across all collector
// kinds), when an aws:-prefixed host.scope.id violates the 3-part regional
// or 4-part service-slice syntax (#12027), or when an aws slice dedicated to
// one service allows others (#12543). Derived-only activations (such as
// derive_from_go_modules) never emit work on their host scope and are exempt.
func validateActivationHostScopes(instances []workflow.DesiredCollectorInstance) error {
	owners := make(map[string]activationHostScopeOwner)
	for _, instance := range instances {
		if !instance.Enabled || !instance.ClaimsEnabled {
			continue
		}
		config, ok, err := activation.ParseConfig(instance.Configuration)
		if err != nil || !ok || config.Host == nil {
			continue
		}
		host := config.Host.Normalized()
		if host.Empty() {
			continue
		}
		if activationPlansOnlyDerivedScopes(instance.CollectorKind, config) {
			continue
		}
		instanceID := strings.TrimSpace(instance.InstanceID)
		scopeID := host.Scope.ID
		if strings.HasPrefix(strings.ToLower(scopeID), "aws:") && !awsHostScopeIDPattern.MatchString(scopeID) {
			return fmt.Errorf(
				"collector instance %q (collector_kind %q) declares invalid aws host.scope.id %q: use aws:<12-digit-account>:<region> or aws:<12-digit-account>:<region>:<slice> where <slice> matches [a-z0-9-]+",
				instanceID,
				instance.CollectorKind,
				scopeID,
			)
		}
		// A slice named after one service must collect only that service, or the
		// finding pass reads the shard wrong (#12543).
		if parts := strings.Split(scopeID, ":"); instance.CollectorKind == scope.CollectorAWS && len(parts) == 4 && parts[0] == "aws" {
			if err := freshness.CheckServiceSlice(parts[3], config.ComponentConfig); err != nil {
				return fmt.Errorf("collector instance %q (collector_kind %q) declares ambiguous aws host.scope.id %q: %w",
					instanceID, instance.CollectorKind, scopeID, err)
			}
		}
		if prev, exists := owners[scopeID]; exists {
			if prev.collectorKind == scope.CollectorAWS || instance.CollectorKind == scope.CollectorAWS || strings.HasPrefix(scopeID, "aws:") {
				return fmt.Errorf(
					"duplicate activation host.scope.id %q claimed by collector instances %q (collector_kind %q) and %q (collector_kind %q): assign distinct aws:<account_id>:<region>:<slice> host.scope.id values with disjoint allowed_services so sibling activations do not supersede each other's generations",
					scopeID,
					prev.instanceID,
					prev.collectorKind,
					instanceID,
					instance.CollectorKind,
				)
			}
			return fmt.Errorf(
				"duplicate activation host.scope.id %q claimed by collector instances %q (collector_kind %q) and %q (collector_kind %q): each active claiming activation must own a distinct host.scope.id",
				scopeID,
				prev.instanceID,
				prev.collectorKind,
				instanceID,
				instance.CollectorKind,
			)
		}
		owners[scopeID] = activationHostScopeOwner{
			instanceID:    instanceID,
			collectorKind: instance.CollectorKind,
		}
	}
	return nil
}
