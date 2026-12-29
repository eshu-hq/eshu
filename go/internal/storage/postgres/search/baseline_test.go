// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package search_test

import (
	"context"
	"database/sql"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

type baselineTestExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// execBaselineForTest applies the shipped v1 baseline definitions to an
// isolated proof schema, mirroring the root package helper: pg_trgm is
// pinned to public and the search_path is widened so gin_trgm_ops resolves.
func execBaselineForTest(ctx context.Context, exec baselineTestExecutor) error {
	var currentSchema string
	if err := exec.QueryRowContext(ctx, "SELECT current_schema()").Scan(&currentSchema); err == nil && currentSchema != "" {
		if _, err := exec.ExecContext(ctx, "SET search_path TO "+currentSchema+", public"); err != nil {
			return err
		}
	}
	if _, err := exec.ExecContext(ctx, "SELECT pg_advisory_xact_lock(7260006809); CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;"); err != nil {
		return err
	}
	for _, def := range postgres.BootstrapDefinitions() {
		if def.PublicOnly {
			continue
		}
		if _, err := exec.ExecContext(ctx, def.SQL); err != nil {
			return err
		}
	}
	return nil
}
