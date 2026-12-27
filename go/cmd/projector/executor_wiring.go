// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/graph/capture"
	"github.com/eshu-hq/eshu/go/internal/graphbackpressure"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func projectorCanonicalExecutorForGraphBackend(
	rawExecutor sourcecypher.Executor,
	getenv func(string) string,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	captureSession *capture.Session,
) sourcecypher.Executor {
	instrumentedExecutor := &sourcecypher.InstrumentedExecutor{
		Inner: &sourcecypher.RetryingExecutor{
			Inner:       rawExecutor,
			MaxRetries:  3,
			Instruments: instruments,
		},
		Tracer:      tracer,
		Instruments: instruments,
	}
	// Bound writes with a client deadline so a timed-out write requeues as
	// graph_write_timeout; only an explicit opt-out (zero timeout) leaves it
	// unwrapped.
	outer := boundNeo4jWrites(instrumentedExecutor, projectorCanonicalTransactionTimeout(getenv))
	// Bound concurrent canonical writes so a slow graph backend slows intake
	// instead of dead-lettering recoverable projector work (issue #3560). The
	// wrapper sits outside retry/timeout so one permit covers a whole write
	// attempt; a non-positive ESHU_GRAPH_WRITE_MAX_IN_FLIGHT leaves it a
	// passthrough. A nil session returns the chain unchanged.
	return captureSession.Writer(graphbackpressure.Wrap(
		outer,
		graphbackpressure.MaxInFlight(getenv),
		instruments,
	))
}
