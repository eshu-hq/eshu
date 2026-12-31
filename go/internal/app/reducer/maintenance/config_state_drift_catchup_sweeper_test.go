// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"context"
	"testing"
	"time"

	clouddrift "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/drift"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	pgtfstate "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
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
	// Verify StartConfigStateDriftCatchUpSweeper wires a pointer sweeper and
	// exits cleanly when ctx is already canceled (#12322).
	StartConfigStateDriftCatchUpSweeper(ctx, nil, nil, nil, gate)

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
	// The intent writer is the queue leaf's reducer queue under the
	// sweeper's own lease owner (Wave 1A-L3, #13538).
	intents, ok := sweeper.Intents.(reducerqueue.ReducerQueue)
	if !ok {
		t.Fatalf("sweeper.Intents = %T, want reducerqueue.ReducerQueue", sweeper.Intents)
	}
	if intents.LeaseOwner != "reducer-config-state-drift-catchup-sweeper" {
		t.Fatalf("intents.LeaseOwner = %q, want the catch-up sweeper owner", intents.LeaseOwner)
	}
	if intents.LeaseDuration != time.Minute {
		t.Fatalf("intents.LeaseDuration = %v, want time.Minute", intents.LeaseDuration)
	}
	if sweeper.PendingRepoReopens == nil {
		t.Fatal("sweeper.PendingRepoReopens is nil, want the pending reopen drainer")
	}
}

// TestNewConfigStateDriftCatchUpSweeperTriggerCarriesReducerCaller proves
// the reducer catch-up sweeper's #10102 wiring: the pending-reopen
// drainer's runtime trigger carries caller=reducer. Deleting the Caller
// assignment in newConfigStateDriftCatchUpSweeper fails this test; the
// emission itself (trigger Caller to overlay sample) is proven in
// internal/storage/postgres
// (TestConfigStateDriftRuntimeTriggerCarriesCallerToOverlayRead).
func TestNewConfigStateDriftCatchUpSweeperTriggerCarriesReducerCaller(t *testing.T) {
	t.Parallel()

	sweeper := newConfigStateDriftCatchUpSweeper(nil, nil, nil, nil)
	if sweeper.PendingRepoReopens == nil {
		t.Fatal("sweeper.PendingRepoReopens is nil, want the pending reopen drainer")
	}
	drainer, ok := sweeper.PendingRepoReopens.(pgingestion.RepoReopenPendingDrainer)
	if !ok {
		t.Fatalf("PendingRepoReopens = %T, want pgingestion.RepoReopenPendingDrainer", sweeper.PendingRepoReopens)
	}
	trigger, ok := drainer.Trigger.(clouddrift.ConfigStateDriftRuntimeTrigger)
	if !ok {
		t.Fatalf("drainer Trigger = %T, want clouddrift.ConfigStateDriftRuntimeTrigger", drainer.Trigger)
	}
	if got := trigger.Caller; got != pgtfstate.TerraformBackendCallerReducer {
		t.Fatalf("drainer trigger Caller = %q, want %q", got, pgtfstate.TerraformBackendCallerReducer)
	}
}

// TestNewActivationObligationIngestionStoreCarriesReducerCaller proves the
// reducer activation-obligation maintainer's #10102 wiring: the ingestion
// store activationObligationRunnerFor maintains through carries
// caller=reducer. Deleting the Caller assignment in
// newActivationObligationIngestionStore fails this test; the emission
// itself (field to histogram sample) is proven in internal/storage/postgres
// (ingestion_backfill_caller_test.go).
func TestNewActivationObligationIngestionStoreCarriesReducerCaller(t *testing.T) {
	t.Parallel()

	store := newActivationObligationIngestionStore(activationWiringTxDB{activationWiringDB{t}}, nil)
	if store.TerraformBackendCaller != pgtfstate.TerraformBackendCallerReducer {
		t.Fatalf("TerraformBackendCaller = %q, want %q", store.TerraformBackendCaller, pgtfstate.TerraformBackendCallerReducer)
	}
}
