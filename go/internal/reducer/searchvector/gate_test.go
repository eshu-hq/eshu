// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package searchvector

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

func gateTestRunner(gate *fakeMaintGate) (*SearchVectorBuildRunner, *fakeSearchVectorPendingLister, *fakeSearchVectorBuilder) {
	pending := &fakeSearchVectorPendingLister{scopes: []SearchVectorBuildPendingScope{
		{ScopeID: "scope-a", GenerationID: "gen-a", RepoID: "repo-a"},
	}}
	builder := &fakeSearchVectorBuilder{results: []SearchVectorBuildResult{{DocumentCount: 1, VectorCount: 1}}}
	r := &SearchVectorBuildRunner{
		Pending: pending,
		Builder: builder,
		Config: SearchVectorBuildRunnerConfig{
			ProviderProfileID: "local", SourceClass: "search_documents",
			EmbeddingModelID: "local-hash-v1", VectorIndexVersion: "vector-v1",
		},
	}
	if gate != nil {
		r.Gate = gate
	}
	return r, pending, builder
}

// TestSearchVectorRunGatedOnce proves a paused pass never lists pending
// scopes, an admitted pass runs and releases, and a probe error is a
// clean skip (#12922).
func TestSearchVectorRunGatedOnce(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		gate *fakeMaintGate
	}{
		{name: "paused", gate: &fakeMaintGate{reason: "index_build"}},
		{name: "probe error", gate: &fakeMaintGate{err: errors.New("probe boom")}},
	} {
		r, pending, builder := gateTestRunner(tc.gate)
		_, err := r.runGatedOnce(context.Background())
		require.NoError(t, err, tc.name)
		require.Empty(t, pending.requests, tc.name)
		require.Zero(t, builder.callCount(), tc.name)
		require.Zero(t, tc.gate.released.Load(), tc.name)
		require.Equal(t, []string{"search_vector_build"}, tc.gate.loops, tc.name)
	}
	gate := &fakeMaintGate{}
	r, pending, builder := gateTestRunner(gate)
	result, err := r.runGatedOnce(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, result.PendingScopes)
	require.NotEmpty(t, pending.requests)
	require.Equal(t, 1, builder.callCount())
	require.Equal(t, int32(1), gate.released.Load())
	r, _, _ = gateTestRunner(nil)
	_, err = r.runGatedOnce(context.Background())
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.Gate = &fakeMaintGate{err: errors.New("probe boom")}
	_, err = r.runGatedOnce(ctx)
	require.ErrorIs(t, err, context.Canceled)
}
