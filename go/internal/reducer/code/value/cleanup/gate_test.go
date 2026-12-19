// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cleanup

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

// fakeMaintGate scripts one maintgate verdict and records release calls.
type fakeMaintGate struct {
	reason   string
	err      error
	loops    []string
	released atomic.Int32
}

func (f *fakeMaintGate) Acquire(_ context.Context, loop string) (func(), string, error) {
	f.loops = append(f.loops, loop)
	if f.err != nil {
		return nil, "probe_error", f.err
	}
	if f.reason != "" {
		return nil, f.reason, nil
	}
	return func() { f.released.Add(1) }, "", nil
}

// TestCodeValueFlowRunGatedOnce proves a paused pass scans nothing and
// claims no lease, an admitted pass runs and releases, and a probe error
// is a clean skip (#12922).
func TestCodeValueFlowRunGatedOnce(t *testing.T) {
	t.Parallel()
	newRunner := func(gate *fakeMaintGate) (*Runner, *fakeCodeValueFlowCurrentGenerationReader, *fakeCodeValueFlowLeaseManager) {
		reader := &fakeCodeValueFlowCurrentGenerationReader{
			rows: []CurrentGeneration{{ScopeID: "s", GenerationID: "g"}},
		}
		lease := &fakeCodeValueFlowLeaseManager{claimResults: []bool{true}}
		r := &Runner{
			CurrentGenerations: reader,
			TaintEvidence:      &recordingCodeValueFlowTaintSweeper{},
			InterprocEvidence:  &recordingCodeValueFlowInterprocSweeper{},
			LeaseManager:       lease,
			Config:             RunnerConfig{LeaseOwner: "o"},
		}
		if gate != nil {
			r.Gate = gate
		}
		return r, reader, lease
	}
	for _, tc := range []struct {
		name string
		gate *fakeMaintGate
	}{
		{name: "paused", gate: &fakeMaintGate{reason: "replay_lag"}},
		{name: "probe error", gate: &fakeMaintGate{err: errors.New("probe boom")}},
	} {
		r, reader, lease := newRunner(tc.gate)
		result, paused, err := r.runGatedOnce(context.Background())
		if err != nil || !paused || result.ScopesScanned != 0 || len(reader.afterScopeIDs) != 0 || lease.releaseCalls != 0 || tc.gate.released.Load() != 0 {
			t.Fatalf("%s: err=%v paused=%v result=%+v reads=%d leaseReleases=%d released=%d", tc.name, err, paused, result, len(reader.afterScopeIDs), lease.releaseCalls, tc.gate.released.Load())
		}
		if len(tc.gate.loops) != 1 || tc.gate.loops[0] != "code_value_flow_stale_cleanup" {
			t.Fatalf("%s: loops=%v", tc.name, tc.gate.loops)
		}
	}
	gate := &fakeMaintGate{}
	r, reader, _ := newRunner(gate)
	result, paused, err := r.runGatedOnce(context.Background())
	if err != nil || paused || result.ScopesScanned != 1 || len(reader.afterScopeIDs) != 1 || gate.released.Load() != 1 {
		t.Fatalf("admitted: err=%v paused=%v result=%+v released=%d", err, paused, result, gate.released.Load())
	}
	r, _, _ = newRunner(nil)
	if _, paused, err := r.runGatedOnce(context.Background()); err != nil || paused {
		t.Fatalf("nil gate: err=%v paused=%v", err, paused)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.Gate = &fakeMaintGate{err: errors.New("probe boom")}
	if _, _, err := r.runGatedOnce(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: err=%v", err)
	}
}
