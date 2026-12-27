// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"fmt"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

var _ sourcecypher.ProbeExecutor = bootstrapNeo4jExecutor{}

// ExecuteProbe implements sourcecypher.ProbeExecutor so bootstrap-index's
// composed canonical executor chain (BackpressureGate -> TimeoutExecutor ->
// InstrumentedExecutor -> RetryingExecutor -> bootstrapNeo4jExecutor) can run
// indexed existence probes such as CanonicalNodeWriter.HasLiveRepository.
// AccessModeWrite matches projectorNeo4jExecutor.ExecuteProbe so the probe
// observes leader-routed graph state rather than a lagging follower.
func (e bootstrapNeo4jExecutor) ExecuteProbe(ctx context.Context, stmt sourcecypher.Statement) (bool, error) {
	if e.Driver == nil {
		return false, fmt.Errorf("neo4j driver is required")
	}

	session := e.Driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeWrite,
		DatabaseName: e.DatabaseName,
	})
	defer func() {
		_ = session.Close(ctx)
	}()

	result, err := session.Run(ctx, stmt.Cypher, stmt.Parameters, e.transactionConfigurers()...)
	if err != nil {
		return false, err
	}
	hasNext := result.Next(ctx)
	if err := result.Err(); err != nil {
		return false, err
	}
	return hasNext, nil
}
