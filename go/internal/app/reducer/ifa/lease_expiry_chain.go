// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ifa

import (
	"fmt"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/app/reducer/graph"
	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// GraphWriteChain keeps fault injection on the shared retry-capable
// base, canonical and materializer writes under the same permit pools, and
// the tagged lease-expiry pause outside the canonical permit. The raw base
// remains available for the separately bounded semantic path.
type GraphWriteChain struct {
	Raw       sourcecypher.Executor
	Canonical sourcecypher.Executor
	Cypher    contractwrite.Executor
	Gate      graph.WriteGate
	Barrier   *LeaseExpiryBarrier
}

// BuildGraphWriteChain preserves the graph wrapper order. A real graph
// call returns through the permit and retry layers before the optional barrier
// waits in the still-active GCP reducer handler.
func BuildGraphWriteChain(
	graphExec sourcecypher.Executor,
	cypher contractwrite.Executor,
	getenv func(string) string,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (GraphWriteChain, error) {
	// The tagged fault decorator must wrap the persistent RetryingExecutor
	// before either canonical or semantic graph paths are constructed.
	wrapped, err := wrapIfaFaultExecutor(graphExec, getenv, logger)
	if err != nil {
		return GraphWriteChain{}, fmt.Errorf("wrap ifa graph executor: %w", err)
	}
	gate := graph.NewWriteGate(getenv, instruments)
	barrier, err := newIfaLeaseExpiryBarrier(getenv)
	if err != nil {
		return GraphWriteChain{}, err
	}
	return GraphWriteChain{
		Raw:       wrapped,
		Canonical: barrier.WrapGraph(gate.BoundExecutor(wrapped)),
		Cypher:    gate.BoundCypherExecutor(cypher),
		Gate:      gate,
		Barrier:   barrier,
	}, nil
}
