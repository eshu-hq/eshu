// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	awsfreshness "github.com/eshu-hq/eshu/go/internal/coordinator/aws/freshness"
	"github.com/eshu-hq/eshu/go/internal/coordinator/component/activation"
	"github.com/eshu-hq/eshu/go/internal/coordinator/egress"
	"github.com/eshu-hq/eshu/go/internal/coordinator/environment"
	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/aws/freshness"
	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/component/extension"
	"github.com/eshu-hq/eshu/go/internal/coordinator/schedule"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

const (
	// awsFreshnessMinIntervalEnv sets the component-route burst bound (#12470).
	awsFreshnessMinIntervalEnv     = "ESHU_WORKFLOW_COORDINATOR_AWS_FRESHNESS_MIN_INTERVAL"
	defaultAWSFreshnessMinInterval = time.Hour
	minAWSFreshnessMinInterval     = time.Minute
	maxAWSFreshnessMinInterval     = 24 * time.Hour
	// awsFreshnessOpenTargetRetryDelay is the not_before offset for a trigger
	// whose activation is open in another run: short, so the trigger is
	// claimed again soon after that run closes.
	awsFreshnessOpenTargetRetryDelay = 60 * time.Second

	// awsFreshnessActionDeferred counts a trigger returned to queued because
	// admission inserted no work item (bucket exhausted or target open).
	awsFreshnessActionDeferred = "handoff_deferred"
	// awsFreshnessActionErrorDeferred counts a trigger returned to queued
	// because the admission write failed, so dashboards can tell a failing
	// write apart from normal rate-limit and open-target deferral.
	awsFreshnessActionErrorDeferred   = "handoff_error_deferred"
	awsFreshnessActionRouteAmbiguous  = "route_ambiguous"
	awsFreshnessActionRouteUnroutable = "route_unroutable_activation"

	// awsFreshnessDeferReasonHandoffError is the deferral reason logged when
	// the component route's admission write fails.
	awsFreshnessDeferReasonHandoffError = "handoff_error"

	awsFreshnessFailureEgressDenied      = "egress_denied"
	awsFreshnessFailureTenantGrantDenied = "tenant_grant_denied"
)

// loadAWSFreshnessMinInterval reads the burst bound. An explicit value outside
// 1m..24h fails startup rather than falling back to the default.
func loadAWSFreshnessMinInterval(getenv func(string) string) (time.Duration, error) {
	interval, err := environment.Duration(getenv, awsFreshnessMinIntervalEnv, defaultAWSFreshnessMinInterval)
	if err != nil {
		return 0, err
	}
	if err := validateAWSFreshnessMinInterval(interval); err != nil {
		return 0, err
	}
	return interval, nil
}

func validateAWSFreshnessMinInterval(interval time.Duration) error {
	if interval < minAWSFreshnessMinInterval || interval > maxAWSFreshnessMinInterval {
		return fmt.Errorf("%s must be between %s and %s, got %s",
			awsFreshnessMinIntervalEnv, minAWSFreshnessMinInterval, maxAWSFreshnessMinInterval, interval)
	}
	return nil
}

// awsFreshnessMinInterval returns the configured burst bound, or the default
// for a Service built without LoadConfig.
func (s Service) awsFreshnessMinInterval() time.Duration {
	if s.Config.AWSFreshnessMinInterval > 0 {
		return s.Config.AWSFreshnessMinInterval
	}
	return defaultAWSFreshnessMinInterval
}

// awsFreshnessComponentRoute is one collector-aws-cloud activation that may
// receive component-routed freshness triggers. scopesErr is set when its
// target_scopes block is malformed; such a route is never matched.
type awsFreshnessComponentRoute struct {
	instance  workflow.CollectorInstance
	config    activation.Config
	account   string
	scopes    []freshness.ComponentTargetScope
	scopesErr error
}

// awsFreshnessComponentRoutes builds the candidate table once per handoff
// batch: enabled, claim-enabled aws activations whose host.sourceSystem is
// "aws" and whose host scope id is a valid aws:<account>:<region>[:<slice>].
func awsFreshnessComponentRoutes(instances []workflow.CollectorInstance) []awsFreshnessComponentRoute {
	routes := make([]awsFreshnessComponentRoute, 0)
	for _, instance := range instances {
		if instance.CollectorKind != scope.CollectorAWS || !shouldScheduleComponentExtension(instance) {
			continue
		}
		config, ok, err := activation.ParseConfig(instance.Configuration)
		if err != nil || !ok || config.Host == nil {
			continue
		}
		host := config.Host.Normalized()
		if host.SourceSystem != string(scope.CollectorAWS) || !awsHostScopeIDPattern.MatchString(host.Scope.ID) {
			continue
		}
		scopes, scopesErr := freshness.ParseComponentTargetScopes(config.ComponentConfig)
		routes = append(routes, awsFreshnessComponentRoute{
			instance:  instance,
			config:    config,
			account:   strings.Split(host.Scope.ID, ":")[1],
			scopes:    scopes,
			scopesErr: scopesErr,
		})
	}
	return routes
}

// selectAWSFreshnessComponentRoute picks the one activation a trigger runs:
// the narrowest matching target_scopes entry (fewest allowed_services), then
// the smallest instance id. More than one candidate is logged and counted as
// ambiguous; an activation for the trigger's account whose target_scopes is
// malformed is logged and counted as unroutable and skipped.
func (s Service) selectAWSFreshnessComponentRoute(
	ctx context.Context,
	trigger awsfreshness.StoredTrigger,
	routes []awsFreshnessComponentRoute,
) (*awsFreshnessComponentRoute, bool) {
	target := trigger.Target()
	var best *awsFreshnessComponentRoute
	bestWidth, candidates := 0, make([]string, 0, 1)
	for i := range routes {
		route := &routes[i]
		if route.account != strings.TrimSpace(target.AccountID) {
			continue
		}
		if route.scopesErr != nil {
			s.recordAWSFreshnessEvent(ctx, trigger.Kind, awsFreshnessActionRouteUnroutable)
			if s.Logger != nil {
				s.Logger.Warn("AWS freshness router skipped activation with unparsable target_scopes",
					"instance_id", route.instance.InstanceID,
					"freshness_key", trigger.FreshnessKey,
					"error", route.scopesErr)
			}
			continue
		}
		width, ok := freshness.MatchComponentTarget(target, route.scopes)
		if !ok {
			continue
		}
		candidates = append(candidates, route.instance.InstanceID)
		if best == nil || width < bestWidth || (width == bestWidth && route.instance.InstanceID < best.instance.InstanceID) {
			best, bestWidth = route, width
		}
	}
	if len(candidates) > 1 {
		slices.Sort(candidates)
		s.recordAWSFreshnessEvent(ctx, trigger.Kind, awsFreshnessActionRouteAmbiguous)
		if s.Logger != nil {
			s.Logger.Warn("AWS freshness trigger matched more than one component activation",
				"freshness_key", trigger.FreshnessKey,
				"candidates", strings.Join(candidates, ","),
				"selected_instance_id", best.instance.InstanceID)
		}
	}
	return best, best != nil
}

// handoffAWSFreshnessComponentAssignment admits one webhook-triggered run of
// the whole activation for every trigger routed to it in this batch. The
// triggers are marked handed off only when this admission inserted the work
// item; otherwise they return to queued with a not_before time
// (MarkTriggersDeferred), so a burst inside one min-interval bucket costs one
// run and no trigger is lost. A failed admission write defers them for the
// short delay too (reason handoff_error, action handoff_error_deferred) and
// returns the error.
func (s Service) handoffAWSFreshnessComponentAssignment(
	ctx context.Context,
	observedAt time.Time,
	assignment awsFreshnessAssignment,
) error {
	route := assignment.component
	instance := route.instance
	decision := s.Config.ExtensionEgressPolicy.Decide(egress.ExtensionRequest{
		ComponentID:   route.config.ComponentID,
		InstanceID:    instance.InstanceID,
		CollectorKind: instance.CollectorKind,
	})
	if decision.Action == egress.ExtensionActionDeny {
		auditErr := s.recordExtensionEgressAudit(ctx, observedAt, instance, route.config, decision)
		s.markAWSFreshnessFailed(ctx, assignment.triggers, observedAt, awsFreshnessFailureEgressDenied,
			"hosted extension egress policy denied the component activation: "+decision.Reason)
		if s.Logger != nil {
			s.Logger.Info("AWS freshness component route denied by egress policy",
				"instance_id", instance.InstanceID,
				"component_id", route.config.ComponentID,
				"reason", decision.Reason,
				"trigger_count", len(assignment.triggers))
		}
		if auditErr != nil {
			return fmt.Errorf("record AWS freshness component egress audit for %q: %w", instance.InstanceID, auditErr)
		}
		return nil
	}
	if s.ComponentExtensionPlanner == nil {
		s.markAWSFreshnessFailed(ctx, assignment.triggers, observedAt, "plan_failed", "component extension planner is not configured")
		return fmt.Errorf("component extension planner is required for AWS freshness component routing")
	}
	interval := s.awsFreshnessMinInterval()
	phase := s.instanceSchedulePhase(instance, interval)
	run, items, err := s.ComponentExtensionPlanner.PlanComponentExtensionWork(ctx, extension.PlanRequest{
		Instance:    instance,
		ObservedAt:  observedAt,
		PlanKey:     schedule.DerivedTargetPlanKeyWithPhase("freshness", observedAt, interval, phase, schedule.PlanningModeRotating),
		TriggerKind: workflow.TriggerKindWebhook,
	})
	if err != nil {
		s.markAWSFreshnessFailed(ctx, assignment.triggers, observedAt, "plan_failed", err.Error())
		return fmt.Errorf("plan AWS freshness component work for %q: %w", instance.InstanceID, err)
	}
	admitted, err := s.createWorkflowWork(ctx, instance, run, items, nil)
	if err != nil {
		// A failed admission write is treated as transient: the triggers go
		// back to queued for the short delay instead of failing terminally.
		// The error is still returned; runActiveMaintenance passes it up and
		// Run exits, so the process restarts and the next claim retries.
		admissionErr := fmt.Errorf("create AWS freshness component run for %q: %w", instance.InstanceID, err)
		if s.Logger != nil {
			s.Logger.Warn("AWS freshness component admission failed; deferring triggers",
				"instance_id", instance.InstanceID,
				"run_id", run.RunID,
				"reason", awsFreshnessDeferReasonHandoffError,
				"action", awsFreshnessActionErrorDeferred,
				"not_before", observedAt.Add(awsFreshnessOpenTargetRetryDelay),
				"trigger_count", len(assignment.triggers),
				"error", err)
		}
		if deferErr := s.deferAWSFreshnessComponentTriggers(ctx, assignment.triggers, observedAt, observedAt.Add(awsFreshnessOpenTargetRetryDelay), awsFreshnessActionErrorDeferred); deferErr != nil {
			return errors.Join(admissionErr, deferErr)
		}
		return admissionErr
	}
	if admitted.noWork {
		s.markAWSFreshnessFailed(ctx, assignment.triggers, observedAt, awsFreshnessFailureTenantGrantDenied,
			"tenant grant denied the component activation scope")
		return nil
	}
	if admitted.inserted > 0 {
		if err := s.AWSFreshnessTriggers.MarkTriggersHandedOff(ctx, assignment.triggers, observedAt); err != nil {
			return fmt.Errorf("mark AWS freshness triggers handed off: %w", err)
		}
		for _, trigger := range assignment.triggers {
			s.recordAWSFreshnessEvent(ctx, trigger.Kind, awsFreshnessActionCreated)
		}
		return nil
	}
	notBefore, reason := s.awsFreshnessDeferUntil(ctx, observedAt, run.RunID, interval, phase)
	if err := s.deferAWSFreshnessComponentTriggers(ctx, assignment.triggers, observedAt, notBefore, awsFreshnessActionDeferred); err != nil {
		return err
	}
	if s.Logger != nil {
		s.Logger.Info("AWS freshness component triggers deferred",
			"instance_id", instance.InstanceID,
			"run_id", run.RunID,
			"reason", reason,
			"action", awsFreshnessActionDeferred,
			"not_before", notBefore,
			"trigger_count", len(assignment.triggers))
	}
	return nil
}

// deferAWSFreshnessComponentTriggers returns claimed triggers to queued with
// notBefore through the fenced MarkTriggersDeferred write and counts each one
// under action (handoff_deferred or handoff_error_deferred).
func (s Service) deferAWSFreshnessComponentTriggers(
	ctx context.Context,
	triggers []awsfreshness.StoredTrigger,
	observedAt time.Time,
	notBefore time.Time,
	action string,
) error {
	if err := s.AWSFreshnessTriggers.MarkTriggersDeferred(ctx, triggers, observedAt, notBefore); err != nil {
		return fmt.Errorf("mark AWS freshness triggers deferred: %w", err)
	}
	for _, trigger := range triggers {
		s.recordAWSFreshnessEvent(ctx, trigger.Kind, action)
	}
	return nil
}

// workflowRunLookup is the read the deferral classifier needs. The Postgres
// WorkflowControlStore implements it; it returns workflow.ErrRunNotFound when
// no run row exists.
type workflowRunLookup interface {
	GetRunRequestedScopeSet(ctx context.Context, runID string) (string, error)
}

// awsFreshnessDeferUntil classifies an admission that inserted nothing. The
// guarded admission creates the run row only when it inserts an item, so a
// run row that exists means this bucket's run already ran or is running
// (bucket exhaustion: wait for the next bucket start); no run row means the
// activation is open in another run (wait the short open-target delay). A
// failed or unavailable lookup takes the short delay, which only costs an
// extra claim.
func (s Service) awsFreshnessDeferUntil(
	ctx context.Context,
	observedAt time.Time,
	runID string,
	interval time.Duration,
	phase time.Duration,
) (time.Time, string) {
	openTarget := observedAt.Add(awsFreshnessOpenTargetRetryDelay)
	lookup, ok := s.Store.(workflowRunLookup)
	if !ok {
		return openTarget, "run_lookup_unavailable"
	}
	_, err := lookup.GetRunRequestedScopeSet(ctx, runID)
	switch {
	case err == nil:
		windowStart := time.Unix(schedule.DerivedTargetWindowStartUnixWithPhase(observedAt, interval, phase), 0).UTC()
		return windowStart.Add(interval), "bucket_run_exists"
	case errors.Is(err, workflow.ErrRunNotFound):
		return openTarget, "target_open"
	default:
		if s.Logger != nil {
			s.Logger.Warn("AWS freshness deferral could not read the bucket run; using the short delay",
				"run_id", runID, "error", err)
		}
		return openTarget, "run_lookup_failed"
	}
}
