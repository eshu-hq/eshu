// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudtrail

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

const (
	cloudTrailLookupMeterName = "eshu/go/internal/collector/awscloud/service/cloudtrail"

	// SpanAWSCloudTrailLookupAnchor is the per-anchor OTel span emitted for
	// bounded finding-anchored CloudTrail LookupEvents enrichment. It carries
	// ONLY hashed anchor identity, window bounds, and event count — never raw
	// access keys, ARNs, or event content.
	SpanAWSCloudTrailLookupAnchor = "aws.cloudtrail.lookup_anchor"

	// MetricAWSCloudTrailLookupOutcomesTotal counts bounded CloudTrail
	// LookupEvents outcomes by closed outcome label.
	MetricAWSCloudTrailLookupOutcomesTotal = "eshu_dp_aws_cloudtrail_lookup_outcomes_total"

	// Closed outcome label values for MetricAWSCloudTrailLookupOutcomesTotal.
	LookupOutcomeOK               = "ok"
	LookupOutcomeEmpty            = "empty"
	LookupOutcomePermissionDenied = "permission_denied"
	LookupOutcomeThrottled        = "throttled"
	LookupOutcomeCapped           = "capped"
	LookupOutcomeError            = "error"
)

var (
	lookupTelemetryMu   sync.Mutex
	lookupTelemetryInit bool
	lookupOutcomesCount metric.Int64Counter
)

func ensureLookupTelemetryInstruments() {
	lookupTelemetryMu.Lock()
	defer lookupTelemetryMu.Unlock()
	if lookupTelemetryInit {
		return
	}
	lookupTelemetryInit = true
	meter := otel.Meter(cloudTrailLookupMeterName)
	var err error
	lookupOutcomesCount, err = meter.Int64Counter(
		"eshu_dp_aws_cloudtrail_lookup_outcomes_total",
		metric.WithDescription("Bounded finding-anchored AWS CloudTrail LookupEvents outcomes by closed outcome"),
		metric.WithUnit("{lookup}"),
	)
	if err != nil {
		lookupOutcomesCount = nil
	}
}

// resetLookupTelemetryForTest resets the cached OTel counter so unit tests
// using an in-memory metric.ManualReader pick up the test MeterProvider.
func resetLookupTelemetryForTest() {
	lookupTelemetryMu.Lock()
	defer lookupTelemetryMu.Unlock()
	lookupTelemetryInit = false
	lookupOutcomesCount = nil
}

func recordLookupOutcome(ctx context.Context, outcome string) {
	ensureLookupTelemetryInstruments()
	if lookupOutcomesCount == nil {
		return
	}
	lookupOutcomesCount.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", outcome)))
}

// hashLookupAnchor returns a 16-hex-character SHA-256 prefix over the anchor
// kind and value so OTel span attributes correlate anchors without ever
// recording raw AWS access keys or principal ARNs.
func hashLookupAnchor(anchorKind, anchorValue string) string {
	sum := sha256.Sum256([]byte(anchorKind + ":" + anchorValue))
	return hex.EncodeToString(sum[:8])
}

func startLookupAnchorSpan(
	ctx context.Context,
	tracer trace.Tracer,
	accountID string,
	region string,
	anchor FindingAnchor,
) (context.Context, trace.Span) {
	if tracer == nil {
		return ctx, trace.SpanFromContext(ctx)
	}
	return tracer.Start(ctx, SpanAWSCloudTrailLookupAnchor, trace.WithAttributes(
		attribute.String("aws.account_id", accountID),
		attribute.String("aws.region", region),
		attribute.String("cloudtrail.anchor_kind", anchor.AnchorKind),
		attribute.String("cloudtrail.anchor_hash", hashLookupAnchor(anchor.AnchorKind, anchor.AnchorValue)),
		attribute.String("cloudtrail.window_start", anchor.WindowStart.UTC().Format("2006-01-02T15:04:05Z")),
		attribute.String("cloudtrail.window_end", anchor.WindowEnd.UTC().Format("2006-01-02T15:04:05Z")),
	))
}

func finishLookupAnchorSpan(span trace.Span, eventCount int, outcome string) {
	if span == nil {
		return
	}
	span.SetAttributes(
		attribute.Int("cloudtrail.event_count", eventCount),
		attribute.String("cloudtrail.outcome", outcome),
	)
	span.End()
}

func emitLookupAuditLog(
	ctx context.Context,
	logger *slog.Logger,
	accountID string,
	region string,
	anchor FindingAnchor,
	eventCount int,
	outcome string,
	truncated bool,
) {
	if logger == nil {
		return
	}
	logger.InfoContext(ctx, "aws cloudtrail bounded lookup completed",
		"finding_uid", anchor.FindingUID,
		"account_id", accountID,
		"region", region,
		"window_start", anchor.WindowStart.UTC().Format("2006-01-02T15:04:05Z"),
		"window_end", anchor.WindowEnd.UTC().Format("2006-01-02T15:04:05Z"),
		"event_count", eventCount,
		"outcome", outcome,
		"truncated", truncated,
	)
}
