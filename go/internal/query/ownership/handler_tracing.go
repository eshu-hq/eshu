// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"net/http"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/tracing"
)

var queryHandlerTracer = tracing.HandlerTracer()

func startQueryHandlerSpan(r *http.Request, spanName, route, capability string) (*http.Request, trace.Span) {
	return tracing.StartHandlerSpanWith(queryHandlerTracer, r, spanName, route, capability)
}

// setResolveWindowAttributes records the page window and the full selector
// count so operators can tell a paged walk from a one-shot batch.
func setResolveWindowAttributes(span trace.Span, window resolveWindow) {
	span.SetAttributes(
		attribute.Int("eshu.ownership.limit", window.limit),
		attribute.Int("eshu.ownership.offset", window.offset),
		attribute.Int("eshu.ownership.selectors_total", window.total),
	)
}
