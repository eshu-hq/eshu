// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

import (
	"context"
	"fmt"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// WriteFanOutState records the pass's fan-out state on its own item when
// there is something to record, timing the write as the state_update site and
// counting a failure as a state_error outcome.
func (h FanoutRunner) WriteFanOutState(
	ctx context.Context,
	intent reducercontract.Intent,
	state FanOutState,
	cause string,
	span trace.Span,
	times *FanOutSiteTimes,
) error {
	if !state.ReplaceRemaining && !state.ConsumeOrigin && !state.ClearOwed {
		return nil
	}
	done := times.begin(telemetry.SupplyChainImpactFanOutSiteStateUpdate)
	err := h.FanOut.UpdateFanOutState(ctx, intent, state)
	done()
	if err != nil {
		h.CountFanOut(ctx, cause, fanOutOutcomeStateError, 1)
		span.RecordError(err)
		return finding.FanOutError{Err: fmt.Errorf("record supply chain impact fan-out state: %w", err)}
	}
	return nil
}

// ClearEmptyFanOutState clears fan-out state and replay flags when a pass finishes with no holders to reopen.
func (h FanoutRunner) ClearEmptyFanOutState(
	ctx context.Context,
	intent reducercontract.Intent,
	state FanOutState,
	write writer.SupplyChainImpactWriteResult,
	stampCVEs []string,
	cause string,
	stamped, owed bool,
) (FanOutResult, error) {
	result := FanOutResult{Cause: cause}
	if !stamped && !owed && len(write.ChangedCVEIDs) == 0 && len(write.TouchedGroupIDs) == 0 {
		return result, nil
	}
	state.ClearOwed = owed || len(write.ChangedCVEIDs) > 0 || len(write.TouchedGroupIDs) > 0
	decision := DecideReplayClear(write, stampCVEs, state.ExpectedOrigin)
	state.ExpectedOriginIgnoresToken = decision.IgnoreToken
	trace.SpanFromContext(ctx).SetAttributes(attribute.String("stamp_compare", StampCompareMode(decision.IgnoreToken)))
	clear, err := h.ClearReplayFlag(ctx, intent, decision, state.ExpectedOrigin)
	if err != nil {
		return FanOutResult{Cause: cause}, err
	}
	result.ReplayCleared = clear
	if err := h.FanOut.UpdateFanOutState(ctx, intent, state); err != nil {
		return result, finding.FanOutError{Err: fmt.Errorf("clear supply chain impact fan-out state: %w", err)}
	}
	return result, nil
}
