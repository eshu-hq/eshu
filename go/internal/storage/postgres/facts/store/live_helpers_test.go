// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

type (
	SQLDB      = postgres.SQLDB
	SQLTx      = pgshared.SQLTx
	Definition = migrations.Definition
)

func BootstrapDefinitions() []Definition {
	return migrations.BootstrapDefinitions()
}

func BootstrapStatements() []string {
	return postgres.BootstrapStatements()
}

func ApplyBootstrap(ctx context.Context, exec db.Executor) error {
	if shared, ok := exec.(pgshared.SQLDB); ok {
		return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: shared.DB})
	}
	return postgres.ApplyBootstrap(ctx, exec)
}

func ApplyBootstrapWithoutContentSearchIndexes(ctx context.Context, exec db.Executor) error {
	if shared, ok := exec.(pgshared.SQLDB); ok {
		return postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, postgres.SQLDB{DB: shared.DB})
	}
	return postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, exec)
}

func ApplyDefinitions(ctx context.Context, exec db.Executor, defs []Definition) error {
	return postgres.ApplyDefinitions(ctx, exec, defs)
}

func baselineStatementsForTest() []string {
	var out []string
	for _, def := range BootstrapDefinitions() {
		if !def.PublicOnly {
			out = append(out, def.SQL)
		}
	}
	return out
}

func execBaselineForTest(ctx context.Context, exec db.Executor) error {
	if sqlDB, ok := exec.(*sql.DB); ok {
		sqlDB.SetMaxOpenConns(1)
		sqlDB.SetMaxIdleConns(1)
		return execBaselineWith(ctx, SQLDB{DB: sqlDB})
	}
	if q, ok := exec.(db.ExecQueryer); ok {
		return execBaselineWith(ctx, q)
	}
	for _, stmt := range baselineStatementsForTest() {
		if _, err := exec.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

func quoteSQLIdentifier(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}

func execBaselineWith(ctx context.Context, exec db.ExecQueryer) error {
	currentSchema, err := queryLiveBootstrapSchema(ctx, exec)
	if err != nil {
		return err
	}
	if currentSchema != "" && currentSchema != "public" {
		if _, err := exec.ExecContext(ctx, "SET search_path TO "+currentSchema+", public"); err != nil {
			return fmt.Errorf("widen search_path for pg_trgm: %w", err)
		}
	}
	if _, err := exec.ExecContext(ctx, "SELECT pg_advisory_xact_lock(7260006809); CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;"); err != nil {
		return fmt.Errorf("install pg_trgm in public: %w", err)
	}
	return applyLiveBootstrapWith(ctx, exec)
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
