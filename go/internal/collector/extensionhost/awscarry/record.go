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

// recordDecision emits the counters, the age observations, and the structured
// log for one decided slice or posture cut. It counts once on
// eshu_dp_aws_carry_forward_slices_total, under the outcome rowTally.outcome
// names. Carried and expired rows count apart on facts_total, and the age of
// each group's oldest row is observed when it is known. A cut's record also
// names its effect and its expired and re-emitted row counts; a slice's names
// the expired count when rows expired.
func (c *Carrier) recordDecision(
	ctx context.Context, item workflow.WorkItem, slice Slice, marker Marker, tally rowTally, now time.Time,
) {
	RecordDeniedFacts(ctx, c.instruments, slice.ErrorClass, tally.denied)
	outcome, rows, oldest := tally.outcome(marker.SourceGenerationID)
	RecordSliceOutcome(ctx, c.instruments, slice.ErrorClass, outcome, rows)
	if outcome == OutcomeCarried {
		recordFacts(ctx, c.instruments, slice.ErrorClass, OutcomeExpired, tally.expired)
	}
	if age, known := sliceAge(now, tally.oldestCarried); known {
		RecordSliceAge(ctx, c.instruments, slice.ErrorClass, OutcomeCarried, age)
	}
	if age, known := sliceAge(now, tally.oldestExpired); known {
		RecordSliceAge(ctx, c.instruments, slice.ErrorClass, OutcomeExpired, age)
	}
	if c.logger == nil {
		return
	}
	attrs := sliceAttrs(item, slice, marker, outcome)
	if slice.SoleLoader {
		attrs = append(attrs, slog.Bool("sole_loader", true))
	}
	switch {
	case marker.Effect != "":
		attrs = append(attrs, slog.String("effect", marker.Effect),
			slog.Int("expired_fact_count", tally.expired), slog.Int("reemitted_fact_count", tally.reemitted))
	case tally.expired > 0:
		attrs = append(attrs, slog.Int("expired_fact_count", tally.expired))
	}
	if outcome == OutcomeCarried {
		attrs = append(attrs, slog.Time("oldest_carried_observed_at", marker.OldestObservedAt))
	}
	if age, known := sliceAge(now, oldest); known {
		attrs = append(attrs,
			slog.Float64("carried_age_seconds", age.Seconds()),
			slog.Float64("max_age_seconds", c.maxAge.Seconds()))
	} else if outcome == OutcomeCarried || outcome == OutcomeExpired {
		attrs = append(attrs, slog.Bool("age_unknown", true), slog.Float64("max_age_seconds", c.maxAge.Seconds()))
	}
	c.logger.InfoContext(ctx, "aws carry-forward slice decided", attrs...)
}

// sliceAttrs are the fields every slice decision record carries.
func sliceAttrs(item workflow.WorkItem, slice Slice, marker Marker, outcome string) []any {
	return []any{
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

// RecordSliceAge observes the age of the oldest row a slice or posture cut
// carried (OutcomeCarried) or expired (OutcomeExpired) on
// eshu_dp_aws_carry_forward_age_seconds. An expired slice's age is that of the
// row that expired it. A decision that did both is observed once under each.
// Nil instruments are a no-op.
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
	recordFacts(ctx, instruments, errorClass, OutcomeGrantDenied, deniedFacts)
}

// recordFacts adds rows to eshu_dp_aws_carry_forward_facts_total under outcome
// without counting a slice. Nil instruments or a zero count are a no-op.
func recordFacts(ctx context.Context, instruments *telemetry.Instruments, errorClass, outcome string, rows int) {
	if instruments == nil || instruments.AWSCarryForwardFacts == nil || rows <= 0 {
		return
	}
	instruments.AWSCarryForwardFacts.Add(ctx, int64(rows), metricAttrs(errorClass, outcome))
}

func metricAttrs(errorClass, outcome string) metric.MeasurementOption {
	return metric.WithAttributes(telemetry.AttrFailureClass(errorClass), telemetry.AttrOutcome(outcome))
}
