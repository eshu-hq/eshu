// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/graph/capture"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/semantic/entity"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	reducerNeo4jCloseTimeout             = 10 * time.Second
	defaultNornicDBCanonicalWriteTimeout = 30 * time.Second
	canonicalWriteTimeoutEnv             = "ESHU_CANONICAL_WRITE_TIMEOUT"
	nornicDBCanonicalGroupedWritesEnv    = "ESHU_NORNICDB_CANONICAL_GROUPED_WRITES"
	nornicDBSemanticEntityLabelBatchEnv  = "ESHU_NORNICDB_SEMANTIC_ENTITY_LABEL_BATCH_SIZES"
)

// neo4jSessionRunner wraps a Neo4j driver into the cypherRunner interface,
// opening a write session per call.
type neo4jSessionRunner struct {
	Driver       neo4jdriver.DriverWithContext
	DatabaseName string
	TxTimeout    time.Duration
}

func (r neo4jSessionRunner) RunCypher(ctx context.Context, cypher string, params map[string]any) error {
	if r.Driver == nil {
		return fmt.Errorf("neo4j driver is required")
	}

	session := r.Driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeWrite,
		DatabaseName: r.DatabaseName,
	})
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, cypher, params, r.transactionConfigurers()...)
	if err != nil {
		return err
	}
	summary, err := result.Consume(ctx)
	if err != nil {
		return err
	}
	// Issue #6783: publish Bolt summary counters to the call's
	// write-counts collector. Without a stashed collector this is a
	// one-lookup no-op.
	sourcecypher.ReportWriteCounts(ctx, cypher, params, sourcecypher.WriteCountersFromSummary(summary.Counters()))
	return nil
}

// RunCypherGroup executes multiple Cypher statements inside a single write
// transaction. session.ExecuteWrite automatically retries the entire function
// on transient errors (deadlocks, leader switches), giving us atomic
// retract+upsert with built-in resilience.
func (r neo4jSessionRunner) RunCypherGroup(ctx context.Context, stmts []sourcecypher.Statement) error {
	if r.Driver == nil {
		return fmt.Errorf("neo4j driver is required")
	}
	if len(stmts) == 0 {
		return nil
	}

	session := r.Driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeWrite,
		DatabaseName: r.DatabaseName,
	})
	defer func() { _ = session.Close(ctx) }()

	_, err := session.ExecuteWrite(ctx, func(tx neo4jdriver.ManagedTransaction) (any, error) {
		for _, stmt := range stmts {
			result, runErr := tx.Run(ctx, stmt.Cypher, stmt.Parameters)
			if runErr != nil {
				return nil, runErr
			}
			summary, consumeErr := result.Consume(ctx)
			if consumeErr != nil {
				return nil, consumeErr
			}
			sourcecypher.ReportWriteCounts(ctx, stmt.Cypher, stmt.Parameters, sourcecypher.WriteCountersFromSummary(summary.Counters()))
		}
		return nil, nil
	}, r.transactionConfigurers()...)
	return err
}

// Counted-write execution lives beside the seam in neo4j_counted_write.go:
// the runner collects each statement's MatchedCountColumn RETURN row before
// Consume, so the matched count is atomic with the write (#10938).

func (r neo4jSessionRunner) transactionConfigurers() []func(*neo4jdriver.TransactionConfig) {
	if r.TxTimeout <= 0 {
		return nil
	}
	return []func(*neo4jdriver.TransactionConfig){neo4jdriver.WithTxTimeout(r.TxTimeout)}
}

// QueryCypherExists runs a read-only Cypher query and returns true if at
// least one row is returned. This implements neo4j.CypherReader for the
// node.Checker pre-flight check, and (#5998 review F8) the
// cypherProber capability cypherRunnerStatementExecutor.ExecuteProbe uses for
// the rationale retract probe guard.
//
// Bounded by r.TxTimeout via r.transactionConfigurers() (review F8): this
// method previously called session.Run with no configurers at all, so a
// hung read had no deadline on either backend, unlike RunCypher/RunCypherGroup
// below, which already pass r.transactionConfigurers() through. On NornicDB
// that reused the SAME ESHU_CANONICAL_WRITE_TIMEOUT ceiling every other
// reducer graph write already carries (reducerTransactionTimeout,
// nornicDBCanonicalWriteTimeout; default 30s), rather than adding a new
// probe-specific knob: a hung probe blocking the retract while holding its
// partition lease is exactly the failure class that ceiling already exists to
// bound, and every consumer of this shared read primitive (both
// node.Checker and the rationale probe guard) benefits identically.
// On plain Neo4j r.TxTimeout carries ESHU_CANONICAL_WRITE_TIMEOUT when an
// operator sets it, else the 300s default (reducerTransactionTimeout, issue
// #7471); only an explicit non-positive duration leaves it 0 and this probe
// unbounded, matching every other graph read/write on that backend.
func (r neo4jSessionRunner) QueryCypherExists(ctx context.Context, cypher string, params map[string]any) (bool, error) {
	if r.Driver == nil {
		return false, fmt.Errorf("neo4j driver is required")
	}

	// AccessModeWrite for a read-only statement is deliberate, and it is a
	// correctness choice rather than a copy-paste slip. Both callers of this
	// primitive read in order to decide whether to mutate: the rationale probe
	// guard skips a DELETE when this returns false, and node.Checker
	// gates a write on whether a node already exists. Neither session shares a
	// BookmarkManager with the write session that follows it, so on a routed
	// Neo4j deployment an AccessModeRead session can be served by a lagging
	// follower and report zero rows for edges already committed on the leader.
	// For the probe guard that lands on the one outcome the whole design is
	// built to avoid -- a skipped delete leaving stale edges behind, with the
	// counter recording an ordinary `skipped` because it cannot tell a correct
	// skip from a wrong one. Write mode keeps the read on the leader, which
	// costs a little leader load and buys read-your-writes. Single-node
	// NornicDB is unaffected either way, which is exactly why the backend proof
	// on that image could not have surfaced this.
	//
	// On today's tree the leader-load half of that trade is theoretical:
	// node.NewChecker has no production call site (only the type in
	// storage/cypher and the interface in internal/reducer, whose own doc says
	// the code-call handler no longer uses it), so the probe guard is the sole
	// live consumer. That matters if the checker is ever revived, because its
	// statement is an unlabeled all-node scan with an OR -- decide then whether
	// it wants leader routing, rather than inheriting this choice by accident.
	session := r.Driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeWrite,
		DatabaseName: r.DatabaseName,
	})
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, cypher, params, r.transactionConfigurers()...)
	if err != nil {
		return false, err
	}
	hasNext := result.Next(ctx)
	if err := result.Err(); err != nil {
		return false, err
	}
	return hasNext, nil
}

// Run executes a read-only Cypher query and returns row maps. This implements
// querycontract.GraphQuery for reducer-local graph lookups.
func (r neo4jSessionRunner) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	if r.Driver == nil {
		return nil, fmt.Errorf("neo4j driver is required")
	}

	session := r.Driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeRead,
		DatabaseName: r.DatabaseName,
	})
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, cypher, params, r.transactionConfigurers()...)
	if err != nil {
		return nil, err
	}
	records, err := result.Collect(ctx)
	if err != nil {
		return nil, err
	}

	rows := make([]map[string]any, 0, len(records))
	for _, record := range records {
		row := make(map[string]any, len(record.Keys))
		for i, key := range record.Keys {
			row[key] = record.Values[i]
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// RunSingle executes a read-only Cypher query and returns the first row.
func (r neo4jSessionRunner) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := r.Run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return rows[0], nil
}

// reducerNeo4jDriverCloser wraps driver close with a timeout.
type reducerNeo4jDriverCloser struct {
	Driver neo4jdriver.DriverWithContext
	// captureSession surfaces a stashed streaming failure at shutdown. It
	// is nil unless differential capture opened a session; records already
	// stream to disk as statements execute, so Close never replays them.
	captureSession *capture.Session
}

func (c reducerNeo4jDriverCloser) Close() error {
	var sessionErr error
	if c.captureSession != nil {
		sessionErr = c.captureSession.Close()
	}
	if c.Driver == nil {
		return sessionErr
	}
	closeCtx, cancel := context.WithTimeout(context.Background(), reducerNeo4jCloseTimeout)
	defer cancel()
	return errors.Join(sessionErr, c.Driver.Close(closeCtx))
}

// applyReducerCapture decorates the reducer's wrappable graph seams: the
// canonical write chain above its retry seam (logical statements, so a
// transient retry never re-records) and the query read facet. The
// existence-probe facet (node.CypherReader) and the materializer
// chain below its own retry seam are covered separately: the probe facet
// has no capture-shaped method, and the materializer adapter is wrapped
// inside newReducerCypherExecutor. A nil session returns both seams
// unchanged.
func applyReducerCapture(session *capture.Session, exec sourcecypher.Executor, reader querycontract.GraphQuery) (sourcecypher.Executor, querycontract.GraphQuery) {
	return session.Writer(exec), session.ReaderIfConfigured(reader)
}

// openReducerNeo4jAdapters opens a Neo4j driver and returns the executor
// adapters needed by the reducer: one for EdgeWriter (sourcecypher.Executor),
// one for WorkloadMaterializer (reducer.CypherExecutor), and one for
// pre-flight canonical node checks (node.CypherReader). Both
// executor adapters hold a persistent *sourcecypher.RetryingExecutor built
// once here (#5048) rather than a fresh one per call (the removed
// executeReducerCypherWithRetry); instruments is wired onto both so
// Neo4jDeadlockRetries is actually recorded -- the per-call construction
// this replaces omitted it entirely.
func openReducerNeo4jAdapters(
	parent context.Context,
	getenv func(string) string,
	instruments *telemetry.Instruments,
) (sourcecypher.Executor, reducer.CypherExecutor, node.CypherReader, querycontract.GraphQuery, io.Closer, error) {
	graphBackend, err := runtimecfg.LoadGraphBackend(getenv)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	// Differential capture (#6782 slice 3) opens before any datastore so a
	// half-configured capture fails closed with nothing to leak: the flag
	// without a directory errors here instead of running uncaptured.
	captureSession, err := capture.Open(getenv, "reducer")
	if err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("open differential capture: %w", err)
	}
	driver, cfg, err := runtimecfg.OpenNeo4jDriver(parent, getenv)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}

	warnUnboundedNeo4jWriteTimeout(slog.Default(), graphBackend, getenv)
	runner := neo4jSessionRunner{
		Driver:       driver,
		DatabaseName: cfg.DatabaseName,
		TxTimeout:    reducerTransactionTimeout(graphBackend, getenv),
	}

	canonicalExec, graphReader := applyReducerCapture(captureSession, newReducerNeo4jExecutor(runner, instruments), runner)
	return canonicalExec,
		newReducerCypherExecutor(runner, instruments, captureSession),
		runner,
		graphReader,
		reducerNeo4jDriverCloser{Driver: driver, captureSession: captureSession},
		nil
}

// reducerTransactionTimeout returns the server-side transaction timeout for graph writes.
// NornicDB keeps its ESHU_CANONICAL_WRITE_TIMEOUT default; Neo4j falls back
// to its 300s default (issue #7471) unless the variable is explicitly configured.
func reducerTransactionTimeout(graphBackend runtimecfg.GraphBackend, getenv func(string) string) time.Duration {
	if graphBackend == runtimecfg.GraphBackendNornicDB {
		return nornicDBCanonicalWriteTimeout(getenv)
	}
	return neo4jCanonicalWriteTimeout(getenv)
}

func semanticEntityExecutorForGraphBackend(
	rawExecutor sourcecypher.Executor,
	graphBackend runtimecfg.GraphBackend,
	writeTimeout time.Duration,
	nornicDBGroupedWrites bool,
) sourcecypher.Executor {
	if graphBackend == runtimecfg.GraphBackendNornicDB {
		bounded := sourcecypher.TimeoutExecutor{
			Inner:       rawExecutor,
			Timeout:     writeTimeout,
			TimeoutHint: canonicalWriteTimeoutEnv,
		}
		if nornicDBGroupedWrites {
			return bounded
		}
		return sourcecypher.ExecuteOnlyExecutor{Inner: nornicDBSemanticObservedExecutor{inner: bounded}}
	}
	return boundNeo4jWrites(rawExecutor, writeTimeout)
}

// semanticEntityWriterForGraphBackend builds the backend-tuned semantic
// writer and arms its per-group generation fence (#8628) with check in both
// branches: production passes postgres.NewGenerationFreshnessCheck, so a run
// superseded after the handler's pre-write probe still aborts between groups
// instead of landing stale rows. A nil check keeps the legacy unfenced path.
func semanticEntityWriterForGraphBackend(
	executor sourcecypher.Executor,
	batchSize int,
	graphBackend runtimecfg.GraphBackend,
	getenv func(string) string,
	check reducer.GenerationFreshnessCheck,
) (*entity.SemanticEntityWriter, error) {
	// Neo4j runs canonical-node ownership with legacy template order
	// (#10110): the legacy writer MERGEd canonical-owned Function nodes and
	// re-stamped them parser/semantic-entities, so the canonical retract
	// (evidence_source = 'projector/canonical') skipped the stale node after
	// a re-key and the phantom survived with its CALLS edge. Enrichment by
	// uid keeps the canonical stamp; Variable/Module stay semantic-owned on
	// the MATCH-File-first templates.
	writer := entity.NewSemanticEntityWriterWithCanonicalNodeRowsLegacyOrder(executor, batchSize).WithGenerationCheck(check)
	if graphBackend == runtimecfg.GraphBackendNornicDB {
		// NornicDB's batch executor is template-sensitive: putting MATCH before
		// MERGE is indexed but misses the generalized UNWIND/MERGE hot path.
		// Use merge-first explicit row templates, but let source-local canonical
		// projection retain ownership of File CONTAINS edges for canonical entity
		// labels. That avoids repeated relationship-existence checks as the graph
		// grows while still preserving Module's semantic-owned uid nodes.
		writer = entity.NewSemanticEntityWriterWithCanonicalNodeRows(executor, batchSize).
			WithLabelScopedRetract().
			WithGenerationCheck(check)
		labelBatchSizes, err := nornicDBSemanticEntityLabelBatchSizes(getenv, effectiveNeo4jBatchSize(batchSize))
		if err != nil {
			return nil, err
		}
		for label, size := range labelBatchSizes {
			writer = writer.WithEntityLabelBatchSize(label, size)
		}
	}
	return writer, nil
}

func nornicDBCanonicalWriteTimeout(getenv func(string) string) time.Duration {
	raw := strings.TrimSpace(getenv(canonicalWriteTimeoutEnv))
	if raw == "" {
		return defaultNornicDBCanonicalWriteTimeout
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil || parsed <= 0 {
		return defaultNornicDBCanonicalWriteTimeout
	}
	return parsed
}

func nornicDBCanonicalGroupedWrites(getenv func(string) string) (bool, error) {
	raw := strings.TrimSpace(getenv(nornicDBCanonicalGroupedWritesEnv))
	if raw == "" {
		return false, nil
	}
	enabled, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("parse %s=%q: %w", nornicDBCanonicalGroupedWritesEnv, raw, err)
	}
	return enabled, nil
}

func neo4jBatchSize(getenv func(string) string) int {
	raw := strings.TrimSpace(getenv("ESHU_NEO4J_BATCH_SIZE"))
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func effectiveNeo4jBatchSize(batchSize int) int {
	if batchSize <= 0 {
		return sourcecypher.DefaultBatchSize
	}
	return batchSize
}

func defaultNornicDBSemanticEntityLabelBatchSizes(batchSize int) map[string]int {
	return map[string]int{
		// Full-corpus timing showed small Annotation and TypeAlias batches can
		// consume most of the bounded NornicDB write budget, so keep them below
		// the broader semantic default until the backend path is faster.
		"Annotation": minPositiveInt(batchSize, 5),
		"Function":   minPositiveInt(batchSize, 10),
		"Variable":   minPositiveInt(batchSize, 10),
		// Module rows can carry declaration-merge metadata, and the self-repo
		// dogfood run showed the 45-row statement exceeds NornicDB's bounded
		// semantic write timeout. Keep this family narrow by default.
		"Module": minPositiveInt(batchSize, 10),
		// Rust impl blocks carry trait/receiver context; the self-repo run
		// showed the 103-row family needs the same narrow default.
		"ImplBlock":      minPositiveInt(batchSize, 10),
		"TypeAlias":      minPositiveInt(batchSize, 5),
		"TypeAnnotation": minPositiveInt(batchSize, 50),
	}
}

func nornicDBSemanticEntityLabelBatchSizes(getenv func(string) string, batchSize int) (map[string]int, error) {
	labelBatchSizes := defaultNornicDBSemanticEntityLabelBatchSizes(batchSize)
	raw := strings.TrimSpace(getenv(nornicDBSemanticEntityLabelBatchEnv))
	if raw == "" {
		return labelBatchSizes, nil
	}
	for _, entry := range strings.Split(raw, ",") {
		parts := strings.Split(strings.TrimSpace(entry), "=")
		if len(parts) != 2 {
			return nil, fmt.Errorf("parse %s=%q: entries must be Label=size", nornicDBSemanticEntityLabelBatchEnv, raw)
		}
		label := strings.TrimSpace(parts[0])
		if label == "" {
			return nil, fmt.Errorf("parse %s=%q: label must be non-empty", nornicDBSemanticEntityLabelBatchEnv, raw)
		}
		size, err := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err != nil || size <= 0 {
			return nil, fmt.Errorf("parse %s=%q: label %q must have a positive integer size", nornicDBSemanticEntityLabelBatchEnv, raw, label)
		}
		labelBatchSizes[label] = minPositiveInt(batchSize, size)
	}
	return labelBatchSizes, nil
}

func minPositiveInt(left, right int) int {
	if left <= 0 {
		return right
	}
	if right <= 0 {
		return left
	}
	if left < right {
		return left
	}
	return right
}
