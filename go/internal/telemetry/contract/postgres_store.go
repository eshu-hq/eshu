// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

const (
	// EventPostgresStoreError names the structured log record emitted once per
	// bounded Postgres driver failure (#7253). The client-facing error for the
	// same failure is a fixed per-class string; this record carries the detail.
	EventPostgresStoreError = "postgres.store.error"
	// EventPostgresDeadClientBound names the record written once per pool open
	// with the TCP settings that end a session whose client stopped answering
	// (#12610).
	EventPostgresDeadClientBound = "postgres.session.dead_client_bound"

	// LogKeyPostgresStoreOperation names the driver call that failed: connect,
	// prepare, query, exec, rows, begin, commit, rollback, ping, reset_session,
	// or close. The set is closed.
	LogKeyPostgresStoreOperation = "postgres_store.operation"
	// LogKeyPostgresStoreSQLState carries the server's SQLSTATE when the failure
	// was a server error, and is empty otherwise.
	LogKeyPostgresStoreSQLState = "postgres_store.sqlstate"
	// LogKeyPostgresStoreStatementHead carries the whitespace-collapsed SQL text
	// truncated to a bounded length. Eshu's store statements bind values with $N
	// placeholders, so it names the statement shape and carries no value.
	LogKeyPostgresStoreStatementHead = "postgres_store.statement_head"
	// LogKeyPostgresStoreError describes the failure, truncated to a bounded
	// length. It is operator-only: it can name the connection target, a
	// relation, a column, or a constraint. A SQLSTATE class 22 message is
	// withheld on every operation, and every server error in the failure is
	// checked, not only the first. It carries the driver's text for a connect
	// failure pgx reports as a *pgconn.ConnectError and the server's message for
	// any other server error. Otherwise the text is withheld, because it can
	// echo a bound value, and the key names the Go error types and network or
	// context causes.
	LogKeyPostgresStoreError = "postgres_store.error"
)
