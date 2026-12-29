// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// DefaultMaxConsecutiveQuarantines is how many generations in a row Service
// may quarantine before it stops. One bad repository must not stall a large
// fleet, but a run of back-to-back quarantines points at a systemic fault (a
// broken satellite build, protocol drift) that quarantining would only hide.
// Ten tolerates a burst of unrelated bad repositories, and any successful
// commit resets the count, so healthy traffic in between never trips it.
const DefaultMaxConsecutiveQuarantines = 10

// ErrQuarantineCircuitOpen marks the fatal stop Service.Run returns once more
// than the allowed number of consecutive generations were quarantined.
var ErrQuarantineCircuitOpen = errors.New("collector quarantine circuit breaker tripped")

func (s Service) maxConsecutiveQuarantines() int {
	if s.MaxConsecutiveQuarantines > 0 {
		return s.MaxConsecutiveQuarantines
	}
	return DefaultMaxConsecutiveQuarantines
}

// recordQuarantine counts and logs one quarantined generation so an operator
// can tell a skipped repository from a stalled collector.
func (s Service) recordQuarantine(
	ctx context.Context,
	collected CollectedGeneration,
	cause error,
	consecutive int,
) {
	class := QuarantineFailureClass(cause)
	if s.Instruments != nil && s.Instruments.CollectorGenerationQuarantined != nil {
		s.Instruments.CollectorGenerationQuarantined.Add(ctx, 1, metric.WithAttributes(
			telemetry.AttrCollectorKind(string(collected.Scope.CollectorKind)),
			attribute.String(telemetry.MetricDimensionFailureClass, class),
		))
	}
	if s.Logger == nil {
		return
	}
	scopeAttrs := telemetry.ScopeAttrs(
		collected.Scope.ScopeID,
		collected.Generation.GenerationID,
		collected.Scope.SourceSystem,
	)
	logAttrs := make([]any, 0, len(scopeAttrs)+7)
	for _, a := range scopeAttrs {
		logAttrs = append(logAttrs, a)
	}
	logAttrs = append(logAttrs,
		telemetry.PhaseAttr(telemetry.PhaseEmission),
		telemetry.FailureClassAttr("collector_generation_quarantined"),
		slog.Int("consecutive_quarantines", consecutive),
		slog.Int("max_consecutive_quarantines", s.maxConsecutiveQuarantines()),
		slog.String("quarantine_failure_class", class),
		log.Err(cause),
	)
	s.Logger.WarnContext(ctx, "collector generation quarantined; dead-lettered, continuing", logAttrs...)
}

// quarantineTrip wraps the cause with ErrQuarantineCircuitOpen and logs the
// stop at error level.
func (s Service) quarantineTrip(ctx context.Context, cause error, consecutive int) error {
	err := fmt.Errorf("%w after %d consecutive quarantined generations (cap %d): %w",
		ErrQuarantineCircuitOpen, consecutive, s.maxConsecutiveQuarantines(), cause)
	if s.Logger != nil {
		s.Logger.ErrorContext(ctx, "collector quarantine circuit breaker tripped",
			telemetry.FailureClassAttr("collector_quarantine_circuit_open"),
			slog.Int("consecutive_quarantines", consecutive),
			slog.Int("max_consecutive_quarantines", s.maxConsecutiveQuarantines()),
			log.Err(cause),
		)
	}
	return err
}
