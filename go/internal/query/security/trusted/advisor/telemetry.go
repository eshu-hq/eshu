// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisor

import (
	"context"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const meterName = "eshu/go/internal/query/security/trusted/advisor"

var (
	telemetryMu           sync.Mutex
	telemetryInit         bool
	summaryDurationHist   metric.Float64Histogram
	summaryErrorsCounter  metric.Int64Counter
	checksDurationHist    metric.Float64Histogram
	checksErrorsCounter   metric.Int64Counter
	resourcesDurationHist metric.Float64Histogram
	resourcesErrorsCount  metric.Int64Counter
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
	summaryDurationHist, err = meter.Float64Histogram(
		"eshu_dp_query_security_trusted_advisor_summary_duration_seconds",
		metric.WithDescription("Trusted Advisor check summary duration by closed outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(durationBuckets...),
	)
	if err != nil {
		summaryDurationHist = nil
	}
	summaryErrorsCounter, err = meter.Int64Counter(
		"eshu_dp_query_security_trusted_advisor_summary_errors_total",
		metric.WithDescription("Trusted Advisor check summary errors by closed reason"),
		metric.WithUnit("{error}"),
	)
	if err != nil {
		summaryErrorsCounter = nil
	}
	checksDurationHist, err = meter.Float64Histogram(
		"eshu_dp_query_security_trusted_advisor_checks_duration_seconds",
		metric.WithDescription("Trusted Advisor checks list duration by closed outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(durationBuckets...),
	)
	if err != nil {
		checksDurationHist = nil
	}
	checksErrorsCounter, err = meter.Int64Counter(
		"eshu_dp_query_security_trusted_advisor_checks_errors_total",
		metric.WithDescription("Trusted Advisor checks list errors by closed reason"),
		metric.WithUnit("{error}"),
	)
	if err != nil {
		checksErrorsCounter = nil
	}
	resourcesDurationHist, err = meter.Float64Histogram(
		"eshu_dp_query_security_trusted_advisor_resources_duration_seconds",
		metric.WithDescription("Trusted Advisor flagged resources list duration by closed outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(durationBuckets...),
	)
	if err != nil {
		resourcesDurationHist = nil
	}
	resourcesErrorsCount, err = meter.Int64Counter(
		"eshu_dp_query_security_trusted_advisor_resources_errors_total",
		metric.WithDescription("Trusted Advisor flagged resources list errors by closed reason"),
		metric.WithUnit("{error}"),
	)
	if err != nil {
		resourcesErrorsCount = nil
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
	if summaryErrorsCounter != nil {
		summaryErrorsCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
	}
}

func recordChecksDuration(ctx context.Context, start time.Time, outcome string) {
	ensureTelemetry()
	if checksDurationHist != nil {
		checksDurationHist.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(attribute.String("outcome", outcome)))
	}
}

func recordChecksError(ctx context.Context, reason string) {
	ensureTelemetry()
	if checksErrorsCounter != nil {
		checksErrorsCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
	}
}

func recordResourcesDuration(ctx context.Context, start time.Time, outcome string) {
	ensureTelemetry()
	if resourcesDurationHist != nil {
		resourcesDurationHist.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(attribute.String("outcome", outcome)))
	}
}

func recordResourcesError(ctx context.Context, reason string) {
	ensureTelemetry()
	if resourcesErrorsCount != nil {
		resourcesErrorsCount.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
	}
}
