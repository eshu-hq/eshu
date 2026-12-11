// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package posture

import (
	"context"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const meterName = "eshu/go/internal/query/security/compute/posture"

var (
	telemetryMu         sync.Mutex
	telemetryInit       bool
	listDurationHist    metric.Float64Histogram
	listErrorsCounter   metric.Int64Counter
	summaryDurationHist metric.Float64Histogram
	summaryErrorsCount  metric.Int64Counter
)

var durationBuckets = []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

func ensureTelemetry() {
	telemetryMu.Lock()
	defer telemetryMu.Unlock()
	if telemetryInit {
		return
	}
	telemetryInit = true
	meter := otel.Meter(meterName)
	var err error
	listDurationHist, err = meter.Float64Histogram(
		"eshu_dp_query_security_compute_posture_duration_seconds",
		metric.WithDescription("Fleet compute posture list query duration by closed outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(durationBuckets...),
	)
	if err != nil {
		listDurationHist = nil
	}
	listErrorsCounter, err = meter.Int64Counter(
		"eshu_dp_query_security_compute_posture_errors_total",
		metric.WithDescription("Fleet compute posture list query errors by closed reason"),
		metric.WithUnit("{error}"),
	)
	if err != nil {
		listErrorsCounter = nil
	}
	summaryDurationHist, err = meter.Float64Histogram(
		"eshu_dp_query_security_compute_posture_summary_duration_seconds",
		metric.WithDescription("Fleet compute posture summary rollup duration by closed outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(durationBuckets...),
	)
	if err != nil {
		summaryDurationHist = nil
	}
	summaryErrorsCount, err = meter.Int64Counter(
		"eshu_dp_query_security_compute_posture_summary_errors_total",
		metric.WithDescription("Fleet compute posture summary rollup errors by closed reason"),
		metric.WithUnit("{error}"),
	)
	if err != nil {
		summaryErrorsCount = nil
	}
}

func recordListDuration(ctx context.Context, start time.Time, outcome string) {
	ensureTelemetry()
	if listDurationHist != nil {
		listDurationHist.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(attribute.String("outcome", outcome)))
	}
}

func recordListError(ctx context.Context, reason string) {
	ensureTelemetry()
	if listErrorsCounter != nil {
		listErrorsCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
	}
}

func recordSummaryDuration(ctx context.Context, start time.Time, outcome string) {
	ensureTelemetry()
	if summaryDurationHist != nil {
		summaryDurationHist.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(attribute.String("outcome", outcome)))
	}
}

func recordSummaryError(ctx context.Context, reason string) {
	ensureTelemetry()
	if summaryErrorsCount != nil {
		summaryErrorsCount.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
	}
}
