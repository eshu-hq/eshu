// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infra

import (
	"context"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	deployedInfraMeterName = "eshu/go/internal/query/repository/deployed/infra"
	metricDurationName     = "eshu_dp_query_repo_deployed_infrastructure_duration_seconds"
	metricErrorsName       = "eshu_dp_query_repo_deployed_infrastructure_errors_total"
)

var (
	telemetryMu          sync.Mutex
	telemetryInitialized bool
	queryDurationHist    metric.Float64Histogram
	queryErrorsCounter   metric.Int64Counter
)

var queryDurationBuckets = []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

func ensureTelemetryInstruments() {
	telemetryMu.Lock()
	defer telemetryMu.Unlock()
	if telemetryInitialized {
		return
	}
	telemetryInitialized = true
	meter := otel.Meter(deployedInfraMeterName)
	var err error
	queryDurationHist, err = meter.Float64Histogram(
		"eshu_dp_query_repo_deployed_infrastructure_duration_seconds",
		metric.WithDescription("Repository deployed-infrastructure query duration by closed outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(queryDurationBuckets...),
	)
	if err != nil {
		queryDurationHist = nil
	}
	queryErrorsCounter, err = meter.Int64Counter(
		"eshu_dp_query_repo_deployed_infrastructure_errors_total",
		metric.WithDescription("Repository deployed-infrastructure query errors by closed reason"),
		metric.WithUnit("{error}"),
	)
	if err != nil {
		queryErrorsCounter = nil
	}
}

func resetTelemetryInstrumentsForTest() {
	telemetryMu.Lock()
	defer telemetryMu.Unlock()
	telemetryInitialized = false
	queryDurationHist = nil
	queryErrorsCounter = nil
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
	queryErrorsCounter.Add(
		ctx,
		1,
		metric.WithAttributes(attribute.String("reason", reason)),
	)
}
