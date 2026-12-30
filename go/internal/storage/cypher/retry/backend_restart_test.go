// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retry

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
	"github.com/stretchr/testify/require"
)

func newNeo4jError(code, msg string) *neo4jdriver.Neo4jError {
	return &neo4jdriver.Neo4jError{Code: code, Msg: msg}
}

type backendRestartTerminalGroupExecutor struct {
	err   error
	calls atomic.Int32
}

func (e *backendRestartTerminalGroupExecutor) Execute(context.Context, sourcecypher.Statement) error {
	e.calls.Add(1)
	return e.err
}

func (e *backendRestartTerminalGroupExecutor) ExecuteGroup(context.Context, []sourcecypher.Statement) error {
	e.calls.Add(1)
	return e.err
}

func TestBackendRestartTransactionStartFailureClassificationFailsClosedForNearMisses(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
	}{
		{
			name: "wal closed transaction start stays terminal",
			err: newNeo4jError(
				"Neo.ClientError.Transaction.TransactionStartFailed",
				"failed to write WAL tx begin: wal: closed",
			),
		},
		{
			name: "engine closed transaction start stays terminal",
			err: newNeo4jError(
				"Neo.ClientError.Transaction.TransactionStartFailed",
				"failed to start transaction: engine is closed",
			),
		},
		{
			name: "badger blocked writes commit stays terminal",
			err: newNeo4jError(
				"Neo.ClientError.Transaction.TransactionCommitFailed",
				"Writes are blocked, possibly due to DropAll or Close",
			),
		},
		{
			name: "badger DB Closed statement error stays terminal",
			err: newNeo4jError(
				"Neo.ClientError.Statement.SyntaxError",
				"UNWIND MERGE chain create failed: checking node existence: reading node: DB Closed",
			),
		},
		{
			name: "plain error with same message",
			err:  fmt.Errorf("%s", "failed to write WAL tx begin: wal: closed"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			require.Empty(t, classifyTransientNeo4jError(tt.err))
			wrapped := sourcecypher.WrapRetryableNeo4jError(tt.err)
			require.Same(t, tt.err, wrapped)
			require.False(t, reducer.IsRetryable(wrapped))

			inner := &backendRestartTerminalGroupExecutor{err: tt.err}
			executor := &RetryingExecutor{
				Inner:      inner,
				MaxRetries: 3,
				BaseDelay:  time.Nanosecond,
			}
			err := executor.ExecuteGroup(context.Background(), []sourcecypher.Statement{{
				Operation: sourcecypher.OperationCanonicalUpsert,
				Cypher:    "UNWIND $rows AS row MERGE (r:CloudResource {uid: row.uid})",
			}})
			require.Same(t, tt.err, err)
			require.Equal(t, int32(1), inner.calls.Load())

			sequentialInner := &backendRestartTerminalGroupExecutor{err: tt.err}
			sequentialExecutor := &RetryingExecutor{
				Inner:      sequentialInner,
				MaxRetries: 3,
				BaseDelay:  time.Nanosecond,
			}
			err = sequentialExecutor.Execute(context.Background(), sourcecypher.Statement{
				Operation: sourcecypher.OperationCanonicalUpsert,
				Cypher:    "MERGE (r:CloudResource {uid: $uid})",
			})
			require.Same(t, tt.err, err)
			require.Equal(t, int32(1), sequentialInner.calls.Load())
		})
	}
}
