// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"go.opentelemetry.io/otel/trace"
)

var cloudDNSHandlerTracer = tracing.HandlerTracer()

func startQueryHandlerSpan(r *http.Request, spanName, route, capability string) (*http.Request, trace.Span) {
	return tracing.StartHandlerSpanWith(cloudDNSHandlerTracer, r, spanName, route, capability)
}
