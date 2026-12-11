// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package progress

import (
	"context"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const meterName = "eshu/go/internal/query/security/progress"

var (
	telemetryMu   sync.Mutex
	telemetryInit bool
	durationHist  metric.Float64Histogram
	errorsCounter metric.Int64Counter
)

var durationBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

func ensureTelemetry() {
	telemetryMu.Lock()
	defer telemetryMu.Unlock()
	if telemetryInit {
		return
	}
	telemetryInit = true
	meter := otel.Meter(meterName)
	var err error
	durationHist, err = meter.Float64Histogram(
		"eshu_dp_query_security_remediation_progress_duration_seconds",
		metric.WithDescription("Security remediation progress evaluation duration by closed outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(durationBuckets...),
	)
	if err != nil {
		durationHist = nil
	}
	errorsCounter, err = meter.Int64Counter(
		"eshu_dp_query_security_remediation_progress_errors_total",
		metric.WithDescription("Security remediation progress evaluation errors by closed reason"),
		metric.WithUnit("{error}"),
	)
	if err != nil {
		errorsCounter = nil
	}
}

func recordDuration(ctx context.Context, start time.Time, outcome string) {
	ensureTelemetry()
	if durationHist != nil {
		durationHist.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(attribute.String("outcome", outcome)))
	}
}

func recordError(ctx context.Context, reason string) {
	ensureTelemetry()
	if errorsCounter != nil {
		errorsCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
	}
}
