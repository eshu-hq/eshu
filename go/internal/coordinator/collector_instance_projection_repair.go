// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"context"
	"errors"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/telemetry/contract"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// CollectorInstanceProjectionRepairer is the durable surface that repairs the
// typed extension_hosted and scan interval projection of collector_instances
// rows another writer left without one (#11715). Like [SlotProgressStore] it
// is separate from [Store], so a store without it keeps reconciling: the
// satellite collector-failure reader refuses rows that are not current.
type CollectorInstanceProjectionRepairer interface {
	RepairCollectorInstanceProjections(context.Context) (workflow.CollectorInstanceProjectionRepair, error)
}

// repairCollectorInstanceProjections runs one repair pass after a successful
// reconcile when the store supports it, inside one pass span. The store counts
// the pass on its instruments. A failure is logged and does not fail the
// tick: a reconcile error ends Run, and the satellite reader already fails
// closed on a row that is not current. A pass the coordinator's own shutdown
// interrupts is logged at Info, not as a failure. Only rows the reader
// refuses warn: enabled live rows (NotCurrent) and, since #11755, disabled or
// deactivated rows a hosted-sensitive acknowledgement names
// (AckedDisabledNotCurrent), even when no enabled row is left. Any other
// suppressed disabled or deactivated row is counted on the span and the row
// counter only.
func (s Service) repairCollectorInstanceProjections(ctx context.Context) {
	repairer, ok := s.Store.(CollectorInstanceProjectionRepairer)
	if !ok {
		return
	}
	ctx, span := otel.Tracer(telemetry.DefaultSignalName).Start(ctx, contract.SpanCollectorInstanceProjectionRepair)
	defer span.End()

	result, err := repairer.RepairCollectorInstanceProjections(ctx)
	outcome := telemetry.CollectorInstanceProjectionRepairSuccess
	switch {
	case collectorInstanceProjectionRepairCanceled(ctx, err):
		outcome = telemetry.CollectorInstanceProjectionRepairCanceled
	case err != nil:
		outcome = telemetry.CollectorInstanceProjectionRepairError
		span.RecordError(err)
		span.SetStatus(codes.Error, "collector instance projection repair failed")
	}
	span.SetAttributes(
		attribute.String("collector_instance_projection.outcome", outcome),
		attribute.Int("collector_instance_projection.repaired", result.Repaired),
		attribute.Int("collector_instance_projection.raced", result.Raced),
		attribute.Int("collector_instance_projection.suppressed", result.Suppressed),
		attribute.Int("collector_instance_projection.not_current", result.NotCurrent),
		attribute.Int("collector_instance_projection.acked_disabled_not_current", result.AckedDisabledNotCurrent),
	)
	if s.Logger == nil {
		return
	}
	switch outcome {
	case telemetry.CollectorInstanceProjectionRepairCanceled:
		s.Logger.Info("collector instance projection repair canceled by shutdown; the next run resumes the sweep",
			"repaired_rows", result.Repaired)
	case telemetry.CollectorInstanceProjectionRepairError:
		s.Logger.Warn("collector instance projection repair failed; rows not current stay refused by the satellite reader",
			"error", err)
	default:
		if result.HasRemainingNotCurrent() {
			switch {
			case result.NotCurrent > 0:
				s.Logger.Warn("collector instance projection rows still not current after repair",
					"repaired_rows", result.Repaired,
					"raced_rows", result.Raced,
					"suppressed_rows", result.Suppressed,
					"not_current_rows", result.NotCurrent,
					"acked_disabled_not_current_rows", result.AckedDisabledNotCurrent)
			default:
				s.Logger.Warn("acknowledged disabled collector instance projection rows still not current after repair; the satellite acknowledgements reader refuses them until the owner role backfills them: re-run bootstrap-data-plane as the owner of scanner_advisory_owned_instances",
					"repaired_rows", result.Repaired,
					"raced_rows", result.Raced,
					"suppressed_rows", result.Suppressed,
					"not_current_rows", result.NotCurrent,
					"acked_disabled_not_current_rows", result.AckedDisabledNotCurrent)
			}
		}
	}
}

// collectorInstanceProjectionRepairCanceled reports whether a repair pass
// error is the coordinator's own shutdown, with the predicate
// workItemRetentionCanceled uses: the pass context is done and the error wraps
// context.Canceled. A context.Canceled the pass context did not produce, or
// any other error while shutdown begins, still counts as a failure.
func collectorInstanceProjectionRepairCanceled(ctx context.Context, err error) bool {
	return err != nil && ctx.Err() != nil && errors.Is(err, context.Canceled)
}
