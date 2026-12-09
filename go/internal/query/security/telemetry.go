// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const securityMeterName = "eshu/go/internal/query/security"

var (
	telemetryMu                 sync.Mutex
	telemetryInitialized        bool
	queryDurationHist           metric.Float64Histogram
	queryErrorsCounter          metric.Int64Counter
	findingsDurationHist        metric.Float64Histogram
	findingsErrorsCounter       metric.Int64Counter
	findingsSummaryDurationHist metric.Float64Histogram
	findingsSummaryErrorsCount  metric.Int64Counter
	cveCorrDurationHist         metric.Float64Histogram
	cveCorrErrorsCounter        metric.Int64Counter
	postureDurationHist         metric.Float64Histogram
	postureErrorsCounter        metric.Int64Counter
	remediationDurationHist     metric.Float64Histogram
	remediationErrorsCounter    metric.Int64Counter
)

var queryDurationBuckets = []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

func ensureTelemetryInstruments() {
	telemetryMu.Lock()
	defer telemetryMu.Unlock()
	if telemetryInitialized {
		return
	}
	telemetryInitialized = true
	meter := otel.Meter(securityMeterName)
	var err error
	queryDurationHist, err = meter.Float64Histogram(
		"eshu_dp_query_toxic_combinations_duration_seconds",
		metric.WithDescription("Toxic combinations query duration by closed outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(queryDurationBuckets...),
	)
	if err != nil {
		queryDurationHist = nil
	}
	queryErrorsCounter, err = meter.Int64Counter(
		"eshu_dp_query_toxic_combinations_errors_total",
		metric.WithDescription("Toxic combinations query errors by closed reason"),
		metric.WithUnit("{error}"),
	)
	if err != nil {
		queryErrorsCounter = nil
	}
	findingsDurationHist, err = meter.Float64Histogram(
		"eshu_dp_query_security_findings_duration_seconds",
		metric.WithDescription("Cloud security findings query duration by closed outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(queryDurationBuckets...),
	)
	if err != nil {
		findingsDurationHist = nil
	}
	findingsErrorsCounter, err = meter.Int64Counter(
		"eshu_dp_query_security_findings_errors_total",
		metric.WithDescription("Cloud security findings query errors by closed reason"),
		metric.WithUnit("{error}"),
	)
	if err != nil {
		findingsErrorsCounter = nil
	}
	findingsSummaryDurationHist, err = meter.Float64Histogram(
		"eshu_dp_query_security_findings_summary_duration_seconds",
		metric.WithDescription("Cloud security findings summary query duration by closed outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(queryDurationBuckets...),
	)
	if err != nil {
		findingsSummaryDurationHist = nil
	}
	findingsSummaryErrorsCount, err = meter.Int64Counter(
		"eshu_dp_query_security_findings_summary_errors_total",
		metric.WithDescription("Cloud security findings summary query errors by closed reason"),
		metric.WithUnit("{error}"),
	)
	if err != nil {
		findingsSummaryErrorsCount = nil
	}
	cveCorrDurationHist, err = meter.Float64Histogram(
		"eshu_dp_query_security_cve_correlation_duration_seconds",
		metric.WithDescription("Cross-domain CVE correlation query duration by closed outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(queryDurationBuckets...),
	)
	if err != nil {
		cveCorrDurationHist = nil
	}
	cveCorrErrorsCounter, err = meter.Int64Counter(
		"eshu_dp_query_security_cve_correlation_errors_total",
		metric.WithDescription("Cross-domain CVE correlation query errors by closed reason"),
		metric.WithUnit("{error}"),
	)
	if err != nil {
		cveCorrErrorsCounter = nil
	}
	postureDurationHist, err = meter.Float64Histogram(
		"eshu_dp_query_security_posture_duration_seconds",
		metric.WithDescription("Composite DevSecOps posture query duration by closed outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(queryDurationBuckets...),
	)
	if err != nil {
		postureDurationHist = nil
	}
	postureErrorsCounter, err = meter.Int64Counter(
		"eshu_dp_query_security_posture_errors_total",
		metric.WithDescription("Composite DevSecOps posture query errors by closed reason"),
		metric.WithUnit("{error}"),
	)
	if err != nil {
		postureErrorsCounter = nil
	}
	remediationDurationHist, err = meter.Float64Histogram(
		"eshu_dp_query_security_remediation_top_actions_duration_seconds",
		metric.WithDescription("Top remediation actions ranking query duration by closed outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(queryDurationBuckets...),
	)
	if err != nil {
		remediationDurationHist = nil
	}
	remediationErrorsCounter, err = meter.Int64Counter(
		"eshu_dp_query_security_remediation_top_actions_errors_total",
		metric.WithDescription("Top remediation actions ranking query errors by closed reason"),
		metric.WithUnit("{error}"),
	)
	if err != nil {
		remediationErrorsCounter = nil
	}
}

func recordQueryDuration(ctx context.Context, start time.Time, outcome string) {
	ensureTelemetryInstruments()
	if queryDurationHist == nil {
		return
	}
	queryDurationHist.Record(
		ctx,
		time.Since(start).Seconds(),
		metric.WithAttributes(attribute.String("outcome", outcome)),
	)
}

func recordQueryError(ctx context.Context, reason string) {
	ensureTelemetryInstruments()
	if queryErrorsCounter == nil {
		return
	}
	queryErrorsCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
}

func recordFindingsDuration(ctx context.Context, start time.Time, outcome string) {
	ensureTelemetryInstruments()
	if findingsDurationHist == nil {
		return
	}
	findingsDurationHist.Record(
		ctx,
		time.Since(start).Seconds(),
		metric.WithAttributes(attribute.String("outcome", outcome)),
	)
}

func recordFindingsError(ctx context.Context, reason string) {
	ensureTelemetryInstruments()
	if findingsErrorsCounter == nil {
		return
	}
	findingsErrorsCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
}

func recordFindingsSummaryDuration(ctx context.Context, start time.Time, outcome string) {
	ensureTelemetryInstruments()
	if findingsSummaryDurationHist == nil {
		return
	}
	findingsSummaryDurationHist.Record(
		ctx,
		time.Since(start).Seconds(),
		metric.WithAttributes(attribute.String("outcome", outcome)),
	)
}

func recordFindingsSummaryError(ctx context.Context, reason string) {
	ensureTelemetryInstruments()
	if findingsSummaryErrorsCount == nil {
		return
	}
	findingsSummaryErrorsCount.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
}

func recordCVECorrelationDuration(ctx context.Context, start time.Time, outcome string) {
	ensureTelemetryInstruments()
	if cveCorrDurationHist == nil {
		return
	}
	cveCorrDurationHist.Record(
		ctx,
		time.Since(start).Seconds(),
		metric.WithAttributes(attribute.String("outcome", outcome)),
	)
}

func recordCVECorrelationError(ctx context.Context, reason string) {
	ensureTelemetryInstruments()
	if cveCorrErrorsCounter == nil {
		return
	}
	cveCorrErrorsCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
}

func recordPostureDuration(ctx context.Context, start time.Time, outcome string) {
	ensureTelemetryInstruments()
	if postureDurationHist == nil {
		return
	}
	postureDurationHist.Record(
		ctx,
		time.Since(start).Seconds(),
		metric.WithAttributes(attribute.String("outcome", outcome)),
	)
}

func recordPostureError(ctx context.Context, reason string) {
	ensureTelemetryInstruments()
	if postureErrorsCounter == nil {
		return
	}
	postureErrorsCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
}

func recordRemediationDuration(ctx context.Context, start time.Time, outcome string) {
	ensureTelemetryInstruments()
	if remediationDurationHist == nil {
		return
	}
	remediationDurationHist.Record(
		ctx,
		time.Since(start).Seconds(),
		metric.WithAttributes(attribute.String("outcome", outcome)),
	)
}

func recordRemediationError(ctx context.Context, reason string) {
	ensureTelemetryInstruments()
	if remediationErrorsCounter == nil {
		return
	}
	remediationErrorsCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
}
