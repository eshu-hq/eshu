// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"io"
	"log/slog"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
	"go.opentelemetry.io/otel/trace"

	graphschemacompat "github.com/eshu-hq/eshu/go/internal/graph/compat"
	graphbackpressure "github.com/eshu-hq/eshu/go/internal/graph/pressure"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	canonicalwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/writer"
	cypherretry "github.com/eshu-hq/eshu/go/internal/storage/cypher/retry"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	clouddrift "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/drift"
	pgrel "github.com/eshu-hq/eshu/go/internal/storage/postgres/relationship"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
	pgtfstate "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// newIngesterCanonicalGate builds the single in-flight permit pool that bounds
// the ingester's concurrent canonical Neo4j writes (#4729 / #4456), matching
// bootstrap-index and the reducer so all three writer processes honor
// ESHU_GRAPH_WRITE_MAX_IN_FLIGHT (or its canonical-class override
// ESHU_GRAPH_WRITE_CANONICAL_MAX_IN_FLIGHT) instead of leaving the ingester
// unbounded. A non-positive ceiling (both env vars unset) yields a nil gate,
// which graphbackpressure.WrapExecutorWithGate treats as a passthrough.
func newIngesterCanonicalGate(
	getenv func(string) string,
	instruments *telemetry.Instruments,
) *sourcecypher.BackpressureGate {
	return graphbackpressure.NewGate(
		graphbackpressure.ClassMaxInFlight(getenv, graphbackpressure.CanonicalMaxInFlightEnv),
		instruments,
		graphbackpressure.CanonicalGateName,
	)
}

func canonicalExecutorForGraphBackend(
	rawExecutor sourcecypher.Executor,
	writeTimeout time.Duration,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	gate *sourcecypher.BackpressureGate,
) sourcecypher.Executor {
	instrumented := &sourcecypher.InstrumentedExecutor{
		Inner: &cypherretry.RetryingExecutor{
			Inner:       rawExecutor,
			MaxRetries:  3,
			Instruments: instruments,
		},
		Tracer:      tracer,
		Instruments: instruments,
	}
	return graphbackpressure.WrapExecutorWithGate(boundNeo4jWrites(instrumented, writeTimeout), gate)
}

// openIngesterCanonicalWriterForRole opens the canonical Neo4j writer
// only for roles that run the projector. A collect-only process replaces
// the retired collector-git binary, which never opened Neo4j, so it gets
// a nil writer and a nil closer and cannot fail on missing graph
// configuration; buildIngesterServiceForRole only hands the writer to
// the projector service.
func openIngesterCanonicalWriterForRole(
	parent context.Context,
	role ingesterRole,
	database postgres.SQLDB,
	getenv func(string) string,
	logger *slog.Logger,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
) (runtime.CanonicalWriter, io.Closer, error) {
	if !role.includesProjector() {
		return nil, nil, nil
	}
	return openIngesterCanonicalWriter(parent, database, getenv, logger, tracer, instruments)
}

// openIngesterCanonicalWriter opens the canonical Neo4j graph writer, applying
// batching and write-timeout tuning read from the environment. database is the
// already-open Postgres handle the ingester's main() owns (see
// cmd/ingester/main.go); it is threaded in, not opened here, so the
// #5443 MATCHES_STATE ownership resolver reuses the process's single
// Postgres connection pool instead of duplicating a lifecycle
// (cmd/projector's openProjectorCanonicalWriter follows the same pattern).
func openIngesterCanonicalWriter(
	parent context.Context,
	database postgres.SQLDB,
	getenv func(string) string,
	logger *slog.Logger,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
) (runtime.CanonicalWriter, io.Closer, error) {
	if writer, closer, ok := maybeLocalLightweightCanonicalWriter(getenv); ok {
		return writer, closer, nil
	}
	graphBackend, err := runtimecfg.LoadGraphBackend(getenv)
	if err != nil {
		return nil, nil, err
	}
	// Re-checks the applied graph schema marker while this process runs, so a
	// schema application recorded underneath an already-started ingester stops
	// its canonical writes instead of only refusing the next one to start.
	schemaFence, err := graphschemacompat.NewWriteFenceForRuntime(statusstore.SQLQueryer(database), getenv)
	if err != nil {
		return nil, nil, err
	}
	driver, cfg, err := runtimecfg.OpenNeo4jDriver(parent, getenv)
	if err != nil {
		return nil, nil, err
	}
	failAfterDriverOpen := func(err error) (runtime.CanonicalWriter, io.Closer, error) {
		_ = closeIngesterNeo4jDriver(driver)
		return nil, nil, err
	}

	profileGroupStatements, err := neo4jProfileGroupStatements(getenv)
	if err != nil {
		return failAfterDriverOpen(err)
	}
	writeTimeout := canonicalTransactionTimeout(getenv)
	warnUnboundedNeo4jWriteTimeout(slog.Default(), graphBackend, getenv)
	rawExecutor := ingesterNeo4jExecutor{
		Driver:                 driver,
		DatabaseName:           cfg.DatabaseName,
		TxTimeout:              writeTimeout,
		ProfileGroupStatements: profileGroupStatements,
		Logger:                 logger,
		Instruments:            instruments,
	}

	canonicalExecutor := canonicalExecutorForGraphBackend(
		rawExecutor,
		writeTimeout,
		tracer,
		instruments,
		newIngesterCanonicalGate(getenv, instruments),
	)
	writer, err := newIngesterCanonicalNodeWriter(canonicalExecutor, graphBackend, neo4jBatchSize(getenv), instruments)
	if err != nil {
		return failAfterDriverOpen(err)
	}
	writer = decorateIngesterCanonicalWriter(writer, tracer, driver, cfg.DatabaseName, schemaFence.Check, database, instruments)
	writer = configureIngesterCanonicalWriter(writer, ingesterCanonicalWriterConfig{
		GraphBackend: graphBackend,
	})

	return writer, ingesterNeo4jDriverCloser{Driver: driver}, nil
}

// decorateIngesterCanonicalWriter attaches the ingester's resolvers, schema
// fence, and #8316 retired-repository observer to a fresh canonical writer.
// Split out so openIngesterCanonicalWriter stays under the funlen limit.
func decorateIngesterCanonicalWriter(
	writer *canonicalwriter.CanonicalNodeWriter,
	tracer trace.Tracer,
	driver neo4jdriver.DriverWithContext,
	databaseName string,
	schemaCheck func(context.Context) error,
	database postgres.SQLDB,
	instruments *telemetry.Instruments,
) *canonicalwriter.CanonicalNodeWriter {
	return writer.WithTracer(tracer).WithTerraformStateOwnershipResolver(
		// driftOverlay routes the backend-anchor read through the shared
		// delta-overlay helper (#10006).
		ingesterTerraformStateOwnershipResolver{resolver: tfstatebackend.NewResolver(clouddrift.TerraformDriftOverlay{
			DB:          database,
			Instruments: instruments,
			Caller:      pgtfstate.TerraformBackendCallerIngester,
		})},
	).WithTerraformStateConfigMatchResolver(
		ingesterTerraformStateConfigMatchResolver{driver: driver, databaseName: databaseName},
	).WithKustomizeOverlayResolver(
		ingesterKustomizeOverlayResolver{driver: driver, databaseName: databaseName},
	).WithSchemaWriteFence(schemaCheck).WithRetiredRepositoryObserver(
		ingesterRetiredRepositoryObserver(database),
	)
}

// ingesterRetiredRepositoryObserver invalidates the
// deployable_unit_correlation reopen fingerprints of every repository the
// path-conflict retirement deleted (#8316), so the next maintenance pass
// re-opens the items that lost edges with the retired node.
func ingesterRetiredRepositoryObserver(database postgres.SQLDB) sourcecypher.RetiredRepositoryObserver {
	fingerprints := pgrel.NewRelationshipStore(database)
	return func(ctx context.Context, repoIDs []string) error {
		_, err := fingerprints.InvalidateDeployableUnitReopenFingerprintsForRepos(ctx, repoIDs)
		return err
	}
}
