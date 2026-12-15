// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudtrail

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/trace"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/collector/awscloud"
	"github.com/eshu-hq/eshu/go/internal/collector/awscloud/catalog"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

const (
	// EnvAWSCloudTrailLookupEnabled is the global process-level opt-in
	// environment variable for bounded finding-anchored CloudTrail LookupEvents
	// enrichment (Arbiter Ruling 4, eshu-hq/eshu#12858). Defaults to false.
	EnvAWSCloudTrailLookupEnabled = "ESHU_AWS_CLOUDTRAIL_LOOKUP_ENABLED"

	// DefaultMaxAnchorsPerGeneration caps how many GuardDuty finding anchors
	// are enriched per (account, region) per generation.
	DefaultMaxAnchorsPerGeneration = 20

	// lookupWindowPadding extends [first_seen, last_seen] by 1h on each side,
	// clamped to awsv1.CloudTrailActivityMaxWindow (24h).
	lookupWindowPadding = time.Hour

	// WarningKindCloudTrailLookupCapped marks an aws_warning emitted when
	// bounded CloudTrail enrichment hits either the anchor or event cap.
	WarningKindCloudTrailLookupCapped = "cloudtrail_lookup_capped"

	errorClassAnchorCapReached = "anchor_cap_reached"
	errorClassEventCapReached  = "event_cap_reached"
	lookupOperationName        = "LookupEvents"
)

// LookupConfig is the per-target claim configuration for bounded
// finding-anchored CloudTrail LookupEvents enrichment. Defaults to false.
type LookupConfig struct {
	Enabled bool `json:"enabled"`
}

// ParseLookupEnvEnabled parses ESHU_AWS_CLOUDTRAIL_LOOKUP_ENABLED from getenv.
// Unset or blank returns false without error; any non-boolean spelling fails
// closed naming the environment variable.
func ParseLookupEnvEnabled(getenv func(string) string) (bool, error) {
	if getenv == nil {
		return false, nil
	}
	raw := strings.TrimSpace(getenv(EnvAWSCloudTrailLookupEnabled))
	if raw == "" {
		return false, nil
	}
	parsed, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s must be a boolean: %w", EnvAWSCloudTrailLookupEnabled, err)
	}
	return parsed, nil
}

// IsLookupEnabled enforces the dual opt-in contract: BOTH per-target
// cloudtrail_lookup.enabled AND global ESHU_AWS_CLOUDTRAIL_LOOKUP_ENABLED must
// be true for bounded CloudTrail enrichment to run.
func IsLookupEnabled(targetCfg LookupConfig, envEnabled bool) bool {
	return targetCfg.Enabled && envEnabled
}

// ActivityEnricher performs opt-in, bounded, finding-anchored CloudTrail
// LookupEvents enrichment for one (account, region) generation.
type ActivityEnricher struct {
	Client       ActivityLookupClient
	TargetConfig LookupConfig
	EnvEnabled   bool
	MaxAnchors   int
	Tracer       trace.Tracer
	Logger       *slog.Logger
	Clock        func() time.Time
}

// EnrichFromEnvelopes extracts eligible GuardDuty finding anchors from
// scanEnvelopes and runs bounded CloudTrail enrichment on them.
func (e *ActivityEnricher) EnrichFromEnvelopes(
	ctx context.Context,
	boundary awscloud.Boundary,
	scanEnvelopes []facts.Envelope,
) ([]facts.Envelope, error) {
	if e == nil || !IsLookupEnabled(e.TargetConfig, e.EnvEnabled) {
		return nil, nil
	}
	anchors := ExtractGuardDutyAnchors(scanEnvelopes, e.now(boundary))
	return e.Enrich(ctx, boundary, anchors)
}

// Enrich executes bounded, finding-anchored CloudTrail LookupEvents enrichment
// and emits aws_cloudtrail_activity_summary plus non-fatal aws_warning facts.
// AccessDenied, throttling, caps, and transient lookup errors emit aws_warning
// facts and never fail the claim.
func (e *ActivityEnricher) Enrich(
	ctx context.Context,
	boundary awscloud.Boundary,
	anchors []FindingAnchor,
) ([]facts.Envelope, error) {
	if e == nil || !IsLookupEnabled(e.TargetConfig, e.EnvEnabled) {
		return nil, nil
	}
	if e.Client == nil {
		return nil, fmt.Errorf("cloudtrail activity lookup client is required when lookup is enabled")
	}
	boundary = canonicalLookupBoundary(boundary, e.now(boundary))

	eligible := dedupeAnchorsInBatch(anchors)
	if len(eligible) == 0 {
		return nil, nil
	}
	sortAnchors(eligible)

	maxAnchors := e.MaxAnchors
	if maxAnchors <= 0 || maxAnchors > DefaultMaxAnchorsPerGeneration {
		maxAnchors = DefaultMaxAnchorsPerGeneration
	}

	var envelopes []facts.Envelope
	if len(eligible) > maxAnchors {
		dropped := len(eligible) - maxAnchors
		eligible = eligible[:maxAnchors]
		recordLookupOutcome(ctx, LookupOutcomeCapped)
		warnEnv, err := awscloud.NewWarningEnvelope(awscloud.WarningObservation{
			Boundary:    boundary,
			WarningKind: WarningKindCloudTrailLookupCapped,
			ErrorClass:  errorClassAnchorCapReached,
			Message:     fmt.Sprintf("cloudtrail bounded lookup capped at %d anchors (%d dropped)", maxAnchors, dropped),
			Attributes: map[string]any{
				"operation":       lookupOperationName,
				"cap_kind":        "anchors",
				"max_anchors":     maxAnchors,
				"dropped_anchors": dropped,
			},
		})
		if err != nil {
			return nil, fmt.Errorf("build anchor-cap aws_warning: %w", err)
		}
		envelopes = append(envelopes, warnEnv)
	}

	var (
		throttledCount int
		truncatedCount int
		errorCount     int
	)

	for _, anchor := range eligible {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("cloudtrail lookup canceled: %w", err)
		}
		anchorCtx, span := startLookupAnchorSpan(ctx, e.Tracer, boundary.AccountID, boundary.Region, anchor)

		res, err := e.Client.LookupActivity(anchorCtx, ActivityLookupRequest{
			AnchorKind:  anchor.AnchorKind,
			AnchorValue: anchor.AnchorValue,
			WindowStart: anchor.WindowStart,
			WindowEnd:   anchor.WindowEnd,
			MaxEvents:   awsv1.CloudTrailActivityMaxEvents,
		})
		if err != nil {
			errorReason := classifyLookupErrorReason(err)
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
				recordLookupOutcome(anchorCtx, LookupOutcomeError)
				finishLookupAnchorSpan(span, 0, LookupOutcomeError)
				emitLookupAuditLog(anchorCtx, e.Logger, boundary.AccountID, boundary.Region, anchor, 0, LookupOutcomeError, false, errorReason)
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					return nil, fmt.Errorf("cloudtrail lookup canceled: %w", err)
				}
				return nil, fmt.Errorf("cloudtrail lookup canceled: %w", ctx.Err())
			}

			outcome := classifyLookupOutcome(err)
			recordLookupOutcome(anchorCtx, outcome)
			finishLookupAnchorSpan(span, 0, outcome)
			emitLookupAuditLog(anchorCtx, e.Logger, boundary.AccountID, boundary.Region, anchor, 0, outcome, false, errorReason)

			if errors.Is(err, ErrLookupPermissionDenied) {
				warnEnv, warnErr := awscloud.NewWarningEnvelope(awscloud.WarningObservation{
					Boundary:    boundary,
					WarningKind: awsv1.WarningKindPermissionDenied,
					ErrorClass:  awsv1.ErrorClassAccessDenied,
					Message:     "cloudtrail:LookupEvents denied by IAM or SCP policy",
					Attributes: map[string]any{
						"operation":   lookupOperationName,
						"finding_uid": anchor.FindingUID,
					},
				})
				if warnErr != nil {
					return nil, fmt.Errorf("build permission_denied aws_warning: %w", warnErr)
				}
				envelopes = append(envelopes, warnEnv)
				// Short-circuit remaining anchors for this (account, region):
				// IAM AccessDenied applies to the whole claim credential lease.
				break
			}
			if errors.Is(err, ErrLookupThrottled) {
				throttledCount++
				continue
			}
			errorCount++
			continue
		}

		events := res.Events
		truncated := res.Truncated
		if len(events) > awsv1.CloudTrailActivityMaxEvents {
			events = events[:awsv1.CloudTrailActivityMaxEvents]
			truncated = true
		}

		outcome := LookupOutcomeOK
		switch {
		case truncated:
			outcome = LookupOutcomeCapped
			truncatedCount++
		case len(events) == 0:
			outcome = LookupOutcomeEmpty
		}
		recordLookupOutcome(anchorCtx, outcome)
		finishLookupAnchorSpan(span, len(events), outcome)
		emitLookupAuditLog(anchorCtx, e.Logger, boundary.AccountID, boundary.Region, anchor, len(events), outcome, truncated, "")

		summaryEnv, err := awscloud.NewCloudTrailActivitySummaryEnvelope(awscloud.CloudTrailActivitySummaryObservation{
			Boundary:               boundary,
			AnchorFindingUID:       anchor.FindingUID,
			AnchorFindingUpdatedAt: anchor.UpdatedAt,
			AnchorKind:             anchor.AnchorKind,
			AnchorValue:            anchor.AnchorValue,
			WindowStart:            anchor.WindowStart.UTC().Format(time.RFC3339),
			WindowEnd:              anchor.WindowEnd.UTC().Format(time.RFC3339),
			Events:                 events,
			Truncated:              truncated,
			SourceService:          firstNonEmpty(anchor.SourceService, "guardduty"),
		})
		if err != nil {
			return nil, fmt.Errorf("build aws_cloudtrail_activity_summary envelope: %w", err)
		}
		envelopes = append(envelopes, summaryEnv)
	}

	return appendSummaryLookupWarnings(envelopes, boundary, truncatedCount, throttledCount, errorCount)
}

func appendSummaryLookupWarnings(
	envelopes []facts.Envelope,
	boundary awscloud.Boundary,
	truncatedCount int,
	throttledCount int,
	errorCount int,
) ([]facts.Envelope, error) {
	if truncatedCount > 0 {
		warnEnv, err := awscloud.NewWarningEnvelope(awscloud.WarningObservation{
			Boundary:    boundary,
			WarningKind: WarningKindCloudTrailLookupCapped,
			ErrorClass:  errorClassEventCapReached,
			Message:     fmt.Sprintf("cloudtrail bounded lookup truncated %d anchor(s) at %d events", truncatedCount, awsv1.CloudTrailActivityMaxEvents),
			Attributes: map[string]any{
				"operation":         lookupOperationName,
				"cap_kind":          "events",
				"max_events":        awsv1.CloudTrailActivityMaxEvents,
				"truncated_anchors": truncatedCount,
			},
		})
		if err != nil {
			return nil, fmt.Errorf("build event-cap aws_warning: %w", err)
		}
		envelopes = append(envelopes, warnEnv)
	}
	if throttledCount > 0 {
		warnEnv, err := awscloud.NewWarningEnvelope(awscloud.WarningObservation{
			Boundary:    boundary,
			WarningKind: awscloud.WarningThrottleSustained,
			ErrorClass:  awsv1.ErrorClassThrottled,
			Message:     fmt.Sprintf("cloudtrail:LookupEvents throttled for %d anchor(s)", throttledCount),
			Attributes: map[string]any{
				"operation":         lookupOperationName,
				"throttled_anchors": throttledCount,
			},
		})
		if err != nil {
			return nil, fmt.Errorf("build throttle aws_warning: %w", err)
		}
		envelopes = append(envelopes, warnEnv)
	}
	if errorCount > 0 {
		warnEnv, err := awscloud.NewWarningEnvelope(awscloud.WarningObservation{
			Boundary:    boundary,
			WarningKind: awsv1.WarningKindLoaderFailed,
			ErrorClass:  awsv1.ErrorClassLoaderError,
			Message:     fmt.Sprintf("cloudtrail:LookupEvents failed for %d anchor(s)", errorCount),
			Attributes: map[string]any{
				"operation":      lookupOperationName,
				"failed_anchors": errorCount,
			},
		})
		if err != nil {
			return nil, fmt.Errorf("build error aws_warning: %w", err)
		}
		envelopes = append(envelopes, warnEnv)
	}
	return envelopes, nil
}

func dedupeAnchorsInBatch(anchors []FindingAnchor) []FindingAnchor {
	seenBatch := make(map[AnchorKey]struct{}, len(anchors))
	out := make([]FindingAnchor, 0, len(anchors))
	for _, anchor := range anchors {
		key := AnchorKey{
			FindingUID: strings.TrimSpace(anchor.FindingUID),
			UpdatedAt:  strings.TrimSpace(anchor.UpdatedAt),
		}
		if key.FindingUID == "" || key.UpdatedAt == "" {
			continue
		}
		if _, dup := seenBatch[key]; dup {
			continue
		}
		seenBatch[key] = struct{}{}
		out = append(out, anchor)
	}
	return out
}

func (e *ActivityEnricher) now(boundary awscloud.Boundary) time.Time {
	if !boundary.ObservedAt.IsZero() {
		return boundary.ObservedAt.UTC()
	}
	if e != nil && e.Clock != nil {
		return e.Clock().UTC()
	}
	return time.Now().UTC()
}

func canonicalLookupBoundary(boundary awscloud.Boundary, now time.Time) awscloud.Boundary {
	if strings.TrimSpace(boundary.ServiceKind) == "" {
		boundary.ServiceKind = catalog.ServiceCloudTrail
	}
	if boundary.ObservedAt.IsZero() {
		boundary.ObservedAt = now.UTC()
	}
	return boundary
}

func classifyLookupOutcome(err error) string {
	switch {
	case errors.Is(err, ErrLookupPermissionDenied):
		return LookupOutcomePermissionDenied
	case errors.Is(err, ErrLookupThrottled):
		return LookupOutcomeThrottled
	default:
		return LookupOutcomeError
	}
}
