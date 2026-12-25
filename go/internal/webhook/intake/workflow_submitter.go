// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intake

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	awsfreshness "github.com/eshu-hq/eshu/go/internal/coordinator/aws/freshness"
	gcpfreshness "github.com/eshu-hq/eshu/go/internal/coordinator/gcp/freshness"
	"github.com/eshu-hq/eshu/go/internal/coordinator/schedule"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/webhook"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// ErrClaimPlaneUnavailable marks a failure to reach or complete a workflow.v1
// call against eshu-workflow, or an open-run scan that exceeded its safety
// pagination cap. Intake routes map it to HTTP 503 so the webhook satellite
// retains the delivery for redelivery rather than dropping it.
var ErrClaimPlaneUnavailable = errors.New("workflow claim plane unavailable")

const (
	// WebhookClaimPriority strictly preempts scheduled and target-class work
	// in eshu-workflow (scheduled work defaults to claim_priority = 0 and
	// ClaimNext orders claim_priority ASC, so -1 claims ahead of scheduled
	// runs and all lower-rank target classes).
	WebhookClaimPriority = -1

	// DefaultAWSComponentMinInterval is the default per-instance burst bound
	// for AWS component-activation webhook runs (#12470, #13293).
	DefaultAWSComponentMinInterval = time.Hour
	// MinAWSComponentMinInterval is the shortest allowed AWS component burst
	// bound.
	MinAWSComponentMinInterval = time.Minute
	// MaxAWSComponentMinInterval is the longest allowed AWS component burst
	// bound.
	MaxAWSComponentMinInterval = 24 * time.Hour

	defaultCoalesceWindow     = schedule.DefaultReconcileInterval
	defaultListRunsLimit      = 1000
	defaultMaxOpenRunPages    = 20
	defaultOpenRunLoadTimeout = 15 * time.Second
)

// WorkflowClaimPlane is the minimal workflow.v1 surface the intake submitter
// uses to discover active collector instances, check open runs, and admit
// webhook-triggered runs and work items. *workflow.ClaimPlaneClient satisfies
// it directly.
type WorkflowClaimPlane interface {
	ListCollectorInstances(ctx context.Context) ([]workflow.CollectorInstance, error)
	ListRuns(ctx context.Context, status workflow.RunStatus, limit int, cursor string) (workflow.RunPage, error)
	CreateRun(ctx context.Context, run workflow.Run) error
	EnqueueWorkItems(ctx context.Context, items []workflow.WorkItem) error
}

// WorkflowSubmitterConfig configures direct workflow.v1 webhook submission.
type WorkflowSubmitterConfig struct {
	// CoalesceWindow buckets timestamps into deterministic plan keys so bursts
	// of triggers targeting the same scope within one window coalesce onto one
	// run and work item. Zero defaults to schedule.DefaultReconcileInterval (30s).
	CoalesceWindow time.Duration
	// AWSComponentMinInterval bounds burst re-triggering for AWS component
	// activations by bucketing plan keys per instance over this window instead
	// of per-target CoalesceWindow. Zero defaults to
	// DefaultAWSComponentMinInterval (1h); explicit values must lie within
	// [MinAWSComponentMinInterval, MaxAWSComponentMinInterval] (1m..24h).
	AWSComponentMinInterval time.Duration
	// OpenRunPageLimit is the page size passed to ListRuns. Zero defaults to
	// 1000 (the workflow.v1 server maximum).
	OpenRunPageLimit int
	// MaxOpenRunPages caps ListRuns pagination per non-terminal status.
	// Reaching the cap with a non-empty NextCursor fails closed with
	// ErrClaimPlaneUnavailable. Zero defaults to 20.
	MaxOpenRunPages int
	// OpenRunLoadTimeout bounds the aggregate wall time spent paginating
	// ListRuns across all non-terminal statuses for one submission. Zero
	// defaults to 15s; negative values are rejected.
	OpenRunLoadTimeout time.Duration
	// ActionsDeliveryTrackerCapacity caps the bounded FIFO cache of recent
	// GitHub Actions delivery identities used to detect conflicting DeliveryID
	// replays (HTTP 409 delivery_conflict). Zero defaults to 10000; negative
	// values are rejected.
	ActionsDeliveryTrackerCapacity int
	// Logger receives structured submission outcomes. Nil disables logging.
	Logger *slog.Logger
}

// WorkflowSubmitter translates normalized AWS, GCP, incident (PagerDuty/Jira),
// and GitHub Actions webhook triggers directly into idempotent, high-priority
// workflow.v1 runs and work items on eshu-workflow without writing to legacy
// core Postgres trigger tables.
type WorkflowSubmitter struct {
	client            WorkflowClaimPlane
	cfg               WorkflowSubmitterConfig
	actionsDeliveries *actionsDeliveryTracker
}

// NewWorkflowSubmitter builds a fail-closed workflow.v1 submitter.
func NewWorkflowSubmitter(client WorkflowClaimPlane, cfg WorkflowSubmitterConfig) (*WorkflowSubmitter, error) {
	if client == nil {
		return nil, errors.New("workflow claim plane client is required")
	}
	if cfg.CoalesceWindow <= 0 {
		cfg.CoalesceWindow = defaultCoalesceWindow
	}
	if cfg.AWSComponentMinInterval == 0 {
		cfg.AWSComponentMinInterval = DefaultAWSComponentMinInterval
	}
	if cfg.AWSComponentMinInterval < MinAWSComponentMinInterval || cfg.AWSComponentMinInterval > MaxAWSComponentMinInterval {
		return nil, fmt.Errorf(
			"aws component min interval must be between %s and %s, got %s",
			MinAWSComponentMinInterval, MaxAWSComponentMinInterval, cfg.AWSComponentMinInterval,
		)
	}
	if cfg.OpenRunPageLimit <= 0 {
		cfg.OpenRunPageLimit = defaultListRunsLimit
	}
	if cfg.OpenRunPageLimit > defaultListRunsLimit {
		return nil, fmt.Errorf("open run page limit must not exceed %d", defaultListRunsLimit)
	}
	if cfg.MaxOpenRunPages <= 0 {
		cfg.MaxOpenRunPages = defaultMaxOpenRunPages
	}
	if cfg.OpenRunLoadTimeout < 0 {
		return nil, fmt.Errorf("open run load timeout must not be negative, got %s", cfg.OpenRunLoadTimeout)
	}
	if cfg.OpenRunLoadTimeout == 0 {
		cfg.OpenRunLoadTimeout = defaultOpenRunLoadTimeout
	}
	if cfg.ActionsDeliveryTrackerCapacity < 0 {
		return nil, fmt.Errorf("actions delivery tracker capacity must not be negative, got %d", cfg.ActionsDeliveryTrackerCapacity)
	}
	if cfg.ActionsDeliveryTrackerCapacity == 0 {
		cfg.ActionsDeliveryTrackerCapacity = defaultActionsDeliveryTrackerCapacity
	}
	return &WorkflowSubmitter{
		client:            client,
		cfg:               cfg,
		actionsDeliveries: newActionsDeliveryTracker(cfg.ActionsDeliveryTrackerCapacity),
	}, nil
}

// Stores returns an intake.Stores bundle with Repository kept on Postgres and
// Incident, AWS, GCP, and Actions routed through this workflow.v1 submitter.
func (s *WorkflowSubmitter) Stores(repository RepositoryStore) Stores {
	return Stores{
		Repository: repository,
		Incident:   incidentWorkflowStore{submitter: s},
		AWS:        awsWorkflowStore{submitter: s},
		GCP:        gcpWorkflowStore{submitter: s},
		Actions:    actionsWorkflowStore{submitter: s},
	}
}

type incidentWorkflowStore struct{ submitter *WorkflowSubmitter }

func (w incidentWorkflowStore) StoreIncidentFreshnessTrigger(
	ctx context.Context,
	trigger webhook.IncidentFreshnessTrigger,
	receivedAt time.Time,
) (webhook.StoredIncidentFreshnessTrigger, error) {
	return w.submitter.SubmitIncident(ctx, trigger, receivedAt)
}

type awsWorkflowStore struct{ submitter *WorkflowSubmitter }

func (w awsWorkflowStore) StoreTrigger(
	ctx context.Context,
	trigger awsfreshness.Trigger,
	receivedAt time.Time,
) (awsfreshness.StoredTrigger, error) {
	return w.submitter.SubmitAWS(ctx, trigger, receivedAt)
}

type gcpWorkflowStore struct{ submitter *WorkflowSubmitter }

func (w gcpWorkflowStore) StoreTrigger(
	ctx context.Context,
	trigger gcpfreshness.Trigger,
	receivedAt time.Time,
) (gcpfreshness.StoredTrigger, error) {
	return w.submitter.SubmitGCP(ctx, trigger, receivedAt)
}

type actionsWorkflowStore struct{ submitter *WorkflowSubmitter }

func (w actionsWorkflowStore) Store(
	ctx context.Context,
	trigger webhook.ActionsTrigger,
	receivedAt time.Time,
) (webhook.StoredActionsTrigger, error) {
	return w.submitter.SubmitActions(ctx, trigger, receivedAt)
}

// SubmitAWS resolves authorized AWS collector instances (in-tree first, then
// component activation fallback), checks non-terminal open runs, and admits
// an idempotent webhook-triggered run and work item.
func (s *WorkflowSubmitter) SubmitAWS(
	ctx context.Context,
	trigger awsfreshness.Trigger,
	receivedAt time.Time,
) (awsfreshness.StoredTrigger, error) {
	stored, err := awsfreshness.NewStoredTrigger(trigger, receivedAt)
	if err != nil {
		return awsfreshness.StoredTrigger{}, err
	}
	instances, err := s.listInstances(ctx)
	if err != nil {
		return awsfreshness.StoredTrigger{}, err
	}
	planned, ok, err := planAWSWebhook(
		ctx,
		stored,
		instances,
		receivedAt.UTC(),
		s.cfg.CoalesceWindow,
		s.cfg.AWSComponentMinInterval,
	)
	if err != nil {
		return awsfreshness.StoredTrigger{}, err
	}
	if !ok {
		s.logEvent(ctx, "webhook workflow target unauthorized",
			slog.String("route", "aws"),
			slog.String("reason", "unauthorized_target"),
		)
		stored.Status = awsfreshness.TriggerStatus(webhook.TriggerStatusIgnored)
		return stored, nil
	}
	instanceKinds := indexInstanceKinds(instances)
	open, err := s.loadOpenRuns(ctx, instanceKinds)
	if err != nil {
		return awsfreshness.StoredTrigger{}, err
	}
	admitted, coalesced, err := s.admitPlanned(ctx, open, instanceKinds, []plannedWebhookRun{planned})
	if err != nil {
		return awsfreshness.StoredTrigger{}, err
	}
	stored.Status = awsfreshness.TriggerStatusHandedOff
	if admitted == 0 && coalesced > 0 {
		stored.DuplicateCount = coalesced
	}
	s.logAdmission(ctx, "aws", admitted, coalesced)
	return stored, nil
}

// SubmitGCP resolves every authorized GCP collector instance and matching
// content-family scope for the CAI asset-change tuple, filters out scopes
// already covered by non-terminal open runs, and admits webhook runs.
func (s *WorkflowSubmitter) SubmitGCP(
	ctx context.Context,
	trigger gcpfreshness.Trigger,
	receivedAt time.Time,
) (gcpfreshness.StoredTrigger, error) {
	stored, err := gcpfreshness.NewStoredTrigger(trigger, receivedAt)
	if err != nil {
		return gcpfreshness.StoredTrigger{}, err
	}
	instances, err := s.listInstances(ctx)
	if err != nil {
		return gcpfreshness.StoredTrigger{}, err
	}
	matches := resolveGCPWebhookMatches(stored, instances)
	if len(matches) == 0 {
		s.logEvent(ctx, "webhook workflow target unauthorized",
			slog.String("route", "gcp"),
			slog.String("reason", "unauthorized_target"),
		)
		stored.Status = gcpfreshness.TriggerStatus(webhook.TriggerStatusIgnored)
		return stored, nil
	}
	instanceKinds := indexInstanceKinds(instances)
	open, err := s.loadOpenRuns(ctx, instanceKinds)
	if err != nil {
		return gcpfreshness.StoredTrigger{}, err
	}
	planKey := freshnessPlanKey(receivedAt, s.cfg.CoalesceWindow, "gcp:"+stored.FreshnessKey)
	plans, coalesced, err := planGCPWebhookMatches(matches, open, receivedAt.UTC(), planKey)
	if err != nil {
		return gcpfreshness.StoredTrigger{}, err
	}
	admitted, moreCoalesced, err := s.admitPlanned(ctx, open, instanceKinds, plans)
	if err != nil {
		return gcpfreshness.StoredTrigger{}, err
	}
	coalesced += moreCoalesced
	stored.Status = gcpfreshness.TriggerStatusHandedOff
	if admitted == 0 && coalesced > 0 {
		stored.DuplicateCount = coalesced
	}
	s.logAdmission(ctx, "gcp", admitted, coalesced)
	return stored, nil
}

// SubmitIncident resolves an authorized PagerDuty or Jira collector instance
// (in-tree first, then component activation fallback), checks non-terminal
// open runs, and admits an idempotent webhook-triggered run.
func (s *WorkflowSubmitter) SubmitIncident(
	ctx context.Context,
	trigger webhook.IncidentFreshnessTrigger,
	receivedAt time.Time,
) (webhook.StoredIncidentFreshnessTrigger, error) {
	stored, err := webhook.NewStoredIncidentFreshnessTrigger(trigger, receivedAt)
	if err != nil {
		return webhook.StoredIncidentFreshnessTrigger{}, err
	}
	instances, err := s.listInstances(ctx)
	if err != nil {
		return webhook.StoredIncidentFreshnessTrigger{}, err
	}
	planKey := freshnessPlanKey(receivedAt, s.cfg.CoalesceWindow, "incident:"+stored.FreshnessKey)
	planned, ok, err := planIncidentWebhook(ctx, stored, instances, receivedAt.UTC(), planKey)
	if err != nil {
		return webhook.StoredIncidentFreshnessTrigger{}, err
	}
	if !ok {
		s.logEvent(ctx, "webhook workflow target unauthorized",
			slog.String("route", "incident"),
			slog.String("provider", string(stored.Provider)),
			slog.String("reason", "unauthorized_target"),
		)
		stored.Status = webhook.TriggerStatusIgnored
		return stored, nil
	}
	instanceKinds := indexInstanceKinds(instances)
	open, err := s.loadOpenRuns(ctx, instanceKinds)
	if err != nil {
		return webhook.StoredIncidentFreshnessTrigger{}, err
	}
	admitted, coalesced, err := s.admitPlanned(ctx, open, instanceKinds, []plannedWebhookRun{planned})
	if err != nil {
		return webhook.StoredIncidentFreshnessTrigger{}, err
	}
	stored.Status = webhook.TriggerStatusHandedOff
	if admitted == 0 && coalesced > 0 {
		stored.DuplicateCount = coalesced
	}
	s.logAdmission(ctx, "incident", admitted, coalesced)
	return stored, nil
}

// SubmitActions resolves every authorized GitHub Actions CI/CD run collector
// instance for trigger.Repository, filters out scopes already covered by
// non-terminal open runs, and admits webhook-triggered runs. Reusing a
// non-empty DeliveryID with a different normalized trigger identity fails
// closed with webhook.ErrActionsDeliveryConflict.
func (s *WorkflowSubmitter) SubmitActions(
	ctx context.Context,
	trigger webhook.ActionsTrigger,
	receivedAt time.Time,
) (webhook.StoredActionsTrigger, error) {
	normalized := normalizeActionsTrigger(trigger)
	if err := s.actionsDeliveries.check(normalized); err != nil {
		return webhook.StoredActionsTrigger{}, err
	}
	now := receivedAt.UTC()
	stored := webhook.StoredActionsTrigger{
		ActionsTrigger: normalized,
		Status:         webhook.TriggerStatusQueued,
		ReceivedAt:     now,
		UpdatedAt:      now,
	}
	instances, err := s.listInstances(ctx)
	if err != nil {
		return webhook.StoredActionsTrigger{}, err
	}
	matches, err := resolveActionsWebhookMatches(normalized.Repository, instances)
	if err != nil {
		return webhook.StoredActionsTrigger{}, err
	}
	if len(matches) == 0 {
		if err := s.actionsDeliveries.record(normalized); err != nil {
			return webhook.StoredActionsTrigger{}, err
		}
		s.logEvent(ctx, "webhook workflow target unauthorized",
			slog.String("route", "actions"),
			slog.String("reason", "unauthorized_target"),
		)
		stored.Status = webhook.TriggerStatusIgnored
		return stored, nil
	}
	instanceKinds := indexInstanceKinds(instances)
	open, err := s.loadOpenRuns(ctx, instanceKinds)
	if err != nil {
		return webhook.StoredActionsTrigger{}, err
	}
	planKey := freshnessPlanKey(now, s.cfg.CoalesceWindow, "actions:"+normalized.Repository)
	plans, coalesced, err := planActionsWebhookMatches(ctx, matches, open, now, planKey)
	if err != nil {
		return webhook.StoredActionsTrigger{}, err
	}
	admitted, moreCoalesced, err := s.admitPlanned(ctx, open, instanceKinds, plans)
	if err != nil {
		return webhook.StoredActionsTrigger{}, err
	}
	if err := s.actionsDeliveries.record(normalized); err != nil {
		return webhook.StoredActionsTrigger{}, err
	}
	coalesced += moreCoalesced
	stored.Status = webhook.TriggerStatusHandedOff
	s.logAdmission(ctx, "actions", admitted, coalesced)
	return stored, nil
}

func (s *WorkflowSubmitter) listInstances(ctx context.Context) ([]workflow.CollectorInstance, error) {
	instances, err := s.client.ListCollectorInstances(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: list collector instances: %w", ErrClaimPlaneUnavailable, err)
	}
	return instances, nil
}

type plannedWebhookRun struct {
	run   workflow.Run
	items []workflow.WorkItem
}

func (s *WorkflowSubmitter) admitPlanned(
	ctx context.Context,
	open *openRunIndex,
	instanceKinds map[string]scope.CollectorKind,
	plans []plannedWebhookRun,
) (admitted int, coalesced int, err error) {
	for _, plan := range plans {
		sameRunOpen := open.hasRun(plan.run.RunID)
		uncovered := make([]workflow.WorkItem, 0, len(plan.items))
		for _, item := range plan.items {
			if open.hasOtherRunCoveringScope(item.CollectorKind, item.CollectorInstanceID, item.ScopeID, plan.run.RunID) {
				coalesced++
				continue
			}
			item.ClaimPriority = WebhookClaimPriority
			uncovered = append(uncovered, item)
		}
		if len(uncovered) == 0 {
			continue
		}
		if err := s.client.CreateRun(ctx, plan.run); err != nil {
			return admitted, coalesced, fmt.Errorf("%w: create run %q: %w", ErrClaimPlaneUnavailable, plan.run.RunID, err)
		}
		if err := s.client.EnqueueWorkItems(ctx, uncovered); err != nil {
			return admitted, coalesced, fmt.Errorf("%w: enqueue work items for %q: %w", ErrClaimPlaneUnavailable, plan.run.RunID, err)
		}
		indexOpenRun(ctx, open, plan.run, instanceKinds, s.cfg.Logger)
		if sameRunOpen {
			coalesced += len(uncovered)
		} else {
			admitted += len(uncovered)
		}
	}
	return admitted, coalesced, nil
}

func (s *WorkflowSubmitter) logAdmission(ctx context.Context, route string, admitted, coalesced int) {
	outcome := "admitted"
	if admitted == 0 && coalesced > 0 {
		outcome = "coalesced"
	}
	s.logEvent(ctx, "webhook workflow submission completed",
		slog.String("route", route),
		slog.String("outcome", outcome),
		slog.Int("admitted_items", admitted),
		slog.Int("coalesced_items", coalesced),
	)
}

func (s *WorkflowSubmitter) logEvent(ctx context.Context, message string, attrs ...slog.Attr) {
	if s.cfg.Logger == nil {
		return
	}
	args := make([]any, 0, len(attrs))
	for _, attr := range attrs {
		args = append(args, attr)
	}
	s.cfg.Logger.Log(ctx, slog.LevelInfo, message, args...)
}
