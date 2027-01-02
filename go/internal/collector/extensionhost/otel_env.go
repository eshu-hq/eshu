// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	extensionHostTracerName   = "eshu/extensionhost"
	spanExtensionHostRunClaim = "extensionhost.run_claim"
)

func (s *Source) startRunClaimSpan(ctx context.Context, request Request) (context.Context, trace.Span) {
	tracer := s.tracer
	if tracer == nil {
		tracer = otel.Tracer(extensionHostTracerName)
	}
	return tracer.Start(
		ctx,
		spanExtensionHostRunClaim,
		trace.WithAttributes(
			attribute.String("collector_kind", request.Claim.CollectorKind),
			attribute.String("protocol_version", request.ProtocolVersion),
		),
	)
}

func finishRunClaimSpan(span trace.Span, err error) {
	if span == nil {
		return
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "extension run_claim failed")
	}
	span.End()
}
