// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/projector"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/boundederr"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

type explicitNonRetryable struct{ cause error }

func (e explicitNonRetryable) Error() string { return "terminal: " + e.cause.Error() }
func (e explicitNonRetryable) Unwrap() error { return e.cause }
func (explicitNonRetryable) Retryable() bool { return false }

// productionPgError builds the chain a pool error reaches Fail in: the driver
// PgError, bounded by boundederr, wrapped by the caller.
func productionPgError(code string) error {
	return fmt.Errorf("load facts: %w", boundederr.Wrap(&pgconn.PgError{Code: code, Message: "boom"}))
}

var sqlStateFailCases = []struct {
	name      string
	cause     error
	attempt   int
	wantRetry bool
	wantClass string
}{
	{"57014 first attempt", productionPgError("57014"), 1, true, ""},
	{"55P03 first attempt", productionPgError("55P03"), 1, true, ""},
	{"40P01 first attempt", productionPgError("40P01"), 1, true, ""},
	{"08006 first attempt", productionPgError("08006"), 1, true, ""},
	{"57014 exhausted", productionPgError("57014"), 3, false, "retry_exhausted"},
	{"08006 exhausted", productionPgError("08006"), 3, false, "retry_exhausted"},
	{"42P01 first attempt", productionPgError("42P01"), 1, false, "projection_bug"},
	{"23505 first attempt", productionPgError("23505"), 1, false, "projection_bug"},
	{"22P02 first attempt", productionPgError("22P02"), 1, false, "projection_bug"},
	{"explicit non-retryable 57014", explicitNonRetryable{productionPgError("57014")}, 1, false, "timeout"},
}

// assertSQLStateOutcome checks the one terminal or retry statement Fail issued.
// wantDeadLetter is the terminal-status fragment the queue's fail statement
// carries: the reducer's #11159 CASE statement dead-letters through its ELSE
// arm, while the projector's statement still assigns the status outright.
func assertSQLStateOutcome(t *testing.T, query string, args []any, wantRetry bool, wantClass, wantDeadLetter string) {
	t.Helper()
	wantStatus := wantDeadLetter
	if wantRetry {
		wantStatus = "status = 'retrying'"
	}
	if !strings.Contains(query, wantStatus) {
		t.Fatalf("query lacks %s:\n%s", wantStatus, query)
	}
	if wantClass != "" && args[1] != wantClass {
		t.Fatalf("failure_class = %v, want %v", args[1], wantClass)
	}
	if wantClass == "retry_exhausted" {
		details, _ := args[3].(string)
		if !strings.Contains(details, "disposition=retryable") {
			t.Fatalf("details = %q, want disposition=retryable", details)
		}
	}
}

func TestProjectorQueueFailTransientSQLState(t *testing.T) {
	t.Parallel()

	for _, tc := range sqlStateFailCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := &fake.ExecQueryer{
				Routes: []fake.Route{func(query string, _ []any) (*fake.Rows, bool) {
					return &fake.Rows{Data: [][]any{{int64(1), "retrying", false}}}, true
				}},
			}
			queue := projectorqueue.NewProjectorQueue(db, "projector-1", 30*time.Second)
			queue.MaxAttempts = 3
			work := projector.ScopeGenerationWork{
				WorkItemID:   "work-under-test",
				Scope:        scope.IngestionScope{ScopeID: "scope-123"},
				Generation:   scope.ScopeGeneration{GenerationID: "generation-456"},
				AttemptCount: tc.attempt,
			}
			if err := queue.Fail(context.Background(), work, tc.cause); err != nil {
				t.Fatalf("Fail() error = %v, want nil", err)
			}
			if len(db.Execs) != 1 {
				t.Fatalf("exec count = %d, want 1", len(db.Execs))
			}
			assertSQLStateOutcome(t, db.Execs[0].Query, db.Execs[0].Args, tc.wantRetry, tc.wantClass, "status = 'dead_letter'")
		})
	}
}

func TestReducerQueueFailTransientSQLState(t *testing.T) {
	t.Parallel()

	for _, tc := range sqlStateFailCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := &fake.ExecQueryer{
				Routes: []fake.Route{func(query string, _ []any) (*fake.Rows, bool) {
					if strings.Contains(query, "AS post_status") {
						return &fake.Rows{Data: [][]any{{int64(1), "retrying", false}}}, true
					}
					return &fake.Rows{Data: [][]any{{int64(1)}}}, true
				}},
			}
			queue := reducerqueue.NewReducerQueue(db, "reducer-1", time.Minute)
			queue.MaxAttempts = 3
			intent := reducercontract.Intent{IntentID: "intent-1", AttemptCount: tc.attempt}
			if err := queue.Fail(context.Background(), intent, tc.cause); err != nil {
				t.Fatalf("Fail() error = %v, want nil", err)
			}
			if len(db.Queries) == 0 {
				t.Fatal("no statement issued")
			}
			assertSQLStateOutcome(t, db.Queries[0].Query, db.Queries[0].Args, tc.wantRetry, tc.wantClass, "THEN 'pending' ELSE 'dead_letter' END")
		})
	}
}
