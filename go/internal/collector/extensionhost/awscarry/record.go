// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"context"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// recordSlice emits the counters, the age observation, and the structured log
// for one decided slice. rows is the number of source rows the outcome
// covers: the rows carried, or the rows an expired slice dropped. age is the
// age of the slice's oldest carryable row and is meaningful only for the
// carried and expired outcomes; ageKnown is false when the oldest row has no
// observed_at, and then no age is observed or logged.
func (c *Carrier) recordSlice(
	ctx context.Context, item workflow.WorkItem, slice Slice, marker Marker, outcome string, rows int, age time.Duration, ageKnown bool,
) {
	RecordSliceOutcome(ctx, c.instruments, slice.ErrorClass, outcome, rows)
	hasAge := (outcome == OutcomeCarried || outcome == OutcomeExpired) && ageKnown
	if hasAge {
		RecordSliceAge(ctx, c.instruments, slice.ErrorClass, outcome, age)
	}
	if c.logger == nil {
		return
	}
	attrs := []any{
		slog.String(telemetry.LogKeyScopeID, item.ScopeID),
		slog.String(telemetry.LogKeyGenerationID, item.GenerationID),
		slog.String("service_kind", slice.ServiceKind),
		slog.String("region", slice.Region),
		slog.String("error_class", slice.ErrorClass),
		slog.String("error_code", slice.ErrorCode),
		slog.String("outcome", outcome),
		slog.String("source_generation_id", marker.SourceGenerationID),
		slog.Int("carried_fact_count", marker.CarriedFacts),
	}
	if outcome == OutcomeCarried && !marker.OldestObservedAt.IsZero() {
		attrs = append(attrs, slog.Time("oldest_carried_observed_at", marker.OldestObservedAt))
	}
	if hasAge {
		attrs = append(attrs,
			slog.Float64("carried_age_seconds", age.Seconds()),
			slog.Float64("max_age_seconds", c.maxAge.Seconds()))
	} else if outcome == OutcomeCarried || outcome == OutcomeExpired {
		attrs = append(attrs, slog.Bool("age_unknown", true), slog.Float64("max_age_seconds", c.maxAge.Seconds()))
	}
	if outcome == OutcomeExpired {
		attrs = append(attrs, slog.Int("expired_fact_count", rows))
	}
	c.logger.InfoContext(ctx, "aws carry-forward slice decided", attrs...)
}

// RecordSliceOutcome adds one slice to eshu_dp_aws_carry_forward_slices_total
// and its rows to eshu_dp_aws_carry_forward_facts_total: rows carried under
// OutcomeCarried, and rows an expired slice dropped under OutcomeExpired. Nil
// instruments are a no-op. The storage verifier calls it with
// OutcomeSourceChanged.
func RecordSliceOutcome(ctx context.Context, instruments *telemetry.Instruments, errorClass, outcome string, rows int) {
	if instruments == nil {
		return
	}
	if instruments.AWSCarryForwardSlices != nil {
		instruments.AWSCarryForwardSlices.Add(ctx, 1, metricAttrs(errorClass, outcome))
	}
	if instruments.AWSCarryForwardFacts != nil && rows > 0 &&
		(outcome == OutcomeCarried || outcome == OutcomeExpired) {
		instruments.AWSCarryForwardFacts.Add(ctx, int64(rows), metricAttrs(errorClass, outcome))
	}
}

// RecordSliceAge observes the age of a slice's oldest carryable row on
// eshu_dp_aws_carry_forward_age_seconds, once per slice that had source rows,
// under OutcomeCarried or OutcomeExpired. Nil instruments are a no-op.
func RecordSliceAge(ctx context.Context, instruments *telemetry.Instruments, errorClass, outcome string, age time.Duration) {
	if instruments == nil || instruments.AWSCarryForwardAge == nil {
		return
	}
	age = max(age, 0)
	instruments.AWSCarryForwardAge.Record(ctx, age.Seconds(), metricAttrs(errorClass, outcome))
}

// RecordDeniedFacts adds rows the live producer grants rejected to
// eshu_dp_aws_carry_forward_facts_total under OutcomeGrantDenied. Nil
// instruments or a zero count are a no-op.
func RecordDeniedFacts(ctx context.Context, instruments *telemetry.Instruments, errorClass string, deniedFacts int) {
	if instruments == nil || instruments.AWSCarryForwardFacts == nil || deniedFacts <= 0 {
		return
	}
	instruments.AWSCarryForwardFacts.Add(ctx, int64(deniedFacts), metricAttrs(errorClass, OutcomeGrantDenied))
}

func metricAttrs(errorClass, outcome string) metric.MeasurementOption {
	return metric.WithAttributes(telemetry.AttrFailureClass(errorClass), telemetry.AttrOutcome(outcome))
}
