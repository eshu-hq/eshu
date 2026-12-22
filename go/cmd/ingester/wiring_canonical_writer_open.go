// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"io"
	"log/slog"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/graphbackpressure"
	"github.com/eshu-hq/eshu/go/internal/graphschemacompat"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// newIngesterCanonicalGate builds the single in-flight permit pool that bounds
// the ingester's concurrent canonical NornicDB writes (#4729 / #4456), matching
// bootstrap-index and the reducer so all three writer processes honor
// ESHU_GRAPH_WRITE_MAX_IN_FLIGHT (or its canonical-class override
// ESHU_GRAPH_WRITE_CANONICAL_MAX_IN_FLIGHT) instead of leaving the ingester
// unbounded. A non-positive ceiling (both env vars unset) yields a nil gate,
// which graphbackpressure.WrapExecutorWithGate treats as a passthrough.
//
// The gate is passed INTO canonicalExecutorForGraphBackend, which wraps the
// inner GroupExecutor layer beneath the phase-group fan-out — NOT the outer
// nornicDBPhaseGroupExecutor — so a permit bounds each concurrent inner
// ExecuteGroup and the phase-group capability survives. This writer is opened
// once at process startup and shared across every canonical write, so a single
// gate bounds the whole process.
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

// openIngesterCanonicalWriter opens the canonical graph writer for the
// configured backend (Neo4j or NornicDB), applying the backend-specific
// batching and phase-group tuning knobs read from the environment. database
// is the already-open Postgres handle the ingester's main() owns (see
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
	schemaFence, err := graphschemacompat.NewWriteFenceForRuntime(postgres.SQLQueryer(database), getenv)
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

	profileGroupStatements, profileFileGroups, err := ingesterGroupProfileOptions(graphBackend, getenv)
	if err != nil {
		return failAfterDriverOpen(err)
	}
	warnUnboundedNeo4jWriteTimeout(slog.Default(), graphBackend, getenv)
	rawExecutor := ingesterNeo4jExecutor{
		Driver:                 driver,
		DatabaseName:           cfg.DatabaseName,
		TxTimeout:              canonicalTransactionTimeout(graphBackend, getenv),
		ProfileGroupStatements: profileGroupStatements,
		ProfileFileGroups:      profileFileGroups,
		Logger:                 logger,
		Instruments:            instruments,
	}

	nornicDBGroupedWrites := false
	phaseGroupStatements := defaultNornicDBPhaseGroupStatements
	filePhaseStatements := defaultNornicDBFilePhaseStatements
	structuralEdgePhaseStatements := defaultNornicDBStructuralEdgePhaseStatements
	fileBatchSize := 0
	entityPhaseStatements := defaultNornicDBEntityPhaseStatements
	entityBatchSize := 0
	entityLabelPhaseStatements := map[string]int(nil)
	nornicDBBatchedEntityContainment := false
	if graphBackend == runtimecfg.GraphBackendNornicDB {
		nornicDBGroupedWrites, err = nornicDBCanonicalGroupedWrites(getenv)
		if err != nil {
			return failAfterDriverOpen(err)
		}
		phaseGroupStatements, err = nornicDBPhaseGroupStatements(getenv)
		if err != nil {
			return failAfterDriverOpen(err)
		}
		filePhaseStatements, err = nornicDBFilePhaseGroupStatements(getenv)
		if err != nil {
			return failAfterDriverOpen(err)
		}
		structuralEdgePhaseStatements, err = nornicDBStructuralEdgePhaseGroupStatements(getenv)
		if err != nil {
			return failAfterDriverOpen(err)
		}
		fileBatchSize, err = nornicDBFileBatchSize(getenv)
		if err != nil {
			return failAfterDriverOpen(err)
		}
		entityPhaseStatements, err = nornicDBEntityPhaseGroupStatements(getenv)
		if err != nil {
			return failAfterDriverOpen(err)
		}
		entityBatchSize, err = nornicDBEntityBatchSize(getenv)
		if err != nil {
			return failAfterDriverOpen(err)
		}
		entityLabelPhaseStatements, err = nornicDBEntityLabelPhaseGroupStatements(getenv, entityPhaseStatements)
		if err != nil {
			return failAfterDriverOpen(err)
		}
		nornicDBBatchedEntityContainment, err = nornicDBBatchedEntityContainmentEnabled(getenv)
		if err != nil {
			return failAfterDriverOpen(err)
		}
	}

	entityPhaseConcurrency := 0
	retractBatchSize := defaultNornicDBCanonicalRetractBatchSize
	if graphBackend == runtimecfg.GraphBackendNornicDB {
		entityPhaseConcurrency, err = nornicDBEntityPhaseConcurrency(getenv)
		if err != nil {
			return failAfterDriverOpen(err)
		}
		retractBatchSize, err = nornicDBCanonicalRetractBatchSize(getenv)
		if err != nil {
			return failAfterDriverOpen(err)
		}
	}
	canonicalExecutor := canonicalExecutorForGraphBackend(
		rawExecutor,
		graphBackend,
		canonicalTransactionTimeout(graphBackend, getenv),
		nornicDBGroupedWrites,
		phaseGroupStatements,
		filePhaseStatements,
		structuralEdgePhaseStatements,
		entityPhaseStatements,
		entityLabelPhaseStatements,
		entityPhaseConcurrency,
		retractBatchSize,
		tracer,
		instruments,
		newIngesterCanonicalGate(getenv, instruments),
	)
	writer, err := newIngesterCanonicalNodeWriter(canonicalExecutor, graphBackend, neo4jBatchSize(getenv), instruments)
	if err != nil {
		return failAfterDriverOpen(err)
	}
	writer = decorateIngesterCanonicalWriter(writer, tracer, driver, cfg.DatabaseName, schemaFence.Check, database, instruments)
	labelBatchSizes := map[string]int(nil)
	if graphBackend == runtimecfg.GraphBackendNornicDB {
		if nornicDBBatchedEntityContainment {
			slog.Info("NornicDB batched entity containment enabled",
				"graph_backend", string(graphBackend),
				"env_var", nornicDBBatchedEntityContainmentEnv)
		}
		labelBatchSizes, err = nornicDBEntityLabelBatchSizes(getenv, entityBatchSize)
		if err != nil {
			return failAfterDriverOpen(err)
		}
	}
	writer = configureIngesterCanonicalWriter(writer, ingesterCanonicalWriterConfig{
		GraphBackend:                     graphBackend,
		FileBatchSize:                    fileBatchSize,
		EntityBatchSize:                  entityBatchSize,
		EntityLabelBatchSizes:            labelBatchSizes,
		NornicDBBatchedEntityContainment: nornicDBBatchedEntityContainment,
	})

	return writer, ingesterNeo4jDriverCloser{Driver: driver}, nil
}

// decorateIngesterCanonicalWriter attaches the ingester's resolvers, schema
// fence, and #8316 retired-repository observer to a fresh canonical writer.
// Split out so openIngesterCanonicalWriter stays under the funlen limit.
func decorateIngesterCanonicalWriter(
	writer *sourcecypher.CanonicalNodeWriter,
	tracer trace.Tracer,
	driver neo4jdriver.DriverWithContext,
	databaseName string,
	schemaCheck func(context.Context) error,
	database postgres.SQLDB,
	instruments *telemetry.Instruments,
) *sourcecypher.CanonicalNodeWriter {
	return writer.WithTracer(tracer).WithTerraformStateOwnershipResolver(
		// driftOverlay routes the backend-anchor read through the shared
		// delta-overlay helper (#10006).
		ingesterTerraformStateOwnershipResolver{resolver: tfstatebackend.NewResolver(postgres.TerraformDriftOverlay{
			Store:  postgres.NewFactStore(database).WithInstruments(instruments),
			Caller: postgres.TerraformBackendCallerIngester,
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
// re-opens the items that lost edges with the retired node. On NornicDB the
// bare retirement reports no id and the observer never fires; the gap
// reconciliation covers those losses.
func ingesterRetiredRepositoryObserver(database postgres.SQLDB) sourcecypher.RetiredRepositoryObserver {
	fingerprints := postgres.NewRelationshipStore(database)
	return func(ctx context.Context, repoIDs []string) error {
		_, err := fingerprints.InvalidateDeployableUnitReopenFingerprintsForRepos(ctx, repoIDs)
		return err
	}
}
