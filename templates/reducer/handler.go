// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package plugin

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu-sdk/reducer/stream"
)

// NodesMetric counts proposed nodes per claim, labeled by op (upsert or
// retract). The host replays it from the terminal frame under its own
// prefix rules, so keep names under manifest telemetry.metricsPrefix.
const NodesMetric = "eshu_dp_template_reducer_nodes_total"

// FailClosedMetric counts claims the plugin refused, labeled by reason.
const FailClosedMetric = "eshu_dp_template_reducer_fail_closed_total"

// Handle is the stream.Handler the binary runs: reduce, emit every intent
// through the quota-bound emitter, and close with a terminal frame whose
// telemetry reports what was emitted.
func Handle(ctx context.Context, req reducer.Request, em *stream.Emitter) (stream.Terminal, error) {
	intents, err := Reduce(ctx, req)
	if errors.Is(err, ErrIntentQuotaExceeded) {
		return failClosed(req, em, "intent_quota_exceeded")
	}
	if err != nil {
		return stream.Terminal{}, fmt.Errorf("reduce: %w", err)
	}
	counts := map[reducer.Op]float64{reducer.OpUpsert: 0, reducer.OpRetract: 0}
	for _, in := range intents {
		counts[in.Meta().Op]++
		if err := em.Emit(in); err != nil {
			return stream.Terminal{}, fmt.Errorf("emit: %w", err)
		}
	}
	return terminal(req, em, reducer.StateComplete, []reducer.CounterDelta{
		{Name: NodesMetric, Labels: map[string]string{"op": string(reducer.OpUpsert)}, Value: counts[reducer.OpUpsert]},
		{Name: NodesMetric, Labels: map[string]string{"op": string(reducer.OpRetract)}, Value: counts[reducer.OpRetract]},
	}), nil
}

// failClosed ends the claim with a failure status and zero intents: a partial
// answer would assert a wrong graph, and a retry of the same facts cannot help.
func failClosed(req reducer.Request, em *stream.Emitter, reason string) (stream.Terminal, error) {
	if err := em.EmitStatus(reducer.Status{Class: reducer.StatusFailure, FailureClass: reason}); err != nil {
		return stream.Terminal{}, fmt.Errorf("emit status: %w", err)
	}
	return terminal(req, em, reducer.StateTerminal, []reducer.CounterDelta{
		{Name: FailClosedMetric, Labels: map[string]string{"reason": reason}, Value: 1},
	}), nil
}

func terminal(req reducer.Request, em *stream.Emitter, state reducer.State, counters []reducer.CounterDelta) stream.Terminal {
	return stream.Terminal{
		ProtocolVersion: reducer.ProtocolVersionV1Alpha1,
		State:           state,
		Claim:           req.Claim,
		Generation:      reducer.Generation{ID: req.Claim.GenerationID},
		IntentCount:     em.IntentCount(),
		StatusCount:     em.StatusCount(),
		Telemetry:       &reducer.Telemetry{Counters: counters},
	}
}

// Serve runs one claim over the reducer-sdk/v1alpha1 stdio protocol with the
// SDK default byte budgets.
func Serve(ctx context.Context, stdin io.Reader, stdout io.Writer) error {
	return stream.Run(ctx, stdin, stdout, Handle, stream.RunOptions{
		MaxRequestBytes: stream.DefaultMaxRequestBytes,
		MaxFrameBytes:   stream.DefaultMaxFrameBytes,
	})
}
