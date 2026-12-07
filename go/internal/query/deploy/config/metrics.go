// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"context"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/tracing"
)

var deployConfigHandlerTracer = tracing.HandlerTracer()

func startQueryHandlerSpan(r *http.Request, spanName, route, capability string) (*http.Request, trace.Span) {
	return tracing.StartHandlerSpanWith(deployConfigHandlerTracer, r, spanName, route, capability)
}

func (h *Handler) recordQuery(ctx context.Context, startedAt time.Time, err error) {
	if h == nil || h.Instruments == nil {
		return
	}
	outcome := "ok"
	if err != nil {
		outcome = "error"
		if h.Instruments.DeploymentConfigQueryErrors != nil {
			h.Instruments.DeploymentConfigQueryErrors.Add(ctx, 1)
		}
	}
	if h.Instruments.DeploymentConfigQueryDuration != nil {
		h.Instruments.DeploymentConfigQueryDuration.Record(
			ctx,
			time.Since(startedAt).Seconds(),
			metric.WithAttributes(attribute.String("outcome", outcome)),
		)
	}
}
