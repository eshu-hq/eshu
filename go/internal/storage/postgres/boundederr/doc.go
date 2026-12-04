// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package boundederr wraps a Postgres driver.Connector so the pool built from it
// returns driver errors that carry only a fixed, bounded message.
//
// The pgx driver formats a connection failure as "failed to connect to
// `user=<user> database=<db>`: <host:port>: <dial error>" and a server error as
// "<SEVERITY>: <message> (SQLSTATE <code>)", where the message can name a
// relation, a column, a constraint, or echo a bound value. Query handlers write
// err.Error() into 5xx response bodies, so an unbounded driver error reaches the
// client (#7253). A pool built from NewConnector replaces that value at the
// driver seam with an *Error: the text is one fixed string per failure class, Unwrap keeps
// the original cause so errors.Is and errors.As (pgconn.PgError,
// pgconn.ConnectError, context deadlines, driver.ErrBadConn) classify exactly as
// before, and one operator log record per failure describes what the client no
// longer sees.
//
// That record must not hold a bound argument (eshu-hq/eshu#12063), and driver
// text can: pgx writes the value into an encode failure, and the server writes
// it into a data exception (SQLSTATE class 22). A class 22 message is withheld
// on every operation, connect included, because a connect hook can run a
// statement, and the check covers every PgError in the failure, so a
// multi-host connect error cannot hide one behind another host's error. The
// record keeps the driver text of a connect failure pgx reports as a
// *pgconn.ConnectError, and the severity, message, and SQLSTATE of any other
// server error. Any other failure, including a stdlib AfterConnect hook's
// encode failure, is described by its Go types and by network and context
// causes. Only the record changes: the Kind and the client text of every
// failure stay as they were.
//
// The wrapper sits at database/sql's driver boundary, below every store that
// takes a *sql.DB, so a store needs no per-site change. It forwards every
// optional driver interface pgx implements, and passes through the sentinels
// database/sql branches on (io.EOF, driver.ErrBadConn, driver.ErrSkip,
// driver.ErrRemoveArgument) unchanged.
package boundederr
