// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localsupervisor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	sdkgraph "github.com/eshu-hq/eshu-sdk/runtimecontract/graph"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	querycontract "github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/graph"
	graphschemacompat "github.com/eshu-hq/eshu/go/internal/graph/compat"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

var localGraphApplySchema = applyLocalGraphSchema

func applyLocalGraphBootstrap(
	ctx context.Context,
	runtimeConfig RuntimeConfig,
	managedGraph *ManagedGraph,
) error {
	if runtimeConfig.Profile != querycontract.ProfileLocalAuthoritative || managedGraph == nil {
		return nil
	}
	backend, err := localGraphSchemaBackend(runtimeConfig, managedGraph)
	if err != nil {
		return err
	}
	return localGraphApplySchema(ctx, localGraphSchemaEnv(runtimeConfig, managedGraph), backend)
}

func localGraphSchemaBackend(
	runtimeConfig RuntimeConfig,
	managedGraph *ManagedGraph,
) (graph.SchemaBackend, error) {
	if runtimeConfig.GraphBackend != managedGraph.Backend {
		return "", fmt.Errorf(
			"local graph backend mismatch: runtime=%q managed=%q",
			runtimeConfig.GraphBackend,
			managedGraph.Backend,
		)
	}
	switch managedGraph.Backend {
	case querycontract.GraphBackendNeo4j:
		return graph.SchemaBackendNeo4j, nil
	default:
		return "", fmt.Errorf("local graph backend %q does not support schema bootstrap; only %q is supported", managedGraph.Backend, querycontract.GraphBackendNeo4j)
	}
}

func localGraphSchemaEnv(runtimeConfig RuntimeConfig, managedGraph *ManagedGraph) func(string) string {
	overrides := graphEnvOverrides(managedGraph)
	if overrides == nil {
		overrides = map[string]string{}
	}
	if runtimeConfig.GraphBackend != "" {
		overrides["ESHU_GRAPH_BACKEND"] = string(runtimeConfig.GraphBackend)
	}
	return func(key string) string {
		if value, ok := overrides[key]; ok {
			return value
		}
		return os.Getenv(key)
	}
}

func applyLocalGraphSchema(
	ctx context.Context,
	getenv func(string) string,
	backend graph.SchemaBackend,
) (err error) {
	driver, cfg, err := runtimecfg.OpenNeo4jDriver(ctx, getenv)
	if err != nil {
		return fmt.Errorf("open local graph schema connection: %w", err)
	}
	defer func() {
		if closeErr := driver.Close(context.Background()); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()

	executor := localGraphSchemaExecutor{
		driver:       driver,
		databaseName: cfg.DatabaseName,
	}
	if err = graph.EnsureSchemaWithBackend(ctx, executor, slog.Default(), backend); err != nil {
		return fmt.Errorf("apply local graph schema: %w", err)
	}
	return nil
}

func markLocalGraphSchemaApplied(
	ctx context.Context,
	postgresDSN string,
	runtimeConfig RuntimeConfig,
	managedGraph *ManagedGraph,
) (err error) {
	if runtimeConfig.Profile != querycontract.ProfileLocalAuthoritative || managedGraph == nil {
		return nil
	}
	backend, err := localGraphSchemaBackend(runtimeConfig, managedGraph)
	if err != nil {
		return err
	}
	app, err := graph.SchemaApplicationForBackend(backend)
	if err != nil {
		return err
	}
	db, err := runtimecfg.OpenPostgresForWorkload(ctx, func(key string) string {
		if key == "ESHU_POSTGRES_DSN" {
			return postgresDSN
		}
		return os.Getenv(key)
	}, runtimecfg.PostgresWorkloadRuntime)
	if err != nil {
		return fmt.Errorf("open local postgres graph schema marker connection: %w", err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if err := graphschemacompat.MarkApplied(ctx, postgres.SQLDB{DB: db}, app); err != nil {
		return fmt.Errorf("mark local graph schema applied: %w", err)
	}
	return nil
}

type localGraphSchemaExecutor struct {
	driver       neo4jdriver.DriverWithContext
	databaseName string
}

func (e localGraphSchemaExecutor) ExecuteCypher(ctx context.Context, stmt sdkgraph.CypherStatement) error {
	session := e.driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeWrite,
		DatabaseName: e.databaseName,
	})
	defer func() {
		_ = session.Close(ctx)
	}()

	result, err := session.Run(ctx, stmt.Cypher, stmt.Parameters)
	if err != nil {
		return err
	}
	_, err = result.Consume(ctx)
	return err
}
