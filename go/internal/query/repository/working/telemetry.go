// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package working

import (
	"context"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// meterName is the OTEL meter for this package. The metric names stay as
// literals at registration so the telemetry-coverage verifier can find them.
const meterName = "eshu/go/internal/query/repository/working"

var (
	telemetryOnce      sync.Once
	queryDurationHist  metric.Float64Histogram
	queryErrorsCounter metric.Int64Counter
)

// queryDurationBuckets match the neo4jQueryBuckets the telemetry bucket audit
// pins for repository query histograms.
var queryDurationBuckets = []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

func ensureTelemetryInstruments() {
	telemetryOnce.Do(func() {
		meter := otel.Meter(meterName)
		var err error
		queryDurationHist, err = meter.Float64Histogram(
			"eshu_dp_query_repo_working_context_duration_seconds",
			metric.WithDescription("Repository working-context query duration by closed outcome"),
			metric.WithUnit("s"),
			metric.WithExplicitBucketBoundaries(queryDurationBuckets...),
		)
		if err != nil {
			queryDurationHist = nil
		}
		queryErrorsCounter, err = meter.Int64Counter(
			"eshu_dp_query_repo_working_context_errors_total",
			metric.WithDescription("Repository working-context query errors by closed reason"),
			metric.WithUnit("{error}"),
		)
		if err != nil {
			queryErrorsCounter = nil
		}
	})
}

// recordQueryDuration records one request's wall time under a closed outcome:
// ok, invalid_request, not_found, unsupported_capability, backend_unavailable,
// query_error, or budget_exceeded.
func recordQueryDuration(ctx context.Context, start time.Time, outcome string) {
	ensureTelemetryInstruments()
	if queryDurationHist == nil {
		return
	}
	queryDurationHist.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(attribute.String("outcome", outcome)))
}

// recordQueryError counts one failed or rejected request under a closed reason
// drawn from the non-ok outcomes.
func recordQueryError(ctx context.Context, reason string) {
	ensureTelemetryInstruments()
	if queryErrorsCounter == nil {
		return
	}
	queryErrorsCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
}
