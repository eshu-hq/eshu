// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

type SQLDB = pgshared.SQLDB

func execBaselineForTest(ctx context.Context, database *sql.DB) error {
	return applyLiveBootstrap(ctx, database)
}

func applyLiveBootstrap(ctx context.Context, database *sql.DB) error {
	return applyLiveBootstrapWith(ctx, pgshared.SQLDB{DB: database})
}

func applyLiveBootstrapWith(ctx context.Context, exec db.ExecQueryer) error {
	currentSchema, err := queryLiveBootstrapSchema(ctx, exec)
	if err != nil {
		return err
	}
	for _, def := range migrations.BootstrapDefinitions() {
		if def.PublicOnly && currentSchema != "public" {
			continue
		}
		if _, err := exec.ExecContext(ctx, def.SQL); err != nil {
			return fmt.Errorf("apply %s: %w", def.Name, err)
		}
	}
	return nil
}

func queryLiveBootstrapSchema(ctx context.Context, queryer db.Queryer) (string, error) {
	rows, err := queryer.QueryContext(ctx, `SELECT current_schema()`)
	if err != nil {
		return "", fmt.Errorf("query current_schema(): %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", fmt.Errorf("read current_schema(): %w", err)
		}
		return "", fmt.Errorf("query current_schema(): no row returned")
	}
	var currentSchema string
	if err := rows.Scan(&currentSchema); err != nil {
		return "", fmt.Errorf("scan current_schema(): %w", err)
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("read current_schema(): %w", err)
	}
	return currentSchema, nil
}
