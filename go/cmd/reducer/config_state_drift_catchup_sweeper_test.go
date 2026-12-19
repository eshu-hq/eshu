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
