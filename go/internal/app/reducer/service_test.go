// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel/trace"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"
	"github.com/eshu-hq/eshu/go/internal/graph/readport"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// buildReducerService is the test-only entry to the production wiring: it
// delegates to buildReducerServiceWithLSNReader with no LSN reader and no
// maintenance gate. Production boots through buildObservedReducerService.
func buildReducerService(
	ctx context.Context,
	database db.ExecQueryer,
	neo4jExec sourcecypher.Executor,
	cypherExec contractwrite.Executor,
	intentStore *postgres.SharedIntentStore,
	neo4jReader node.CypherReader,
	graphReader readport.GraphQuery,
	getenv func(string) string,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	identityCache *postgres.IdentityEpochCache,
) (reducer.Service, error) {
	return buildReducerServiceWithLSNReader(
		ctx, database, neo4jExec, cypherExec, intentStore,
		neo4jReader, graphReader, getenv, tracer, instruments, logger, identityCache, nil, nil,
	)
}
