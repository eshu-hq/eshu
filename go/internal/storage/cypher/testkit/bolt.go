// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testkit

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// BoltRetractRunner wraps a Neo4j driver for live Bolt integration tests.
type BoltRetractRunner struct {
	Driver       neo4jdriver.DriverWithContext
	DatabaseName string
}

// Close closes the underlying Neo4j driver.
func (r *BoltRetractRunner) Close(ctx context.Context) {
	_ = r.Driver.Close(ctx)
}

// RunCypherGroup executes a single statement inside an ExecuteWrite transaction.
func (r *BoltRetractRunner) RunCypherGroup(ctx context.Context, stmt sourcecypher.Statement) error {
	if r.Driver == nil {
		return fmt.Errorf("neo4j driver is required")
	}
	session := r.Driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeWrite,
		DatabaseName: r.DatabaseName,
	})
	defer func() { _ = session.Close(ctx) }()

	_, err := session.ExecuteWrite(ctx, func(tx neo4jdriver.ManagedTransaction) (any, error) {
		result, runErr := tx.Run(ctx, stmt.Cypher, stmt.Parameters)
		if runErr != nil {
			return nil, runErr
		}
		if _, consumeErr := result.Consume(ctx); consumeErr != nil {
			return nil, consumeErr
		}
		return nil, nil
	})
	return err
}

// RunCypherSingle executes a single statement via session.Run (autocommit).
func (r *BoltRetractRunner) RunCypherSingle(ctx context.Context, stmt sourcecypher.Statement) error {
	if r.Driver == nil {
		return fmt.Errorf("neo4j driver is required")
	}
	session := r.Driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeWrite,
		DatabaseName: r.DatabaseName,
	})
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, stmt.Cypher, stmt.Parameters)
	if err != nil {
		return err
	}
	_, err = result.Consume(ctx)
	return err
}

// RunCypher runs a read query and returns collected rows as []map[string]any.
func (r *BoltRetractRunner) RunCypher(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	if r.Driver == nil {
		return nil, fmt.Errorf("neo4j driver is required")
	}
	session := r.Driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeRead,
		DatabaseName: r.DatabaseName,
	})
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, cypher, params)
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

// BoltExecutor adapts BoltRetractRunner to cypher.Executor and GroupExecutor.
type BoltExecutor struct {
	Runner *BoltRetractRunner
}

// Execute executes stmt via autocommit session.Run.
func (e *BoltExecutor) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
	return e.Runner.RunCypherSingle(ctx, stmt)
}

// ExecuteGroup executes each statement via ExecuteWrite.
func (e *BoltExecutor) ExecuteGroup(ctx context.Context, stmts []sourcecypher.Statement) error {
	for _, stmt := range stmts {
		if err := e.Runner.RunCypherGroup(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// OpenBoltRunner connects to ESHU_CYPHER_BOLT_DSN or skips the test when unset.
func OpenBoltRunner(tb testing.TB) *BoltRetractRunner {
	tb.Helper()

	dsn := strings.TrimSpace(os.Getenv("ESHU_CYPHER_BOLT_DSN"))
	if dsn == "" {
		tb.Skip("ESHU_CYPHER_BOLT_DSN not set; skipping bolt integration test")
	}
	database := strings.TrimSpace(os.Getenv("ESHU_CYPHER_BOLT_DATABASE"))
	if database == "" {
		database = "neo4j"
	}
	auth := neo4jdriver.NoAuth()
	if user := strings.TrimSpace(os.Getenv("ESHU_CYPHER_BOLT_USER")); user != "" {
		auth = neo4jdriver.BasicAuth(user, os.Getenv("ESHU_CYPHER_BOLT_PASSWORD"), "")
	}
	driver, err := neo4jdriver.NewDriverWithContext(dsn, auth)
	if err != nil {
		tb.Fatalf("open bolt driver %q: %v", dsn, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := driver.VerifyConnectivity(ctx); err != nil {
		_ = driver.Close(ctx)
		tb.Fatalf("verify bolt connectivity %q: %v", dsn, err)
	}
	return &BoltRetractRunner{Driver: driver, DatabaseName: database}
}

// BoltWriteStatement executes a Cypher write statement through ExecuteWrite.
func BoltWriteStatement(ctx context.Context, runner *BoltRetractRunner, cypher string, params map[string]any) error {
	return runner.RunCypherGroup(ctx, sourcecypher.Statement{Cypher: cypher, Parameters: params})
}

// BoltCount runs a read query returning a single integer count column named "count".
func BoltCount(ctx context.Context, runner *BoltRetractRunner, cypher string, params map[string]any) (int64, error) {
	rows, err := runner.RunCypher(ctx, cypher, params)
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	switch v := rows[0]["count"].(type) {
	case int64:
		return v, nil
	case float64:
		return int64(v), nil
	}
	return 0, fmt.Errorf("unexpected count type %T", rows[0]["count"])
}

// BoltProbeExecutor executes single statements and target-existence probes
// against a live BoltRetractRunner.
type BoltProbeExecutor struct {
	Runner *BoltRetractRunner
}

// Execute runs stmt via autocommit session.Run.
func (e *BoltProbeExecutor) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
	return e.Runner.RunCypherSingle(ctx, stmt)
}

// ExecuteProbe runs a read query and reports whether any row was returned.
func (e *BoltProbeExecutor) ExecuteProbe(ctx context.Context, stmt sourcecypher.Statement) (bool, error) {
	rows, err := e.Runner.RunCypher(ctx, stmt.Cypher, stmt.Parameters)
	if err != nil {
		return false, err
	}
	return len(rows) > 0, nil
}

// OpenLiveVerifyRunner connects to ESHU_NEO4J_URI (required by live_neo4j_answer_truth
// tests) and registers driver cleanup on t.
func OpenLiveVerifyRunner(t *testing.T) *BoltRetractRunner {
	t.Helper()
	uri := strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	if uri == "" {
		t.Fatal("ESHU_NEO4J_URI is required for the live verification proof")
	}
	database := strings.TrimSpace(os.Getenv("ESHU_LIVE_GRAPH_DATABASE"))
	if database == "" {
		database = "neo4j"
	}
	driver, err := neo4jdriver.NewDriverWithContext(uri, neo4jdriver.NoAuth())
	if err != nil {
		t.Fatalf("open bolt driver %q: %v", uri, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := driver.VerifyConnectivity(ctx); err != nil {
		_ = driver.Close(ctx)
		t.Fatalf("verify bolt connectivity %q: %v", uri, err)
	}
	runner := &BoltRetractRunner{Driver: driver, DatabaseName: database}
	t.Cleanup(func() { runner.Close(context.Background()) })
	return runner
}

// SourceStatement wraps a parameter-less Cypher query into a Statement.
func SourceStatement(cypher string) sourcecypher.Statement {
	return sourcecypher.Statement{Cypher: cypher, Parameters: map[string]any{}}
}
