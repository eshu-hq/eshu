// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"net/http"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Span names for the three fleet observability asset list endpoints (#12237).
const (
	SpanQueryObservabilityDashboardsList = telemetry.SpanQueryObservabilityDashboardsList
	SpanQueryObservabilityRulesList      = telemetry.SpanQueryObservabilityRulesList
	SpanQueryObservabilitySignalsList    = telemetry.SpanQueryObservabilitySignalsList
)

// assetsHandlerTracer is this package's tracer and the seam its span tests
// swap without mutating the shared handler tracer.
var assetsHandlerTracer = tracing.HandlerTracer()

// startQueryHandlerSpan wraps one fleet observability asset route in a stable
// span with low-cardinality http.route and eshu.capability attributes.
func startQueryHandlerSpan(r *http.Request, spanName, route, capability string) (*http.Request, trace.Span) {
	return tracing.StartHandlerSpanWith(assetsHandlerTracer, r, spanName, route, capability)
}
