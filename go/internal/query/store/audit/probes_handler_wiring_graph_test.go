// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"time"

	"github.com/eshu-hq/eshu/go/internal/query"
	runtimedeclaration "github.com/eshu-hq/eshu/go/internal/query/runtime/declaration"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/reducer/ssmhost"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// The builders below mirror the TagHistoryHandler, runtimedeclaration.Handler
// and SSMHostInventoryHandler literals in go/internal/query/serve_router.go,
// like the builders in probes_handler_wiring_test.go: every graph port goes on
// the graph recorder and every Postgres-backed port on the SQL recorder.

// The probedHandlerPorts entries for the three handlers built here.
var (
	graphLaneTagHistoryPorts = handlerPorts{literal: "TagHistoryHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}, unset: map[string]string{
		"Cursors": "the continuation-token sealer, not a store: serve_router.go leaves it nil and only " +
			"cmd/eshu-local-api/wiring.go assigns the deployment keyring; Seal and Open read nothing",
	}}
	graphLaneRuntimeDeclarationPorts = handlerPorts{literal: "runtimedeclaration.Handler", omitted: map[string]string{
		"Profile": profileNotAStore, "Instruments": instrumentsNotAStore,
	}}
	graphLaneSSMHostPorts = handlerPorts{literal: "SSMHostInventoryHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}}
)

func wiredTagHistoryHandler(graph *audit.GraphRecorder) *query.TagHistoryHandler {
	return &query.TagHistoryHandler{Neo4j: graph}
}

func wiredRuntimeDeclarationHandler(graph *audit.GraphRecorder) *runtimedeclaration.Handler {
	return &runtimedeclaration.Handler{Neo4j: graph}
}

// probeSSMHostBounds are positive freshness bounds, the shape an operator
// configures through ESHU_SSM_HOST_MAX_CAPTURE_AGE and its two siblings.
// Production zeroes them when those variables are unset, and the handler then
// answers 503 before any read, so the probe runs the configured deployment.
var probeSSMHostBounds = ssmhost.Bounds{
	MaxCaptureAge:             24 * time.Hour,
	MaxCrossTypeSkew:          time.Hour,
	MaxPlatformObservationAge: 24 * time.Hour,
}

func wiredSSMHostInventoryHandler(store db.ReadStore, graph *audit.GraphRecorder) *query.SSMHostInventoryHandler {
	return &query.SSMHostInventoryHandler{
		Content: query.NewContentReaderWithReadStore(store),
		Graph:   graph,
		Bounds:  probeSSMHostBounds,
		Now:     time.Now,
	}
}
