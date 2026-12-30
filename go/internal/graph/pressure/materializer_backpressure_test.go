// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pressure

import (
	"context"
	"errors"
	"testing"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"

	"github.com/eshu-hq/eshu/go/internal/reducer/workload"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/retract"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

type probingMaterializerExecutor struct {
	plainMaterializerExecutor
	probed bool
	exists bool
}

func (p *probingMaterializerExecutor) ProbeGraphExists(_ context.Context, _ string, _ map[string]any) (bool, error) {
	p.probed = true
	return p.exists, nil
}

// TestCypherExecutorGateForwardsGraphExistenceProber pins that the gated
// executor preserves the workload.GraphExistenceProber seam when the inner
// executor implements it and returns an error when it does not.
func TestCypherExecutorGateForwardsGraphExistenceProber(t *testing.T) {
	t.Parallel()

	gate := cypher.NewBackpressureGate(2, nil)
	inner := &probingMaterializerExecutor{exists: true}
	prober, ok := WrapCypherExecutorWithGate(inner, gate).(workload.GraphExistenceProber)
	if !ok {
		t.Fatal("gated executor lost the workload.GraphExistenceProber capability")
	}
	exists, err := prober.ProbeGraphExists(context.Background(), "MATCH (n) RETURN count(n) > 0", nil)
	if err != nil || !exists || !inner.probed {
		t.Fatalf("probing inner: exists=%v err=%v probed=%v, want true, nil, true", exists, err, inner.probed)
	}

	plain := &plainMaterializerExecutor{}
	prober = WrapCypherExecutorWithGate(plain, gate).(workload.GraphExistenceProber)
	if _, err := prober.ProbeGraphExists(context.Background(), "MATCH (n) RETURN count(n) > 0", nil); err == nil {
		t.Fatal("plain inner: got nil error, want unsupported target probes error")
	}
}

type plainMaterializerExecutor struct{ calls int }

func (p *plainMaterializerExecutor) Execute(_ context.Context, _ contractwrite.Statement) error {
	p.calls++
	return nil
}

type countingMaterializerExecutor struct {
	plainMaterializerExecutor
}

func (c *countingMaterializerExecutor) ExecuteCypherCountingRelationshipDeletes(
	ctx context.Context, cypherText string, params map[string]any,
) (int64, error) {
	_ = c.Execute(ctx, contractwrite.Statement{Operation: contractwrite.OperationCanonicalRetract, Cypher: cypherText, Parameters: params})
	return 5, nil
}

// TestCypherExecutorGateForwardsRelationshipDeleteCounts pins that the gate
// keeps the #7285 retract's delete counts when the inner chain can count, and
// still executes the write (reporting it uncounted) when it cannot.
func TestCypherExecutorGateForwardsRelationshipDeleteCounts(t *testing.T) {
	t.Parallel()

	gate := cypher.NewBackpressureGate(2, nil)
	counting := &countingMaterializerExecutor{}
	wrapped, ok := WrapCypherExecutorWithGate(counting, gate).(retract.CountingExecutor)
	if !ok {
		t.Fatal("gated executor lost the relationship delete counting capability")
	}
	if deleted, err := wrapped.ExecuteCypherCountingRelationshipDeletes(context.Background(), "MATCH ()-[r]->() DELETE r", nil); err != nil || deleted != 5 || counting.calls != 1 {
		t.Fatalf("counting inner: deleted=%d err=%v calls=%d, want 5, nil, 1", deleted, err, counting.calls)
	}

	plain := &plainMaterializerExecutor{}
	wrapped = WrapCypherExecutorWithGate(plain, gate).(retract.CountingExecutor)
	deleted, err := wrapped.ExecuteCypherCountingRelationshipDeletes(context.Background(), "MATCH ()-[r]->() DELETE r", nil)
	if !errors.Is(err, retract.ErrUncounted) || deleted != 0 || plain.calls != 1 {
		t.Fatalf("plain inner: deleted=%d err=%v calls=%d, want the write executed and reported uncounted", deleted, err, plain.calls)
	}
}
