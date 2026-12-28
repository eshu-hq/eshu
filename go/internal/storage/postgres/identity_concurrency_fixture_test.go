// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// Shared live-Postgres fixture helpers for identity concurrency proofs.
// They were carried by the retired local-password-rotation concurrency
// gate and are retained because the external-provision live proofs open
// isolated schemas the same way.

func rotationConcurrencyProofDSN() string {
	if dsn := strings.TrimSpace(os.Getenv("ESHU_ROTATION_CONCURRENCY_PROOF_DSN")); dsn != "" {
		return dsn
	}
	if dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN")); dsn != "" {
		return dsn
	}
	return strings.TrimSpace(os.Getenv("ESHU_TEST_SUPPLY_CHAIN_RUNTIME_INDEX_POSTGRES_DSN"))
}

// openRotationConcurrencySchemaFixture creates an isolated throwaway schema
// and applies the minimal DDL chain identity_local_credentials needs:
// ingestion_scopes, tenant_workspace_grants (tenants, workspaces),
// identity_subjects (identity_users, identity_local_credentials, ...), and
// this issue's must_change_password column migration.
func openRotationConcurrencySchemaFixture(t *testing.T, ctx context.Context, dsn string) (*sql.DB, string) {
	t.Helper()
	schemaName := fmt.Sprintf("rotation_concurrency_%d", time.Now().UnixNano())
	db := openRotationConcurrencySchemaConn(t, ctx, dsn, schemaName)

	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		t.Fatalf("create rotation concurrency schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE")
	})
	for _, stmt := range []string{
		MigrationSQL("ingestion_scopes"),
		MigrationSQL("tenant_workspace_grants"),
		MigrationSQL("identity_subjects"),
		MigrationSQL("identity_local_credentials_must_change_password"),
		MigrationSQL("identity_bootstrap_credential"),
		MigrationSQL("identity_bootstrap_setup_completed_at"),
		MigrationSQL("identity_bootstrap_setup_completed_at_backfill"),
		MigrationSQL("identity_bootstrap_envelope_present"),
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("apply rotation concurrency fixture schema: %v", err)
		}
	}
	return db, schemaName
}

// openRotationConcurrencyConn opens an independent single-connection handle
// bound to an already-created fixture schema, so concurrent goroutines each
// hold their own live Postgres connection and their statements truly
// interleave at the database rather than serializing behind one pooled
// connection (mirrors openBootstrapCredentialConn).
func openRotationConcurrencyConn(t *testing.T, ctx context.Context, dsn, schemaName string) *sql.DB {
	t.Helper()
	return openRotationConcurrencySchemaConn(t, ctx, dsn, schemaName)
}

func openRotationConcurrencySchemaConn(t *testing.T, ctx context.Context, dsn, schemaName string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(ctx, "SET search_path TO "+schemaName); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	return db
}
