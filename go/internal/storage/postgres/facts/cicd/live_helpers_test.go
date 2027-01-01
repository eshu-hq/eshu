// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicd_test

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

type (
	SQLDB     = pgshared.SQLDB
	FactStore = factstore.FactStore
)

var NewFactStore = factstore.NewFactStore

func baselineStatementsForTest() []string {
	var out []string
	for _, def := range migrations.BootstrapDefinitions() {
		if !def.PublicOnly {
			out = append(out, def.SQL)
		}
	}
	return out
}

var graphProjectionPhaseStateSchemaSQL = pgshared.GraphProjectionPhaseStateSchemaSQL

const reducerClaimCapabilityColumnsSchemaSQL = `
ALTER TABLE fact_work_items
    ADD COLUMN IF NOT EXISTS
        container_image_identity_v2_required
        BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS
        container_image_identity_claim_epoch BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS
        container_image_identity_v2_authorized_status
        TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS
        container_image_identity_v3_required
        BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS
        container_image_identity_v3_authorized_status
        TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS
        provenance_edge_identity_upgrade_required
        BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS
        cross_scope_replay_required
        BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS
        reopened_at
        TIMESTAMPTZ NULL,
    ADD COLUMN IF NOT EXISTS
        last_requeue_reason
        TEXT NULL,
    ADD COLUMN IF NOT EXISTS
        replay_attempt_baseline
        BIGINT NOT NULL DEFAULT 0
`

func execBaselineForTest(ctx context.Context, database *sql.DB) error {
	database.SetMaxOpenConns(1)
	database.SetMaxIdleConns(1)
	return execBaselineWith(ctx, SQLDB{DB: database})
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
