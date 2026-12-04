// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"database/sql/driver"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/boundederr"
)

// NewBoundedConnector wraps inner so the connections it makes return core's
// bounded Postgres errors: each driver failure reaches the caller as one fixed
// client-safe text per failure class ("postgres store unavailable", "postgres
// store timed out", "postgres store request canceled", or "postgres store
// statement failed"), never the database user, database, or host that pgx
// puts in its error text. The driver error stays behind Unwrap, so errors.Is
// and errors.As (for example *pgconn.PgError) see exactly what they saw
// before. Each bounded failure emits core's existing postgres.store.error
// record once on logger, except a caller-canceled request, which logs
// nothing. The record's level and what it says about the failure are those
// of the boundederr package at the parent commit this module pins; its
// README.md at that commit is the contract. A nil logger uses slog.Default.
//
// inner must yield pgx stdlib connections (stdlib.GetConnector); Connect fails
// closed and closes the raw connection on anything else. Pass the result to
// sql.OpenDB. Pool sizing and DSN parsing stay with the caller.
func NewBoundedConnector(inner driver.Connector, logger *slog.Logger) driver.Connector {
	return boundederr.NewConnector(inner, boundederr.WithLogger(logger))
}
