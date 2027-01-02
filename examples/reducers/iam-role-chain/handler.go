// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rolechain

import (
	"context"
	"errors"
	"fmt"

	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu-sdk/reducer/stream"
)

// ChainsMetric counts proposed role-chain edges per claim, labeled by op
// (upsert or retract). The host replays it from the terminal frame.
const ChainsMetric = "eshu_dp_iam_role_chain_chains_total"

// FailClosedMetric counts claims the plugin refused, labeled by reason
// (hop_bound_exceeded or intent_quota_exceeded).
const FailClosedMetric = "eshu_dp_iam_role_chain_fail_closed_total"

// Handle is the stream.Handler the binary runs: it reduces the request, emits
// every intent through the quota- and contract-bound emitter, and closes with
// a complete terminal frame whose telemetry reports the emitted counts.
func Handle(ctx context.Context, req reducer.Request, em *stream.Emitter) (stream.Terminal, error) {
	intents, err := Reduce(ctx, req)
	if reason, refused := failClosedReason(err); refused {
		return failClosed(req, em, reason)
	}
	if err != nil {
		return stream.Terminal{}, fmt.Errorf("reduce: %w", err)
	}
	counts := map[reducer.Op]float64{reducer.OpUpsert: 0, reducer.OpRetract: 0}
	for _, in := range intents {
		counts[in.Meta().Op]++
		if err := em.EmitEdge(in.(reducer.EdgeIntent)); err != nil {
			return stream.Terminal{}, fmt.Errorf("emit: %w", err)
		}
	}
	return stream.Terminal{
		ProtocolVersion: reducer.ProtocolVersionV1Alpha1,
		State:           reducer.StateComplete,
		Claim:           req.Claim,
		Generation:      reducer.Generation{ID: req.Claim.GenerationID},
		IntentCount:     em.IntentCount(),
		StatusCount:     em.StatusCount(),
		Telemetry: &reducer.Telemetry{Counters: []reducer.CounterDelta{
			{Name: ChainsMetric, Labels: map[string]string{"op": string(reducer.OpUpsert)}, Value: counts[reducer.OpUpsert]},
			{Name: ChainsMetric, Labels: map[string]string{"op": string(reducer.OpRetract)}, Value: counts[reducer.OpRetract]},
		}},
	}, nil
}

func failClosedReason(err error) (string, bool) {
	switch {
	case errors.Is(err, ErrHopBoundExceeded):
		return "hop_bound_exceeded", true
	case errors.Is(err, ErrIntentQuotaExceeded):
		return "intent_quota_exceeded", true
	default:
		return "", false
	}
}

// failClosed ends the claim terminal with zero intents: a partial closure
// would assert a wrong graph, and retrying the same facts cannot help.
func failClosed(req reducer.Request, em *stream.Emitter, reason string) (stream.Terminal, error) {
	if err := em.EmitStatus(reducer.Status{Class: reducer.StatusFailure, FailureClass: reason}); err != nil {
		return stream.Terminal{}, fmt.Errorf("emit status: %w", err)
	}
	return stream.Terminal{
		ProtocolVersion: reducer.ProtocolVersionV1Alpha1,
		State:           reducer.StateTerminal,
		Claim:           req.Claim,
		Generation:      reducer.Generation{ID: req.Claim.GenerationID},
		IntentCount:     em.IntentCount(),
		StatusCount:     em.StatusCount(),
		Telemetry: &reducer.Telemetry{Counters: []reducer.CounterDelta{
			{Name: FailClosedMetric, Labels: map[string]string{"reason": reason}, Value: 1},
		}},
	}, nil
}

// Serve runs one claim over the reducer-sdk/v1alpha1 stdio protocol with the
// SDK default byte budgets.
func Serve(ctx context.Context, stdin interface{ Read([]byte) (int, error) }, stdout interface{ Write([]byte) (int, error) }) error {
	return stream.Run(ctx, stdin, stdout, Handle, stream.RunOptions{
		MaxRequestBytes: stream.DefaultMaxRequestBytes,
		MaxFrameBytes:   stream.DefaultMaxFrameBytes,
	})
}
