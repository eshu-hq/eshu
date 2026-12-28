// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphbackpressure

import (
	"context"
	"fmt"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/retract"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// cypherExecutorGate bounds a contractwrite.Executor (the workload and
// infrastructure-platform materializer write path) on a shared backpressure
// gate. The materializer writes via ExecuteCypher, a separate adapter from the
// canonical Executor path, so without this wrapper materializer writes bypass
// the ESHU_GRAPH_WRITE_MAX_IN_FLIGHT pool entirely and a slow backend still
// receives unbounded concurrent materializer writes (#3652 P2).
//
// The wrapper acquires a permit, then delegates to inner, so it is the outermost
// layer of the materializer write path and one permit covers the whole inner
// write.
type cypherExecutorGate struct {
	inner contractwrite.Executor
	gate  *cypher.BackpressureGate
}

// ExecuteCypher acquires one shared permit before delegating to the wrapped
// materializer executor, so materializer writes draw from the same in-flight
// pool as canonical and semantic graph writes.
func (e cypherExecutorGate) Execute(ctx context.Context, stmt contractwrite.Statement) error {
	release, err := e.gate.Acquire(ctx, "materialize_cypher")
	if err != nil {
		return err
	}
	defer release()
	return e.inner.Execute(ctx, stmt)
}

// ProbeGraphExists forwards the deployment-source target probe (#6184)
// through the gate so the guard sees the wrapped chain's capability. The
// probe draws one shared permit like any other materializer statement: it is
// one fast read per deployment-source batch, and counting it under the bound
// keeps the in-flight accounting honest.
func (e cypherExecutorGate) ProbeGraphExists(ctx context.Context, query string, params map[string]any) (bool, error) {
	prober, ok := e.inner.(reducer.GraphExistenceProber)
	if !ok {
		return false, fmt.Errorf("materializer executor %T does not support target probes", e.inner)
	}
	release, err := e.gate.Acquire(ctx, "materialize_cypher_probe")
	if err != nil {
		return false, err
	}
	defer release()
	return prober.ProbeGraphExists(ctx, query, params)
}

// ExecuteProbe forwards the contract probe through the gate so the guard
// sees the wrapped chain's capability. Like ProbeGraphExists it draws one
// shared permit: one fast read per batch, counted under the bound to keep
// the in-flight accounting honest.
func (e cypherExecutorGate) ExecuteProbe(ctx context.Context, stmt contractwrite.Statement) (bool, error) {
	prober, ok := e.inner.(contractwrite.ProbeExecutor)
	if !ok {
		return false, fmt.Errorf("materializer executor %T does not support target probes", e.inner)
	}
	release, err := e.gate.Acquire(ctx, "materialize_cypher_probe")
	if err != nil {
		return false, err
	}
	defer release()
	return prober.ExecuteProbe(ctx, stmt)
}

// ExecuteCypherCountingRelationshipDeletes forwards the #7285 stale
// repository-edge retract's delete-counting write through the gate, so the
// wrapped chain's counting capability survives the wrapper. It draws one
// shared permit like ExecuteCypher.
func (e cypherExecutorGate) ExecuteCypherCountingRelationshipDeletes(
	ctx context.Context,
	query string,
	params map[string]any,
) (int64, error) {
	release, err := e.gate.Acquire(ctx, "materialize_cypher")
	if err != nil {
		return 0, err
	}
	defer release()
	counter, ok := e.inner.(retract.CountingExecutor)
	if !ok {
		// The write still runs; the caller learns the count was not measured.
		if err := e.inner.Execute(ctx, contractwrite.Statement{Operation: contractwrite.OperationCanonicalRetract, Cypher: query, Parameters: params}); err != nil {
			return 0, err
		}
		return 0, retract.ErrUncounted
	}
	return counter.ExecuteCypherCountingRelationshipDeletes(ctx, query, params)
}

// ExecuteCypherGroup holds one shared permit for the complete atomic group.
func (e cypherExecutorGate) ExecuteGroup(
	ctx context.Context,
	statements []contractwrite.Statement,
) error {
	grouped, ok := e.inner.(contractwrite.GroupExecutor)
	if !ok {
		return fmt.Errorf("materializer executor %T does not support atomic groups", e.inner)
	}
	release, err := e.gate.Acquire(ctx, "materialize_cypher_group")
	if err != nil {
		return err
	}
	defer release()
	return grouped.ExecuteGroup(ctx, statements)
}

// WrapCypherExecutorWithGate bounds the materializer CypherExecutor path on the
// shared gate so workload and infrastructure-platform materializer writes draw
// from the same permit pool as every other reducer graph write (#3652 P2). A nil
// gate returns inner unchanged (passthrough) so a disabled bound adds no wrapper.
func WrapCypherExecutorWithGate(inner contractwrite.Executor, gate *cypher.BackpressureGate) contractwrite.Executor {
	if gate == nil {
		return inner
	}
	return cypherExecutorGate{inner: inner, gate: gate}
}
