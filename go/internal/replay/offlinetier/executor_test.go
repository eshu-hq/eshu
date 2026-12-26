// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package offlinetier_test

import (
	"context"
	"fmt"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// liveExecutor adapts a Neo4j Bolt driver to the storage/cypher.Executor and
// storage/cypher.GroupExecutor seams plus graph.CypherExecutor (schema DDL) and
// read helpers for graph-truth read-back. Nothing here is a fake — every call
// runs real Cypher over a real Neo4j session.
type liveExecutor struct {
	driver          neo4jdriver.DriverWithContext
	database        string
	bookmarkManager neo4jdriver.BookmarkManager
}

func newLiveExecutor(driver neo4jdriver.DriverWithContext, database string) liveExecutor {
	return liveExecutor{
		driver:          driver,
		database:        database,
		bookmarkManager: neo4jdriver.NewBookmarkManager(neo4jdriver.BookmarkManagerConfig{}),
	}
}

func (e liveExecutor) sessionConfig(accessMode neo4jdriver.AccessMode) neo4jdriver.SessionConfig {
	return neo4jdriver.SessionConfig{
		AccessMode:      accessMode,
		DatabaseName:    e.database,
		BookmarkManager: e.bookmarkManager,
	}
}

// Execute runs one write statement in its own auto-commit session.
func (e liveExecutor) Execute(ctx context.Context, stmt cypher.Statement) error {
	session := e.driver.NewSession(ctx, e.sessionConfig(neo4jdriver.AccessModeWrite))
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, stmt.Cypher, stmt.Parameters)
	if err != nil {
		return fmt.Errorf("execute write: %w", err)
	}
	if _, err := result.Consume(ctx); err != nil {
		return fmt.Errorf("consume write: %w", err)
	}
	return nil
}

// ExecuteGroup runs a batch of statements in a single managed write transaction.
// The canonical node writer routes through this path, so the directory edge
// phase MATCHes the directory nodes MERGE'd earlier in the same group.
func (e liveExecutor) ExecuteGroup(ctx context.Context, stmts []cypher.Statement) error {
	if len(stmts) == 0 {
		return nil
	}
	session := e.driver.NewSession(ctx, e.sessionConfig(neo4jdriver.AccessModeWrite))
	defer func() { _ = session.Close(ctx) }()

	_, err := session.ExecuteWrite(ctx, func(tx neo4jdriver.ManagedTransaction) (any, error) {
		for _, stmt := range stmts {
			result, runErr := tx.Run(ctx, stmt.Cypher, stmt.Parameters)
			if runErr != nil {
				return nil, runErr
			}
			if _, consumeErr := result.Consume(ctx); consumeErr != nil {
				return nil, consumeErr
			}
		}
		return nil, nil
	})
	if err != nil {
		return fmt.Errorf("execute write group: %w", err)
	}
	return nil
}

// ExecuteCountedWrite satisfies cypher.CountedWriteExecutor for the offline
// tier (#10938): run the mutating statement and report its MatchedCountColumn
// value, failing closed unless exactly one row reports the column — the same
// strictness as the production runner.
func (e liveExecutor) ExecuteCountedWrite(ctx context.Context, stmt cypher.Statement) (int64, error) {
	counts, err := e.ExecuteCountedWriteGroup(ctx, []cypher.Statement{stmt})
	if err != nil {
		return 0, err
	}
	return counts[0], nil
}

// ExecuteCountedWriteGroup satisfies cypher.CountedWriteGroupExecutor for the
// offline tier (#10938): one managed write transaction reporting one matched
// count per statement, aligned with stmts.
func (e liveExecutor) ExecuteCountedWriteGroup(ctx context.Context, stmts []cypher.Statement) ([]int64, error) {
	if len(stmts) == 0 {
		return nil, nil
	}
	session := e.driver.NewSession(ctx, e.sessionConfig(neo4jdriver.AccessModeWrite))
	defer func() { _ = session.Close(ctx) }()

	rawCounts, err := session.ExecuteWrite(ctx, func(tx neo4jdriver.ManagedTransaction) (any, error) {
		counts := make([]int64, 0, len(stmts))
		for _, stmt := range stmts {
			result, runErr := tx.Run(ctx, stmt.Cypher, stmt.Parameters)
			if runErr != nil {
				return nil, runErr
			}
			count, collectErr := collectTierMatchedCount(ctx, result)
			if collectErr != nil {
				return nil, collectErr
			}
			if _, consumeErr := result.Consume(ctx); consumeErr != nil {
				return nil, consumeErr
			}
			counts = append(counts, count)
		}
		return counts, nil
	})
	if err != nil {
		return nil, fmt.Errorf("execute counted write group: %w", err)
	}
	counts, ok := rawCounts.([]int64)
	if !ok {
		return nil, fmt.Errorf("counted write group returned an unexpected count shape")
	}
	return counts, cypher.CountedWriteCounts(stmts, counts)
}

// collectTierMatchedCount drains one counted write statement's RETURN rows
// and returns its MatchedCountColumn value (#10938). A `RETURN count(...)`
// template yields exactly one row on both supported backends; zero rows or
// more than one fails the batch closed.
func collectTierMatchedCount(ctx context.Context, result neo4jdriver.ResultWithContext) (int64, error) {
	var count int64
	rows := 0
	for result.Next(ctx) {
		record := result.Record()
		if record == nil {
			continue
		}
		value, found := record.Get(cypher.MatchedCountColumn)
		if !found {
			return 0, fmt.Errorf("counted write statement did not return %q", cypher.MatchedCountColumn)
		}
		n, ok := cypher.CountProbeIntValue(value)
		if !ok {
			return 0, fmt.Errorf("counted write statement returned a non-integer %q value", cypher.MatchedCountColumn)
		}
		count = n
		rows++
	}
	if err := result.Err(); err != nil {
		return 0, err
	}
	if rows != 1 {
		return 0, fmt.Errorf("counted write statement returned %d rows, want exactly 1", rows)
	}
	return count, nil
}

// ExecuteProbe implements cypher.ProbeExecutor (#6852): it runs stmt as
// a read-only existence check in a write session so the probe observes the
// latest committed graph state.
func (e liveExecutor) ExecuteProbe(ctx context.Context, stmt cypher.Statement) (bool, error) {
	session := e.driver.NewSession(ctx, e.sessionConfig(neo4jdriver.AccessModeWrite))
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, stmt.Cypher, stmt.Parameters)
	if err != nil {
		return false, fmt.Errorf("execute probe: %w", err)
	}
	hasNext := result.Next(ctx)
	if err := result.Err(); err != nil {
		return false, fmt.Errorf("iterate probe: %w", err)
	}
	return hasNext, nil
}

// ExecuteCypher satisfies graph.CypherExecutor so EnsureSchemaWithBackendStrict
// can apply the real Neo4j schema DDL through the same driver.
func (e liveExecutor) ExecuteCypher(ctx context.Context, stmt graph.CypherStatement) error {
	return e.Execute(ctx, cypher.Statement{Cypher: stmt.Cypher, Parameters: stmt.Parameters})
}

// Run executes a read query and returns its rows, satisfying
// cypher.OrphanSweepReader so liveExecutor can double as EdgeWriter.Reader for
// the shell-exec orphan-cleanup retract's S1/S2 anti-join reads.
func (e liveExecutor) Run(ctx context.Context, cypherText string, params map[string]any) ([]map[string]any, error) {
	session := e.driver.NewSession(ctx, e.sessionConfig(neo4jdriver.AccessModeRead))
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, cypherText, params)
	if err != nil {
		return nil, fmt.Errorf("run read query: %w", err)
	}
	records, err := result.Collect(ctx)
	if err != nil {
		return nil, fmt.Errorf("collect read query: %w", err)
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

// count runs a single-row COUNT query and returns the int64 value.
func (e liveExecutor) count(ctx context.Context, cypherText string, params map[string]any) (int64, error) {
	session := e.driver.NewSession(ctx, e.sessionConfig(neo4jdriver.AccessModeRead))
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, cypherText, params)
	if err != nil {
		return 0, fmt.Errorf("run count query: %w", err)
	}
	record, err := result.Single(ctx)
	if err != nil {
		return 0, fmt.Errorf("collect count query: %w", err)
	}
	value, ok := record.Values[0].(int64)
	if !ok {
		return 0, fmt.Errorf("count value is not int64: %T", record.Values[0])
	}
	return value, nil
}
