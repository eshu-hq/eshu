// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"

	"go.opentelemetry.io/otel/metric"

	projectorcontract "github.com/eshu-hq/eshu/go/internal/contract/projector"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Closed fence phases aliasing the Layer 0 contract.
const (
	DeltaBaselinePhasePreflight = projectorcontract.DeltaBaselinePhasePreflight
	DeltaBaselinePhaseAck       = projectorcontract.DeltaBaselinePhaseAck
)

// Failure classes written on a refused projector work row, aliasing Layer 0.
const (
	DeltaBaselineMismatchClass                = projectorcontract.DeltaBaselineMismatchClass
	DeltaBaselineMismatchAfterProjectionClass = projectorcontract.DeltaBaselineMismatchAfterProjectionClass
	DeltaBaselineBaseMissingClass             = projectorcontract.DeltaBaselineBaseMissingClass
)

// DeltaBaseMissingError aliases the Layer 0 missing-base error.
type DeltaBaseMissingError = projectorcontract.DeltaBaseMissingError

// DeltaUnionOutcome aliases the Layer 0 delta-base union read outcome.
type DeltaUnionOutcome = projectorcontract.DeltaUnionOutcome

// Delta-base union read outcomes aliasing the Layer 0 contract.
const (
	DeltaUnionBaseFound          = projectorcontract.DeltaUnionBaseFound
	DeltaUnionBaseMissingRefused = projectorcontract.DeltaUnionBaseMissingRefused
	DeltaUnionResolveFailed      = projectorcontract.DeltaUnionResolveFailed
	DeltaUnionScopeMismatch      = projectorcontract.DeltaUnionScopeMismatch
	DeltaUnionFastPath           = projectorcontract.DeltaUnionFastPath
	DeltaUnionCrossFileFallback  = projectorcontract.DeltaUnionCrossFileFallback
	DeltaUnionRebuild            = projectorcontract.DeltaUnionRebuild
)

// DeltaBaselineOutcome aliases the Layer 0 delta-baseline fence outcome.
type DeltaBaselineOutcome = projectorcontract.DeltaBaselineOutcome

// Fence outcomes aliasing the Layer 0 contract.
const (
	DeltaBaselineFull                 = projectorcontract.DeltaBaselineFull
	DeltaBaselineUnfenced             = projectorcontract.DeltaBaselineUnfenced
	DeltaBaselineAlreadyActive        = projectorcontract.DeltaBaselineAlreadyActive
	DeltaBaselineMatched              = projectorcontract.DeltaBaselineMatched
	DeltaBaselineRefusedActiveDiffers = projectorcontract.DeltaBaselineRefusedActiveDiffers
	DeltaBaselineRefusedNoActive      = projectorcontract.DeltaBaselineRefusedNoActive
	DeltaBaselineRefusedBaseMissing   = projectorcontract.DeltaBaselineRefusedBaseMissing
	DeltaBaselineTargetMissing        = projectorcontract.DeltaBaselineTargetMissing
	DeltaBaselineTargetSuperseded     = projectorcontract.DeltaBaselineTargetSuperseded
)

// DeltaBaselineState aliases the Layer 0 delta-baseline fence state.
type DeltaBaselineState = projectorcontract.DeltaBaselineState

// DecideDeltaBaseline aliases the Layer 0 delta-baseline decision function.
var DecideDeltaBaseline = projectorcontract.DecideDeltaBaseline

// DeltaBaselineRefusal aliases the Layer 0 delta-baseline refusal payload.
type DeltaBaselineRefusal = projectorcontract.DeltaBaselineRefusal

// DeltaBaselineFence aliases the Layer 0 delta-baseline fence port.
type DeltaBaselineFence = projectorcontract.DeltaBaselineFence

// RecordDeltaBaselineFence counts one fence decision on
// eshu_dp_projector_delta_baseline_fence_total.
func RecordDeltaBaselineFence(
	ctx context.Context,
	instruments *telemetry.Instruments,
	phase string,
	outcome DeltaBaselineOutcome,
) {
	if instruments == nil || instruments.ProjectorDeltaBaselineFence == nil || !outcome.Counted() {
		return
	}
	instruments.ProjectorDeltaBaselineFence.Add(context.WithoutCancel(ctx), 1, metric.WithAttributes(
		telemetry.AttrPhase(phase),
		telemetry.AttrOutcome(string(outcome)),
	))
}
