// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package stack

import (
	"context"
	"fmt"
	"io"
	"log/slog"

	sdkgraph "github.com/eshu-hq/eshu-sdk/runtimecontract/graph"
	"github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/graph"
	graphschemacompat "github.com/eshu-hq/eshu/go/internal/graph/compat"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// ApplySchema applies Postgres and Neo4j schema DDL directly in Go using the
// same bootstrap primitives and schema marker as bootstrap-data-plane.
func (s *Stack) ApplySchema(ctx context.Context) error {
	db, err := s.OpenPostgres(ctx)
	if err != nil {
		return fmt.Errorf("apply schema: open postgres: %w", err)
	}
	defer func() { _ = db.Close() }()

	sqlDB := postgres.SQLDB{DB: db}
	if err := postgres.ApplyBootstrap(ctx, sqlDB); err != nil {
		return fmt.Errorf("apply schema: postgres bootstrap: %w", err)
	}

	driver, err := s.OpenNeo4j(ctx)
	if err != nil {
		return fmt.Errorf("apply schema: open neo4j: %w", err)
	}
	defer func() { _ = driver.Close(context.Background()) }()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	exec := &neo4jSchemaExecutor{
		driver:       driver,
		databaseName: s.Neo4jDatabase,
	}
	if err := graph.EnsureSchemaWithBackendStrict(ctx, exec, logger, graph.SchemaBackendNeo4j); err != nil {
		return fmt.Errorf("apply schema: neo4j schema: %w", err)
	}

	schemaApp, err := graph.SchemaApplicationForBackend(graph.SchemaBackendNeo4j)
	if err != nil {
		return fmt.Errorf("apply schema: resolve neo4j schema application: %w", err)
	}
	if err := graphschemacompat.MarkApplied(ctx, sqlDB, schemaApp); err != nil {
		return fmt.Errorf("apply schema: mark neo4j schema applied: %w", err)
	}
	return nil
}

type neo4jSchemaExecutor struct {
	driver       neo4j.DriverWithContext
	databaseName string
}

func (e *neo4jSchemaExecutor) ExecuteCypher(ctx context.Context, stmt sdkgraph.CypherStatement) error {
	session := e.driver.NewSession(ctx, neo4j.SessionConfig{
		AccessMode:   neo4j.AccessModeWrite,
		DatabaseName: e.databaseName,
	})
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, stmt.Cypher, stmt.Parameters)
	if err != nil {
		return fmt.Errorf("execute neo4j schema statement: %w", err)
	}
	if _, err := result.Consume(ctx); err != nil {
		return fmt.Errorf("consume neo4j schema statement: %w", err)
	}
	return nil
}
