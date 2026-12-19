// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package artifacts

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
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

// TestConfigArtifactRunGatedOnce proves a paused pass never lists dirty
// repos, an admitted pass runs and releases, and a probe error is a clean
// skip (#12922).
func TestConfigArtifactRunGatedOnce(t *testing.T) {
	t.Parallel()
	newRunner := func(gate *fakeMaintGate) (*Runner, *fakeLister) {
		lister := &fakeLister{}
		return &Runner{
			Lister: lister, Claimer: &fakeClaimer{}, Deriver: &fakeDeriver{},
			Marker: &fakeMarker{complete: true}, Gate: gate,
		}, lister
	}
	for _, tc := range []struct {
		name string
		gate *fakeMaintGate
	}{
		{name: "paused", gate: &fakeMaintGate{reason: "concurrency_limit"}},
		{name: "probe error", gate: &fakeMaintGate{err: errors.New("probe boom")}},
	} {
		r, lister := newRunner(tc.gate)
		_, err := r.runGatedOnce(context.Background())
		require.NoError(t, err, tc.name)
		require.Empty(t, lister.calls, tc.name)
		require.Zero(t, tc.gate.released.Load(), tc.name)
		require.Equal(t, []string{"config_artifact_walker"}, tc.gate.loops, tc.name)
	}
	gate := &fakeMaintGate{}
	r, lister := newRunner(gate)
	_, err := r.runGatedOnce(context.Background())
	require.NoError(t, err)
	require.NotEmpty(t, lister.calls)
	require.Equal(t, int32(1), gate.released.Load())
	// Nil gate stays ungated.
	r, lister = newRunner(nil)
	// newRunner typed the gate; rebuild without it for a true nil check.
	r.Gate = nil
	_, err = r.runGatedOnce(context.Background())
	require.NoError(t, err)
	require.NotEmpty(t, lister.calls)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.Gate = &fakeMaintGate{err: errors.New("probe boom")}
	_, err = r.runGatedOnce(ctx)
	require.ErrorIs(t, err, context.Canceled)
}
