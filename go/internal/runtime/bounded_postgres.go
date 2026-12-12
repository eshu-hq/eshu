// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtime

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/boundederr"
)

// OpenBoundedPostgres opens, tunes, and verifies a Postgres pool whose driver
// errors are bounded at the database/sql boundary via boundederr.NewConnector
// (#12064). It keeps the derive-aware writer connect hooks intact while
// replacing driver error text with fixed per-Kind strings so OTel spans
// (span.RecordError) and HTTP handlers never leak raw pgx/Postgres text or
// request parameter values, while preserving errors.Is and errors.As via
// Unwrap.
//
// Callers must not assert *stdlib.Conn (for example bulk CopyFrom) on the
// returned pool; shared writer binaries (ingester, reducer, bootstrap) keep
// using OpenPostgres / OpenPostgresForWorkload. A nil logger falls back to
// slog.Default inside boundederr.NewConnector.
func OpenBoundedPostgres(ctx context.Context, getenv func(string) string, logger *slog.Logger) (*sql.DB, error) {
	if err := rejectRoleBoundaryWithoutWorkload(getenv); err != nil {
		return nil, err
	}
	return openPostgresWithConnector(ctx, getenv, nil, nil, func(inner driver.Connector) driver.Connector {
		return boundederr.NewConnector(inner, boundederr.WithLogger(logger))
	}, logger)
}
