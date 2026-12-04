// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package boundederr

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Operation names the driver call a bounded error came from. The set is closed
// so the log field stays low-cardinality.
const (
	opConnect  = "connect"
	opPrepare  = "prepare"
	opQuery    = "query"
	opExec     = "exec"
	opRows     = "rows"
	opBegin    = "begin"
	opCommit   = "commit"
	opRollback = "rollback"
	opPing     = "ping"
	opReset    = "reset_session"
	opClose    = "close"
)

const (
	// maxStatementHead bounds the statement text carried on the log record.
	maxStatementHead = 160
	// maxErrorText bounds the failure detail carried on the log record.
	maxErrorText = 1024
)

// observer replaces a driver error with a bounded *Error and emits the operator
// record that describes the failure.
type observer struct {
	logger *slog.Logger
}

// bound returns err unchanged when it is a database/sql sentinel, nil, or
// already bounded; otherwise it returns an *Error that wraps err and logs the
// failure once. statement is the SQL text when the call has one; Eshu's store
// statements use $N placeholders, never inline values.
func (o *observer) bound(ctx context.Context, operation, statement string, err error) error {
	if passthrough(err) {
		return err
	}
	bounded := o.newError(err)
	o.log(ctx, operation, statement, bounded)
	return bounded
}

// newError classifies err and wraps it without logging.
func (o *observer) newError(err error) *Error {
	return &Error{kind: classify(err), cause: err}
}

// log emits postgres.store.error. A caller-canceled request is not a fault and
// logs nothing. detail decides what text the record may carry.
func (o *observer) log(ctx context.Context, operation, statement string, err *Error) {
	if err.kind == KindCanceled {
		return
	}
	sqlState := ""
	if pgErr := pgErrorOf(err.cause); pgErr != nil {
		sqlState = pgErr.Code
	}
	o.logger.LogAttrs(ctx, levelFor(operation, sqlState, err), "postgres store call failed",
		telemetry.EventAttr(telemetry.EventPostgresStoreError),
		telemetry.FailureClassAttr(string(err.kind)),
		slog.String(telemetry.LogKeyPostgresStoreOperation, operation),
		slog.String(telemetry.LogKeyPostgresStoreSQLState, sqlState),
		slog.String(telemetry.LogKeyPostgresStoreStatementHead, statementHead(statement)),
		slog.String(telemetry.LogKeyPostgresStoreError, detail(operation, err.cause)),
	)
}

// levelFor puts these at WARN: a timeout, a data or integrity error (SQLSTATE
// class 22 or 23) outside connect, and a failed statement the server did not
// report, such as an argument pgx cannot encode. Everything else is ERROR,
// including server errors a request can still provoke (P0001 from a RAISE,
// 40P01, 40001), a connection lost mid-statement, and a class 22 or 23 error on
// a connect that did not time out: a failed connect means the pool could not
// open a connection, which an operator has to see. A class 22 there can be a
// bad DSN or startup setting such as statement_timeout=abc. A failed or
// unavailable failure with no SQLSTATE that wraps pgconn.ErrConnClosed is
// ERROR. classify leaves that Kind as it was: KindUnavailable for pgx's
// retryable lock error on a closed connection, KindFailed for a bare
// ErrConnClosed and for pgx v5.13.0's non-retryable error for a connection
// that closed after the statement was sent. The client text and what
// scopedtoken answers therefore do not change.
func levelFor(operation, sqlState string, err *Error) slog.Level {
	switch {
	case err.kind == KindTimeout:
		return slog.LevelWarn
	case operation == opConnect:
		return slog.LevelError
	case isDataException(sqlState), strings.HasPrefix(sqlState, "23"):
		return slog.LevelWarn
	case sqlState == "" && err.kind == KindFailed && carriesStatement(operation) &&
		!errors.Is(err.cause, pgconn.ErrConnClosed):
		return slog.LevelWarn
	default:
		return slog.LevelError
	}
}

// carriesStatement reports whether the driver call runs a statement.
func carriesStatement(operation string) bool {
	switch operation {
	case opPrepare, opQuery, opExec, opRows:
		return true
	default:
		return false
	}
}

// statementHead collapses whitespace and truncates the SQL text so a record
// names the statement shape without carrying a multi-page query.
func statementHead(statement string) string {
	return truncate(strings.Join(strings.Fields(statement), " "), maxStatementHead)
}

func truncate(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !isRuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "...(truncated)"
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }
