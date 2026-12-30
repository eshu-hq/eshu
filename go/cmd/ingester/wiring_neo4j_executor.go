// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	phasegroup "github.com/eshu-hq/eshu/go/internal/storage/cypher/phase/group"
	cyphercypherreconcile "github.com/eshu-hq/eshu/go/internal/storage/cypher/reconciliation"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type ingesterNeo4jExecutor struct {
	Driver                 neo4jdriver.DriverWithContext
	DatabaseName           string
	TxTimeout              time.Duration
	ProfileGroupStatements bool
	Logger                 *slog.Logger
	Instruments            *telemetry.Instruments
}

func (e ingesterNeo4jExecutor) Execute(ctx context.Context, statement sourcecypher.Statement) error {
	if e.Driver == nil {
		return fmt.Errorf("neo4j driver is required")
	}

	session := e.Driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeWrite,
		DatabaseName: e.DatabaseName,
	})
	defer func() {
		_ = session.Close(ctx)
	}()

	result, err := session.Run(ctx, statement.Cypher, statement.Parameters, e.transactionConfigurers()...)
	if err != nil {
		return err
	}
	retirement := sourcecypher.CollectRetirementReport(ctx, statement.Cypher, result)
	summary, err := result.Consume(ctx)
	if err == nil {
		cyphercypherreconcile.RecordReconciliationDriftRetractions(
			ctx,
			e.Instruments,
			statement,
			int64(summary.Counters().NodesDeleted()),
			int64(summary.Counters().RelationshipsDeleted()),
		)
		// Mirror cmd/projector/neo4j_executor.go: the in-process projector's
		// canonical writer reads these to report path-conflict Repository
		// retirements (#7324), and differential capture joins on them.
		sourcecypher.ReportRetirementWriteCounts(ctx, statement.Cypher, statement.Parameters, sourcecypher.WriteCountersFromSummary(summary.Counters()), retirement)
	}
	return err
}

func (e ingesterNeo4jExecutor) ExecuteGroup(ctx context.Context, stmts []sourcecypher.Statement) error {
	if e.Driver == nil {
		return fmt.Errorf("neo4j driver is required")
	}
	if len(stmts) == 0 {
		return nil
	}

	session := e.Driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeWrite,
		DatabaseName: e.DatabaseName,
	})
	defer func() {
		_ = session.Close(ctx)
	}()

	rawCounts, err := session.ExecuteWrite(ctx, func(tx neo4jdriver.ManagedTransaction) (any, error) {
		counts := make([]cyphercypherreconcile.StatementRetractionCounts, 0, len(stmts))
		err := phasegroup.ExecuteProfiledStatementGroup(ctx, stmts, func(ctx context.Context, stmt sourcecypher.Statement) error {
			result, runErr := tx.Run(ctx, stmt.Cypher, stmt.Parameters)
			if runErr != nil {
				return runErr
			}
			retirement := sourcecypher.CollectRetirementReport(ctx, stmt.Cypher, result)
			summary, consumeErr := result.Consume(ctx)
			if consumeErr != nil {
				return consumeErr
			}
			counts = append(counts, ingesterStatementRetractionCounts(stmt, summary))
			// Reported inside the transaction function, as the projector does:
			// a driver retry re-runs and re-reports, and the last report wins.
			sourcecypher.ReportRetirementWriteCounts(ctx, stmt.Cypher, stmt.Parameters, sourcecypher.WriteCountersFromSummary(summary.Counters()), retirement)
			return nil
		}, e.ProfileGroupStatements, nil)
		if err != nil {
			return nil, err
		}
		return counts, nil
	}, e.transactionConfigurers()...)
	if err != nil {
		return err
	}
	if counts, ok := rawCounts.([]cyphercypherreconcile.StatementRetractionCounts); ok {
		cyphercypherreconcile.RecordReconciliationDriftRetractionCounts(ctx, e.Instruments, counts)
	}
	return nil
}

func ingesterStatementRetractionCounts(
	statement sourcecypher.Statement,
	summary neo4jdriver.ResultSummary,
) cyphercypherreconcile.StatementRetractionCounts {
	counters := summary.Counters()
	return cyphercypherreconcile.StatementRetractionCounts{
		Statement:            statement,
		NodesDeleted:         int64(counters.NodesDeleted()),
		RelationshipsDeleted: int64(counters.RelationshipsDeleted()),
	}
}

// ExecuteProbe implements sourcecypher.ProbeExecutor (#6852): it runs stmt as
// a read-only existence check and reports whether it matched at least one
// row. AccessModeWrite for a read-only statement is deliberate, mirroring
// go/internal/app/reducer/graph/neo4j_wiring.go's QueryCypherExists: the probe guards a
// following DELETE decision, so it must observe the same leader-routed graph
// state a write session would rather than risk a lagging-follower false
// negative on a routed deployment.
func (e ingesterNeo4jExecutor) ExecuteProbe(ctx context.Context, stmt sourcecypher.Statement) (bool, error) {
	if e.Driver == nil {
		return false, fmt.Errorf("neo4j driver is required")
	}

	session := e.Driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeWrite,
		DatabaseName: e.DatabaseName,
	})
	defer func() {
		_ = session.Close(ctx)
	}()

	result, err := session.Run(ctx, stmt.Cypher, stmt.Parameters, e.transactionConfigurers()...)
	if err != nil {
		return false, err
	}
	hasNext := result.Next(ctx)
	if err := result.Err(); err != nil {
		return false, err
	}
	return hasNext, nil
}

// ExecuteCountProbe implements sourcecypher.CountProbeExecutor (#8657): it
// runs stmt (a read-only COUNT query) and reports its count, with the same
// leader-routed AccessModeWrite session as ExecuteProbe above. Integer
// conversion is the shared sourcecypher.CountProbeIntValue.
func (e ingesterNeo4jExecutor) ExecuteCountProbe(ctx context.Context, stmt sourcecypher.Statement) (int64, error) {
	if e.Driver == nil {
		return 0, fmt.Errorf("neo4j driver is required")
	}

	session := e.Driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeWrite,
		DatabaseName: e.DatabaseName,
	})
	defer func() {
		_ = session.Close(ctx)
	}()

	result, err := session.Run(ctx, stmt.Cypher, stmt.Parameters, e.transactionConfigurers()...)
	if err != nil {
		return 0, err
	}
	if !result.Next(ctx) {
		if err := result.Err(); err != nil {
			return 0, err
		}
		return 0, fmt.Errorf("count probe returned no rows")
	}
	record := result.Record()
	if len(record.Values) == 0 {
		return 0, fmt.Errorf("count probe returned a row with no columns")
	}
	count, ok := sourcecypher.CountProbeIntValue(record.Values[0])
	if !ok {
		return 0, fmt.Errorf("count probe first column has unexpected type %T", record.Values[0])
	}
	if err := result.Err(); err != nil {
		return 0, err
	}
	return count, nil
}

func (e ingesterNeo4jExecutor) transactionConfigurers() []func(*neo4jdriver.TransactionConfig) {
	if e.TxTimeout <= 0 {
		return nil
	}
	return []func(*neo4jdriver.TransactionConfig){neo4jdriver.WithTxTimeout(e.TxTimeout)}
}

// canonicalTransactionTimeout returns the server-side transaction timeout for
// Neo4j graph writes, falling back to the 300s default (issue #7471) unless
// ESHU_CANONICAL_WRITE_TIMEOUT is explicitly configured.
func canonicalTransactionTimeout(getenv func(string) string) time.Duration {
	return neo4jCanonicalWriteTimeout(getenv)
}

func neo4jProfileGroupStatements(getenv func(string) string) (bool, error) {
	raw := strings.TrimSpace(getenv("ESHU_NEO4J_PROFILE_GROUP_STATEMENTS"))
	if raw == "" {
		return false, nil
	}
	enabled, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("parse ESHU_NEO4J_PROFILE_GROUP_STATEMENTS=%q: %w", raw, err)
	}
	return enabled, nil
}

type ingesterNeo4jDriverCloser struct {
	Driver neo4jdriver.DriverWithContext
}

func (c ingesterNeo4jDriverCloser) Close() error {
	return closeIngesterNeo4jDriver(c.Driver)
}

func closeIngesterNeo4jDriver(driver neo4jdriver.DriverWithContext) error {
	if driver == nil {
		return nil
	}

	closeCtx, cancel := context.WithTimeout(context.Background(), ingesterConnectionTimeout)
	defer cancel()
	return driver.Close(closeCtx)
}
