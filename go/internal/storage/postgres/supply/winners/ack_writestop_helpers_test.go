// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func openContainerImageIdentityAckCapabilityProofDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the ACK attempt fence proof")
	}
	return postgresproof.OpenIsolatedSchema(t, dsn, "eshu_5854_ack_attempt_fence", func(ctx context.Context, db *sql.DB) error {
		return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: db})
	})
}

func seedContainerImageIdentityAckGeneration(t *testing.T, ctx context.Context, db *sql.DB, scopeID, generationID string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, is_delta,
    observed_at, ingested_at, status
) VALUES (
    $2, $1, 'synthetic', FALSE,
    clock_timestamp(), clock_timestamp(), 'active'
)
`, scopeID, generationID); err != nil {
		t.Fatalf("seed ACK attempt fence generation %s: %v", generationID, err)
	}
}

func seedContainerImageIdentityAckScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status
) VALUES (
    $1, 'repository', 'git', $1, 'reducer', $1,
    clock_timestamp(), clock_timestamp(), 'active'
)
`, scopeID); err != nil {
		t.Fatalf("seed ACK attempt fence scope: %v", err)
	}
}

func runtimeProducerStoreLiveDB(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DSN"))
	optIn := os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE")
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
		optIn = os.Getenv("ESHU_POSTGRES_DISPOSABLE")
	} else if optIn != "1" {
		t.Fatal("ESHU_REDUCER_FAIRNESS_PROOF_DSN is set without ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE=1")
	}
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the runtime producer readiness live proofs")
	}
	adminDSN, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("retarget fairness proof DSN: %v", err)
	}
	template := postgresproof.OpenBootstrapTemplate(t, adminDSN, optIn, 5*time.Minute,
		postgresproof.FlavourPublicWithoutContentSearchIndexes,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, postgres.SQLDB{DB: database})
		})
	ctx, database := postgresproof.OpenBootstrapTemplateClone(t, adminDSN, optIn, 3*time.Minute, template)
	return database, ctx
}

func seedImpactProducerRow(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	id, scopeID, generationID, domain, status string,
	lastAttemptAt *time.Time,
) {
	t.Helper()
	now := time.Now().UTC().Add(-time.Hour)
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, conflict_domain, conflict_key,
                             status, payload, created_at, updated_at, last_attempt_at)
VALUES ($1, $2, $3, 'reducer', $4, 'scope', $2, $5, '{}'::jsonb, $6, $6, $7)`,
		id, scopeID, generationID, domain, status, now, lastAttemptAt); err != nil {
		t.Fatalf("seed %s: %v", id, err)
	}
}

func seedImpactProducerScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID string, generations ...string) {
	t.Helper()
	now := time.Now().UTC()
	if _, err := db.ExecContext(ctx, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key,
	        collector_kind, partition_key, observed_at, ingested_at, status, payload)
	      VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, 'active', '{}'::jsonb)`, scopeID, now); err != nil {
		t.Fatalf("seed scope %s: %v", scopeID, err)
	}
	for i, generation := range generations {
		status := "pending"
		if i == 0 {
			status = "active"
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind,
		        observed_at, ingested_at, status) VALUES ($1, $2, 'snapshot', $3, $3, $4)`,
			generation, scopeID, now, status); err != nil {
			t.Fatalf("seed generation %s: %v", generation, err)
		}
	}
}

func seqScanOn(node any, relation string) bool {
	m, ok := node.(map[string]any)
	if !ok {
		return false
	}
	if m["Node Type"] == "Seq Scan" && m["Relation Name"] == relation {
		return true
	}
	children, _ := m["Plans"].([]any)
	for _, child := range children {
		if seqScanOn(child, relation) {
			return true
		}
	}
	return false
}

var _ = fmt.Sprintf
