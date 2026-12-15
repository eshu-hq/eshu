// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudtrail

import (
	"context"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	cloudTrailQueryMeterName = "eshu/go/internal/query/security/cloudtrail"
	spanCloudTrailActivity   = "query.security.cloudtrail_activity"
	routeCloudTrailActivity  = "/api/v0/security/cloudtrail/activity"
)

var (
	telemetryMu          sync.Mutex
	telemetryInitialized bool
	durationHist         metric.Float64Histogram
	errorsCounter        metric.Int64Counter
)

var queryDurationBuckets = []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

func ensureTelemetryInstruments() {
	telemetryMu.Lock()
	defer telemetryMu.Unlock()
	if telemetryInitialized {
		return
	}
	telemetryInitialized = true
	meter := otel.Meter(cloudTrailQueryMeterName)
	var err error
	durationHist, err = meter.Float64Histogram(
		"eshu_dp_query_security_cloudtrail_activity_duration_seconds",
		metric.WithDescription("Bounded CloudTrail activity summary query duration by closed outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(queryDurationBuckets...),
	)
	if err != nil {
		durationHist = nil
	}
	errorsCounter, err = meter.Int64Counter(
		"eshu_dp_query_security_cloudtrail_activity_errors_total",
		metric.WithDescription("Bounded CloudTrail activity summary query errors by closed reason"),
		metric.WithUnit("{error}"),
	)
	if err != nil {
		errorsCounter = nil
	}
}

func recordQueryDuration(ctx context.Context, start time.Time, outcome string) {
	ensureTelemetryInstruments()
	if durationHist == nil {
		return
	}
	durationHist.Record(
		ctx,
		time.Since(start).Seconds(),
		metric.WithAttributes(attribute.String("outcome", outcome)),
	)
}

func recordQueryError(ctx context.Context, reason string) {
	ensureTelemetryInstruments()
	if errorsCounter == nil {
		return
	}
	errorsCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
}
