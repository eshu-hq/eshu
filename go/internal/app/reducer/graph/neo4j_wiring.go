// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/graph/readport"

	"github.com/eshu-hq/eshu/go/internal/reducer/engine"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/semantic/entity"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	reducerNeo4jCloseTimeout = 10 * time.Second
	// CanonicalWriteTimeoutEnv names the environment variable overriding the
	// Neo4j canonical write transaction timeout.
	CanonicalWriteTimeoutEnv = "ESHU_CANONICAL_WRITE_TIMEOUT"
)

// Neo4jSessionRunner wraps a Neo4j driver into the cypherRunner interface,
// opening a write session per call.
type Neo4jSessionRunner struct {
	Driver       neo4jdriver.DriverWithContext
	DatabaseName string
	TxTimeout    time.Duration
}

// RunCypher executes a single write Cypher statement in a Neo4j write session
// and reports Bolt summary write counters.
func (r Neo4jSessionRunner) RunCypher(ctx context.Context, cypher string, params map[string]any) error {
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
func (r Neo4jSessionRunner) RunCypherGroup(ctx context.Context, stmts []sourcecypher.Statement) error {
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

func (r Neo4jSessionRunner) transactionConfigurers() []func(*neo4jdriver.TransactionConfig) {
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
func (r Neo4jSessionRunner) QueryCypherExists(ctx context.Context, cypher string, params map[string]any) (bool, error) {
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
// readport.GraphQuery for reducer-local graph lookups.
func (r Neo4jSessionRunner) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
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
func (r Neo4jSessionRunner) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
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
}

func (c reducerNeo4jDriverCloser) Close() error {
	if c.Driver == nil {
		return nil
	}
	closeCtx, cancel := context.WithTimeout(context.Background(), reducerNeo4jCloseTimeout)
	defer cancel()
	return c.Driver.Close(closeCtx)
}

// OpenNeo4jAdapters opens a Neo4j driver and returns the executor
// adapters needed by the reducer: one for EdgeWriter (sourcecypher.Executor),
// one for WorkloadMaterializer (contractwrite.Executor), and one for
// pre-flight canonical node checks (node.CypherReader). Both
// executor adapters hold a persistent *cypherretry.RetryingExecutor built
// once here (#5048) rather than a fresh one per call (the removed
// executeReducerCypherWithRetry); instruments is wired onto both so
// Neo4jDeadlockRetries is actually recorded -- the per-call construction
// this replaces omitted it entirely.
func OpenNeo4jAdapters(
	parent context.Context,
	getenv func(string) string,
	instruments *telemetry.Instruments,
) (sourcecypher.Executor, contractwrite.Executor, node.CypherReader, readport.GraphQuery, io.Closer, error) {
	graphBackend, err := runtimecfg.LoadGraphBackend(getenv)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	driver, cfg, err := runtimecfg.OpenNeo4jDriver(parent, getenv)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}

	warnUnboundedNeo4jWriteTimeout(slog.Default(), graphBackend, getenv)
	runner := Neo4jSessionRunner{
		Driver:       driver,
		DatabaseName: cfg.DatabaseName,
		TxTimeout:    TransactionTimeout(getenv),
	}

	return NewReducerNeo4jExecutor(runner, instruments),
		NewReducerCypherExecutor(runner, instruments),
		runner,
		runner,
		reducerNeo4jDriverCloser{Driver: driver},
		nil
}

// TransactionTimeout returns the server-side transaction timeout for
// Neo4j graph writes, falling back to the 300s default (issue #7471) unless
// ESHU_CANONICAL_WRITE_TIMEOUT is explicitly configured.
func TransactionTimeout(getenv func(string) string) time.Duration {
	return neo4jCanonicalWriteTimeout(getenv)
}

func semanticEntityExecutorForGraphBackend(
	rawExecutor sourcecypher.Executor,
	writeTimeout time.Duration,
) sourcecypher.Executor {
	return boundNeo4jWrites(rawExecutor, writeTimeout)
}

// SemanticEntityWriterForBackend builds the Neo4j semantic writer and
// arms its per-group generation fence (#8628) with check: production passes
// postgres.NewGenerationFreshnessCheck, so a run superseded after the
// handler's pre-write probe still aborts between groups instead of landing
// stale rows. A nil check keeps the legacy unfenced path.
func SemanticEntityWriterForBackend(
	executor sourcecypher.Executor,
	batchSize int,
	check engine.GenerationFreshnessCheck,
) (*entity.SemanticEntityWriter, error) {
	// Neo4j runs canonical-node ownership with legacy template order
	// (#10110): the legacy writer MERGEd canonical-owned Function nodes and
	// re-stamped them parser/semantic-entities, so the canonical retract
	// (evidence_source = 'projector/canonical') skipped the stale node after
	// a re-key and the phantom survived with its CALLS edge. Enrichment by
	// uid keeps the canonical stamp; Variable/Module stay semantic-owned on
	// the MATCH-File-first templates.
	return entity.NewSemanticEntityWriterWithCanonicalNodeRowsLegacyOrder(executor, batchSize).WithGenerationCheck(check), nil
}

// Neo4jBatchSize parses ESHU_NEO4J_BATCH_SIZE from getenv, returning 0 when
// unset or non-positive.
func Neo4jBatchSize(getenv func(string) string) int {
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
