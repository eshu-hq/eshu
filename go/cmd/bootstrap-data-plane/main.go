// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	_ "github.com/jackc/pgx/v5/stdlib"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/buildinfo"
	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/graphschemacompat"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type bootstrapExecutor interface {
	db.Executor
	QueryContext(context.Context, string, ...any) (db.Rows, error)
}

type bootstrapDB interface {
	bootstrapExecutor
	Close() error
}

type neo4jDeps struct {
	executor  graph.CypherExecutor
	inspector graphSchemaInspector
	// runner reads and writes in auto-commit transactions for the Neo4j
	// infra search key readiness probe and backfill (#7245).
	runner search.Runner
	close  func() error
}

type (
	openBootstrapDBFn func(context.Context, func(string) string) (bootstrapDB, error)
	applyPostgresFn   func(context.Context, bootstrapExecutor) error
	openNeo4jFn       func(context.Context, func(string) string) (neo4jDeps, error)
	applyNeo4jFn      func(context.Context, graph.CypherExecutor, *slog.Logger, graph.SchemaBackend) error
)

const (
	graphSchemaStatementTimeoutEnv     = "ESHU_GRAPH_SCHEMA_STATEMENT_TIMEOUT"
	defaultGraphSchemaStatementTimeout = 2 * time.Minute
)

func main() {
	if handled, err := buildinfo.PrintVersionFlag(os.Args[1:], os.Stdout, "eshu-bootstrap-data-plane"); handled {
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if handled, err := printInventoryFlag(os.Args[1:], os.Stdout); handled {
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	bootstrap, err := telemetry.NewBootstrap("eshu-bootstrap-data-plane")
	if err != nil {
		fallback := slog.New(slog.NewJSONHandler(os.Stderr, nil))
		fallback.Error("bootstrap-data-plane bootstrap failed", "event_name", "runtime.startup.failed", "error", err)
		os.Exit(1)
	}
	logger := newLogger(bootstrap, os.Stderr)
	if err := run(
		context.Background(),
		os.Getenv,
		logger,
		openBootstrapDB,
		func(ctx context.Context, exec bootstrapExecutor) error {
			return applyPostgresSchema(ctx, exec, os.Getenv, logger)
		},
		openNeo4j,
		graph.EnsureSchemaWithBackendStrict,
		productionRunOptions()...,
	); err != nil {
		logger.Error("bootstrap-data-plane failed", telemetry.EventAttr("runtime.startup.failed"), "error", err)
		os.Exit(1)
	}
}

const deferContentSearchIndexesEnv = "ESHU_DEFER_CONTENT_SEARCH_INDEXES"

func applyPostgresSchema(ctx context.Context, exec bootstrapExecutor, getenv func(string) string, logger *slog.Logger) error {
	raw := strings.TrimSpace(getenv(deferContentSearchIndexesEnv))
	deferred := false
	if raw != "" {
		var err error
		deferred, err = strconv.ParseBool(raw)
		if err != nil {
			return fmt.Errorf("%s must be a boolean: %w", deferContentSearchIndexesEnv, err)
		}
	}

	options, err := schemaBootstrapOptions(getenv, logger)
	if err != nil {
		return err
	}
	options.DeferContentSearchIndexes = deferred
	return postgres.ApplyBootstrapWithOptions(ctx, exec, options)
}

// schemaBootstrapOptions reads the #6956 coordination knobs
// (postgres.OwnershipWaitEnv, postgres.LockRetryBudgetEnv); unset leaves the
// postgres package defaults in force.
func schemaBootstrapOptions(getenv func(string) string, logger *slog.Logger) (postgres.BootstrapOptions, error) {
	options, err := postgres.BootstrapOptionsFromEnv(getenv)
	if err != nil {
		return postgres.BootstrapOptions{}, err
	}
	options.Logger = logger
	return options, nil
}

func newLogger(bootstrap telemetry.Bootstrap, writer io.Writer) *slog.Logger {
	return telemetry.NewLoggerWithWriter(bootstrap, "bootstrap", "bootstrap-data-plane", writer)
}

func run(
	ctx context.Context,
	getenv func(string) string,
	logger *slog.Logger,
	openDBFn openBootstrapDBFn,
	applyPgFn applyPostgresFn,
	openNeo4jFn openNeo4jFn,
	applyNeo4jFn applyNeo4jFn,
	opts ...runOption,
) (err error) {
	logger.Info("starting data-plane schema migration", telemetry.EventAttr("bootstrap.schema.started"))

	backend, err := schemaBackendFromEnv(getenv)
	if err != nil {
		return err
	}
	statementTimeout, err := graphSchemaStatementTimeout(getenv)
	if err != nil {
		return err
	}
	adoptOnly, err := graphSchemaAdoptOnly(getenv)
	if err != nil {
		return err
	}

	// Postgres schema
	database, err := openDBFn(ctx, getenv)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := database.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()

	if err = applyPostgresAndProjectionBackfill(ctx, database, applyPgFn, logger, opts...); err != nil {
		return err
	}

	schemaApplication, err := graph.SchemaApplicationForBackend(backend)
	if err != nil {
		return err
	}
	applied, refreshMarker, latestFingerprint, err := graphSchemaAlreadyApplied(ctx, database, schemaApplication)
	if err != nil {
		return err
	}
	// The marker lives in Postgres and describes a graph it cannot inspect. After
	// a disaster-recovery graph wipe with Postgres preserved it still matches, so
	// an operator who wiped the graph sets ESHU_GRAPH_SCHEMA_FORCE_REAPPLY to
	// override it. See docs/public/operate/graph-rebuild-from-facts.md.
	forceReapply := graphSchemaForceReapply(getenv)
	if forceReapply && applied {
		logger.Warn(
			"graph schema marker overridden by force reapply",
			telemetry.EventAttr("bootstrap.graph.force_reapply"),
			"graph_backend", backend,
			"schema_fingerprint", schemaApplication.Fingerprint,
			"marker_fingerprint", latestFingerprint,
		)
	}

	if applied && !forceReapply {
		if refreshMarker {
			if err = markGraphSchemaApplied(ctx, database, schemaApplication); err != nil {
				return err
			}
		}
		logger.Info(
			"graph schema already applied",
			telemetry.EventAttr("bootstrap.graph.skipped"),
			"graph_backend", backend,
			"schema_fingerprint", schemaApplication.Fingerprint,
			"latest_schema_fingerprint", latestFingerprint,
			"statement_count", schemaApplication.StatementCount,
		)
		return nil
	}

	nd, err := openNeo4jFn(ctx, getenv)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := nd.close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()

	graphExecutor := graph.CypherExecutor(&statementTimeoutExecutor{
		executor: nd.executor,
		timeout:  statementTimeout,
	})
	keyRunner := infraSearchKeyRunner(nd.runner, statementTimeout)
	awaitSeconds := infraSearchKeyAwaitSeconds(statementTimeout)
	adoptionMode := graphSchemaAdoptionModeFromEnv(getenv, backend)
	if adoptOnly {
		adoptionMode = graphSchemaAdoptionRequired
	}
	var existingSchemaNames map[string]struct{}
	if adoptionMode != graphSchemaAdoptionDisabled {
		if nd.inspector == nil {
			if adoptionMode == graphSchemaAdoptionRequired {
				if adoptOnly {
					return fmt.Errorf("%s requires graph schema inspection support; graph DDL refused", graphSchemaAdoptOnlyEnv)
				}
				return fmt.Errorf("%s requires graph schema inspection support", graphSchemaAdoptExistingEnv)
			}
		} else {
			adopted, actualNames, err := adoptExistingGraphSchema(ctx, statementTimeout, database, nd.inspector, logger, schemaApplication,
				neo4jAdoptionGate(ctx, backend, keyRunner, logger, awaitSeconds))
			if err != nil {
				return err
			}
			if adopted {
				return nil
			}
			if adoptOnly {
				return fmt.Errorf("%s refused incomplete graph schema; graph DDL and marker were not applied", graphSchemaAdoptOnlyEnv)
			}
			existingSchemaNames = actualNames
		}
	}
	if backend == graph.SchemaBackendNornicDB && len(existingSchemaNames) > 0 {
		graphExecutor = &missingGraphSchemaExecutor{
			executor:      graphExecutor,
			existingNames: existingSchemaNames,
		}
	}
	if backend == graph.SchemaBackendNeo4j {
		if err = checkInfraSearchKeyReadiness(ctx, keyRunner, logger); err != nil {
			return err
		}
	}
	if err = applyNeo4jFn(ctx, graphExecutor, logger, backend); err != nil {
		return err
	}
	if backend == graph.SchemaBackendNeo4j {
		if err = backfillInfraSearchKeys(ctx, keyRunner, logger, awaitSeconds); err != nil {
			return err
		}
		if err = migrateModuleImportKeys(ctx, keyRunner, logger); err != nil {
			return err
		}
		if err = backfillRepositoryNormalizedRemoteURLs(ctx, keyRunner, logger); err != nil {
			return err
		}
	}
	if err = markGraphSchemaApplied(ctx, database, schemaApplication); err != nil {
		return err
	}
	logger.Info("graph schema applied", telemetry.EventAttr("bootstrap.graph.applied"), "graph_backend", backend)

	return nil
}

const latestGraphSchemaAppliedQuery = `
SELECT schema_fingerprint, compatible_fingerprints
FROM graph_schema_applications
WHERE backend = $1
ORDER BY applied_at DESC
LIMIT 1
`

func graphSchemaFingerprint(backend graph.SchemaBackend) (string, int, error) {
	app, err := graph.SchemaApplicationForBackend(backend)
	if err != nil {
		return "", 0, err
	}
	return app.Fingerprint, app.StatementCount, nil
}

func graphSchemaAlreadyApplied(
	ctx context.Context,
	database bootstrapExecutor,
	app graph.SchemaApplication,
) (applied bool, refreshMarker bool, latestFingerprint string, err error) {
	rows, err := database.QueryContext(ctx, latestGraphSchemaAppliedQuery, string(app.Backend))
	if err != nil {
		return false, false, "", fmt.Errorf("query graph schema marker: %w", err)
	}
	if rows == nil {
		return false, false, "", fmt.Errorf("query graph schema marker: rows are required")
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return false, false, "", fmt.Errorf("query graph schema marker: %w", err)
		}
		return false, false, "", nil
	}
	var compatibleRaw []byte
	if err := rows.Scan(&latestFingerprint, &compatibleRaw); err != nil {
		return false, false, "", fmt.Errorf("scan graph schema marker: %w", err)
	}
	if err := rows.Err(); err != nil {
		return false, false, "", fmt.Errorf("query graph schema marker: %w", err)
	}
	if latestFingerprint == app.Fingerprint {
		return true, true, latestFingerprint, nil
	}
	var compatible []string
	if err := json.Unmarshal(compatibleRaw, &compatible); err != nil {
		return false, false, "", fmt.Errorf("decode graph schema compatible fingerprints: %w", err)
	}
	if slices.Contains(compatible, app.Fingerprint) {
		return true, false, latestFingerprint, nil
	}
	return false, false, latestFingerprint, nil
}

func markGraphSchemaApplied(
	ctx context.Context,
	database bootstrapExecutor,
	app graph.SchemaApplication,
) error {
	return graphschemacompat.MarkApplied(ctx, database, app)
}

func graphSchemaStatementTimeout(getenv func(string) string) (time.Duration, error) {
	raw := getenv(graphSchemaStatementTimeoutEnv)
	if raw == "" {
		return defaultGraphSchemaStatementTimeout, nil
	}
	timeout, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", graphSchemaStatementTimeoutEnv, err)
	}
	if timeout <= 0 {
		return 0, fmt.Errorf("%s must be greater than zero", graphSchemaStatementTimeoutEnv)
	}
	return timeout, nil
}

func schemaBackendFromEnv(getenv func(string) string) (graph.SchemaBackend, error) {
	backend, err := runtimecfg.LoadGraphBackend(getenv)
	if err != nil {
		return "", err
	}
	switch backend {
	case runtimecfg.GraphBackendNeo4j:
		return graph.SchemaBackendNeo4j, nil
	case runtimecfg.GraphBackendNornicDB:
		return graph.SchemaBackendNornicDB, nil
	default:
		return "", errors.New("unsupported graph backend for schema")
	}
}

func openBootstrapDB(ctx context.Context, getenv func(string) string) (bootstrapDB, error) {
	database, err := runtimecfg.OpenPostgresForWorkload(ctx, getenv, runtimecfg.PostgresWorkloadBootstrap)
	if err != nil {
		return nil, err
	}
	return bootstrapSQLDB{SQLDB: postgres.SQLDB{DB: database}}, nil
}

type bootstrapSQLDB struct {
	postgres.SQLDB
}

func (database bootstrapSQLDB) Close() error {
	return database.DB.Close()
}

const neo4jCloseTimeout = 10 * time.Second

func openNeo4j(ctx context.Context, getenv func(string) string) (neo4jDeps, error) {
	driver, cfg, err := runtimecfg.OpenNeo4jDriver(ctx, getenv)
	if err != nil {
		return neo4jDeps{}, err
	}

	return neo4jDeps{
		executor: &neo4jSchemaExecutor{
			driver:       driver,
			databaseName: cfg.DatabaseName,
		},
		inspector: &neo4jSchemaExecutor{
			driver:       driver,
			databaseName: cfg.DatabaseName,
		},
		runner: &neo4jSchemaExecutor{
			driver:       driver,
			databaseName: cfg.DatabaseName,
		},
		close: func() error {
			closeCtx, cancel := context.WithTimeout(context.Background(), neo4jCloseTimeout)
			defer cancel()
			return driver.Close(closeCtx)
		},
	}, nil
}

type statementTimeoutExecutor struct {
	executor graph.CypherExecutor
	timeout  time.Duration
}

func (e *statementTimeoutExecutor) ExecuteCypher(ctx context.Context, stmt graph.CypherStatement) error {
	statementCtx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()

	err := e.executor.ExecuteCypher(statementCtx, stmt)
	if err != nil {
		if errors.Is(statementCtx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("graph schema statement exceeded %s: %w", e.timeout, context.DeadlineExceeded)
		}
		return err
	}
	if errors.Is(statementCtx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("graph schema statement exceeded %s: %w", e.timeout, context.DeadlineExceeded)
	}
	return nil
}

// neo4jSchemaExecutor adapts the Neo4j driver to the graph.CypherExecutor
// interface for schema DDL execution.
type neo4jSchemaExecutor struct {
	driver       neo4jdriver.DriverWithContext
	databaseName string
}

func (e *neo4jSchemaExecutor) ExecuteCypher(ctx context.Context, stmt graph.CypherStatement) error {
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
