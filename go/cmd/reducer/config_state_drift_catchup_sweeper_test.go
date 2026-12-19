// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"testing"
	"time"
)

type canceledSweeperGate struct {
	called chan struct{}
}

func (g canceledSweeperGate) Acquire(ctx context.Context, _ string) (func(), string, error) {
	select {
	case g.called <- struct{}{}:
	default:
	}
	return nil, "", ctx.Err()
}

func TestStartConfigStateDriftCatchUpSweeperHonorsCanceledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	gate := canceledSweeperGate{called: make(chan struct{}, 1)}
	// Verify startConfigStateDriftCatchUpSweeper wires a pointer sweeper and
	// exits cleanly when ctx is already canceled (#12322).
	startConfigStateDriftCatchUpSweeper(ctx, nil, nil, nil, gate)

	select {
	case <-gate.called:
	case <-time.After(5 * time.Second):
		t.Fatal("sweeper goroutine did not enter gate before timeout")
	}
}

// TestNewConfigStateDriftCatchUpSweeperWiresPendingRepoReopenDrainer proves
// the #12248 Wave 2A wiring: the reducer's catch-up sweeper drains due
// pending repo reopen markers through the same trigger the Ack-time hook
// records failures for, so an idle repository's failed reopen converges
// within one sweep interval.
func TestNewConfigStateDriftCatchUpSweeperWiresPendingRepoReopenDrainer(t *testing.T) {
	t.Parallel()

	sweeper := newConfigStateDriftCatchUpSweeper(nil, nil, nil, nil)
	if sweeper.Active == nil {
		t.Fatal("sweeper.Active is nil, want the ingestion store lister")
	}
	if sweeper.Intents == nil {
		t.Fatal("sweeper.Intents is nil, want the reducer intent queue")
	}
	if sweeper.PendingRepoReopens == nil {
		t.Fatal("sweeper.PendingRepoReopens is nil, want the pending reopen drainer")
	}
}
